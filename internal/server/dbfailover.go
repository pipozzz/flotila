package server

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Automatic failover of databases with replicas (app.DBFailover).
// Nomad's servers decide that the primary's node is gone: they mark a node
// down when it misses its heartbeats, which takes their Raft quorum, so a
// partitioned minority cannot trigger a promote. The old primary is fenced
// by its own Nomad client, which stops it after app.FenceSeconds without
// the servers (render: the members' disconnect block), before the
// failover's wait is over.

// DBFailover runs on every replica; the one holding the lease checks the
// databases with automatic failover.
func (s *Server) DBFailover(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("db-failover", func() { s.failoverOnce(ctx, time.Now().UTC()) })
		}
	}
}

type failoverLoopState struct {
	failoverMu   sync.Mutex
	failoverDone bool // this replica is shutting down (ReleaseFailover)
}

// ReleaseFailover ends this replica's part in the failovers and frees its
// lease (one that ends now), so another one takes over within seconds. The
// drain that stops a primary may stop the replica holding the lease too.
func (s *Server) ReleaseFailover() {
	s.failoverMu.Lock()
	defer s.failoverMu.Unlock()
	s.failoverDone = true
	if s.writable() != nil {
		return
	}
	now := time.Now().UTC()
	if _, err := s.store.TakeFailoverLease(replicaID, now, now); err != nil {
		slog.Warn("failover: release the lease", "err", err)
	}
}

func (s *Server) failoverOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	s.failoverMu.Lock()
	defer s.failoverMu.Unlock()
	if s.failoverDone {
		return
	}
	if held, err := s.store.TakeFailoverLease(replicaID, now, now.Add(time.Minute)); err != nil || !held {
		return
	}
	names, err := s.store.ListDBs()
	if err != nil {
		slog.Warn("failover: databases", "err", err)
		return
	}
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil || !d.HA() || d.Failover == nil {
			continue
		}
		s.failoverDB(ctx, d, now)
		s.restartFenced(d.ID)
	}
}

// restartFenced starts the members of database id again that their Nomad
// client stopped because it had lost the servers (the fence). Postgres and
// MySQL exit with 0 then, which Nomad takes for a task that is done: when
// all nodes lost the servers at once (no Raft quorum) no node goes down, so
// nothing makes it look at the job again, and the database stayed stopped.
// An evaluation starts them on their nodes, in the role the database's
// record gives them by then.
func (s *Server) restartFenced(id string) {
	allocs, _, err := s.nomad.Jobs().Allocations(id, false, nil)
	if err != nil {
		return
	}
	ready := func(node string) bool {
		n, _, err := s.nomad.Nodes().Info(node, nil)
		return err == nil && n.Status == api.NodeStatusReady && n.SchedulingEligibility == api.NodeSchedulingEligible
	}
	fenced := fencedMembers(allocs, ready)
	if len(fenced) == 0 {
		return
	}
	job, _, err := s.nomad.Jobs().Info(id, nil)
	if err != nil || job.Stop != nil && *job.Stop {
		return
	}
	evals, _, err := s.nomad.Jobs().Evaluations(id, nil)
	if err != nil {
		return
	}
	var groups []string
	for _, a := range fenced {
		if g := job.LookupTaskGroup(a.TaskGroup); g != nil && (g.Count == nil || *g.Count > 0) && !evaluatedSince(evals, a.ModifyIndex) {
			groups = append(groups, a.TaskGroup)
		}
	}
	if len(groups) == 0 {
		return
	}
	if _, _, err := s.nomad.Jobs().EvaluateWithOpts(id, api.EvalOptions{}, nil); err != nil {
		slog.Warn("failover: start the members their Nomad clients stopped", "db", id, "err", err)
		return
	}
	slog.Info("failover: starting members that stopped without the Nomad servers", "db", id, "members", groups)
}

// fencedMembers are the members' newest allocations that ended although
// they should run, on nodes that can run them again. Nothing but the fence
// ends a member that way: its restart policy restarts one that exits.
func fencedMembers(allocs []*api.AllocationListStub, ready func(node string) bool) []*api.AllocationListStub {
	newest := map[string]*api.AllocationListStub{}
	for _, a := range allocs {
		if memberIndex(a.TaskGroup) >= 0 && (newest[a.TaskGroup] == nil || a.CreateIndex > newest[a.TaskGroup].CreateIndex) {
			newest[a.TaskGroup] = a
		}
	}
	var out []*api.AllocationListStub
	for i := range app.MaxReplicas + 1 {
		a := newest[app.MemberGroup(i)]
		if a != nil && a.ClientStatus == api.AllocClientStatusComplete && a.DesiredStatus == api.AllocDesiredStatusRun && ready(a.NodeID) {
			out = append(out, a)
		}
	}
	return out
}

// evaluatedSince: the scheduler has looked at the job after index, or is
// about to (an evaluation that waits for room is blocked): asking again
// changes nothing.
func evaluatedSince(evals []*api.Evaluation, index uint64) bool {
	return slices.ContainsFunc(evals, func(e *api.Evaluation) bool {
		return e.CreateIndex > index && e.Status != api.EvalStatusFailed && e.Status != api.EvalStatusCancelled
	})
}

// failoverCause is why the database has to leave its primary's node n, ""
// when it does not: the node has been down for after seconds, or it is
// drained (planned: a maintenance window, a drain by hand, a group that
// scales in), which stops the primary for as long as the drain holds.
// Nomad forgets the drain's strategy once everything has moved; LastDrain
// and the ineligible node stay.
func failoverCause(n *api.Node, stopped bool, after int, now time.Time) (reason string, planned bool) {
	if nodeDown(n.Status) {
		down := time.Unix(n.StatusUpdatedAt, 0)
		if now.Sub(down) < time.Duration(after)*time.Second {
			return "", false
		}
		return fmt.Sprintf("node %s down since %s", n.Name, down.UTC().Format(time.RFC3339)), false
	}
	if n.LastDrain == nil || n.SchedulingEligibility == api.NodeSchedulingEligible {
		return "", false
	}
	if n.DrainStrategy != nil || n.LastDrain.Status == api.DrainStatusComplete && stopped {
		return fmt.Sprintf("node %s is drained", n.Name), true
	}
	return "", false
}

// keptUp: member m replicated from the primary with little lag when that
// was last measured, shortly before the drain began or after it. The
// primary of a drained node is stopped cleanly and sends a replica that
// follows it the rest; one that did not follow must not take over from a
// primary that has all the data and comes back.
func keptUp(h *store.DBHealth, m int, drain time.Time) bool {
	if h == nil || h.Measured.Before(drain.Add(-3*time.Minute)) {
		return false
	}
	return slices.ContainsFunc(h.Replicas, func(r store.ReplicaLag) bool {
		return r.Member == m && r.Streaming && r.Error == "" && r.Seconds <= 30
	})
}

// failoverDB promotes a replica of d if its primary's node has been down
// for the database's failover time, or at once when the node is drained.
func (s *Server) failoverDB(ctx context.Context, d *app.Database, now time.Time) {
	allocs, _, err := s.nomad.Jobs().Allocations(d.ID, false, nil)
	if err != nil {
		return
	}
	nodes := map[string]*api.Node{}
	node := func(id string) *api.Node {
		if n, ok := nodes[id]; ok {
			return n
		}
		n, _, err := s.nomad.Nodes().Info(id, nil)
		if err != nil {
			n = nil
		}
		nodes[id] = n
		return n
	}
	// The primary's node: of its group's newest allocation (the volume
	// keeps every allocation of a member on one node).
	var primary *api.AllocationListStub
	for _, a := range allocs {
		if a.TaskGroup == app.MemberGroup(d.Primary) && (primary == nil || a.CreateIndex > primary.CreateIndex) {
			primary = a
		}
	}
	if primary == nil {
		return
	}
	pn := node(primary.NodeID)
	if pn == nil {
		return
	}
	reason, planned := failoverCause(pn, primary.ClientStatus == "complete" || primary.DesiredStatus == "stop", d.Failover.AfterSeconds, now)
	if reason == "" {
		return
	}
	var health *store.DBHealth
	if planned {
		if health, err = s.store.GetDBHealth(d.ID); err != nil {
			return
		}
	}
	// The replicas that run on live nodes, and how much each received.
	var cands []failoverCandidate
	for _, a := range allocs {
		m := memberIndex(a.TaskGroup)
		if m < 0 || m == d.Primary || a.ClientStatus != "running" || a.DesiredStatus != "run" {
			continue
		}
		n := node(a.NodeID)
		if n == nil || n.Status != api.NodeStatusReady {
			continue
		}
		if planned && (n.SchedulingEligibility != api.NodeSchedulingEligible || !keptUp(health, m, pn.LastDrain.StartedAt)) {
			continue
		}
		al, _, err := s.nomad.Allocations().Info(a.ID, nil)
		if err != nil {
			continue
		}
		got, ok, err := s.receivedBy(ctx, d, al)
		if err != nil {
			slog.Warn("failover: member", "db", d.ID, "member", m, "err", err)
		} else if ok {
			cands = append(cands, failoverCandidate{member: m, received: got})
		}
	}
	to, ok := pickFailover(cands)
	if !ok && planned {
		return // the primary comes back with its node, with all its data
	}
	if !ok {
		slog.Warn("failover: the primary's node is down and no replica can take over", "db", d.ID, "node", pn.Name)
		return
	}
	from := d.Primary
	d.Failovers = append(d.Failovers, app.DBFailoverRecord{Time: now, From: from, To: to, Reason: reason})
	if len(d.Failovers) > app.MaxFailoverRecords {
		d.Failovers = d.Failovers[len(d.Failovers)-app.MaxFailoverRecords:]
	}
	if err := s.setPrimary(d, to); err != nil {
		slog.Warn("failover: promote", "db", d.ID, "member", to, "err", err)
		return
	}
	host, _, _ := net.SplitHostPort(pn.HTTPAddr)
	go s.cutOldPrimary(d, host)
	slog.Warn("db failover", "db", d.ID, "from", app.MemberGroup(from), "to", app.MemberGroup(to), "reason", reason)
	s.emit(store.Event{Time: now, Type: "audit", Project: d.Project, Name: d.ID, User: "auto-failover", Method: "POST",
		Path: "/api/addons/" + d.ID + "/promote", Status: 200, Detail: fmt.Sprintf("member %d promoted: %s", to, reason)})
}

// receivedBy is how much a member has received from the primary (postgres:
// the WAL position; mysql, mariadb: the transactions), false when it is
// not a replica.
func (s *Server) receivedBy(ctx context.Context, d *app.Database, al *api.Allocation) (uint64, bool, error) {
	if d.Kind != "postgres" {
		out, err := s.execOut(ctx, al, d.Kind, []string{"sh", "-c", render.MyFailoverStatus(d.Kind)})
		if err != nil {
			return 0, false, err
		}
		return gtidCount(d.Kind, out), true, nil
	}
	out, err := s.execOut(ctx, al, d.Kind, []string{"psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", "postgres", "-qAtc", lsnQuery})
	if err != nil {
		return 0, false, err
	}
	recovery, lsn, _ := strings.Cut(strings.TrimSpace(out), "|")
	v, ok := parseLSN(lsn)
	return v, ok && recovery == "t", nil
}

var (
	mysqlGTID   = regexp.MustCompile(`([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}(?::[a-z_][a-z0-9_]*)?)((?::\d+(?:-\d+)?)+)`)
	mariadbGTID = regexp.MustCompile(`\b(\d+)-\d+-(\d+)\b`)
	number      = regexp.MustCompile(`\d+`)
)

// gtidCount counts the transactions a replica has from its SHOW REPLICA
// STATUS: the last number per source (MySQL: received or executed) or
// domain (MariaDB), added up. The replicas of one primary have the start
// of the same history, so the higher count has more of it.
func gtidCount(kind, status string) uint64 {
	last := map[string]uint64{}
	add := func(source, num string) {
		if n, err := strconv.ParseUint(num, 10, 64); err == nil {
			last[source] = max(last[source], n)
		}
	}
	if kind == "mysql" {
		for _, m := range mysqlGTID.FindAllStringSubmatch(status, -1) {
			for _, n := range number.FindAllString(m[2], -1) {
				add(m[1], n)
			}
		}
	} else if _, pos, ok := strings.Cut(status, "Gtid_IO_Pos:"); ok {
		pos, _, _ = strings.Cut(pos, "\n")
		for _, m := range mariadbGTID.FindAllStringSubmatch(pos, -1) {
			add(m[1], m[2])
		}
	}
	var sum uint64
	for _, n := range last {
		sum += n
	}
	return sum
}

// lsnQuery prints whether the server is in recovery and the newest WAL it
// has (received, or replayed when it has not streamed since its start).
const lsnQuery = `SELECT CASE WHEN pg_is_in_recovery() THEN 't' ELSE 'f' END || '|' ||
 COALESCE(GREATEST(pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn())::text, '')`

type failoverCandidate struct {
	member   int
	received uint64
}

// pickFailover chooses the replica that received the most (the fewest
// lost writes); on a tie the lower member.
func pickFailover(cands []failoverCandidate) (int, bool) {
	best := -1
	var most uint64
	for _, c := range cands {
		if best < 0 || c.received > most || c.received == most && c.member < best {
			best, most = c.member, c.received
		}
	}
	return best, best >= 0
}

// parseLSN reads a Postgres LSN ("16/B374D848").
func parseLSN(s string) (uint64, bool) {
	hi, lo, ok := strings.Cut(s, "/")
	if !ok {
		return 0, false
	}
	h, err1 := strconv.ParseUint(hi, 16, 32)
	l, err2 := strconv.ParseUint(lo, 16, 32)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return h<<32 | l, true
}

// memberIndex is the member of a task group ("db" 0, "db-1" 1, ...), -1
// for other groups.
func memberIndex(group string) int {
	for i := range app.MaxReplicas + 1 {
		if app.MemberGroup(i) == group {
			return i
		}
	}
	return -1
}

// setPrimary records member n as d's primary and tells the members.
func (s *Server) setPrimary(d *app.Database, n int) error {
	// Read again: a move (dbmove.go) may have written the record meanwhile.
	cur, err := s.store.UpdateDB(d.ID, func(cur *app.Database) error {
		cur.Primary, cur.Failovers = n, d.Failovers
		return nil
	})
	if err != nil {
		return err
	}
	*d = *cur
	return s.syncDBRole(d)
}

// failoverEvents are the automatic failovers since from (notifications).
func (s *Server) failoverEvents(from time.Time) []event {
	names, err := s.store.ListDBs()
	if err != nil {
		return nil
	}
	var out []event
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil {
			continue
		}
		for _, f := range d.Failovers {
			if f.Time.Before(from) {
				continue
			}
			out = append(out, event{Key: fmt.Sprintf("failover/%s/%d", d.ID, f.Time.UnixNano()), Event: "db_failover", Name: d.ID, Project: d.Project,
				Detail: fmt.Sprintf("member %d is the primary now (was %d): %s", f.To, f.From, f.Reason), Time: f.Time})
		}
	}
	return out
}
