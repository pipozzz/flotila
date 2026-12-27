package server

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Automatic failover of postgres databases with replicas (app.DBFailover).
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

type failoverLoopState struct{ failoverMu sync.Mutex }

func (s *Server) failoverOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	s.failoverMu.Lock()
	defer s.failoverMu.Unlock()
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
	}
}

// failoverDB promotes a replica of d if its primary's node has been down
// for the database's failover time.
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
	down := time.Unix(pn.StatusUpdatedAt, 0)
	if pn.Status != api.NodeStatusDown || now.Sub(down) < time.Duration(d.Failover.AfterSeconds)*time.Second {
		return
	}
	// The replicas that run on live nodes, and how much WAL each has.
	var cands []failoverCandidate
	for _, a := range allocs {
		m := memberIndex(a.TaskGroup)
		if m < 0 || m == d.Primary || a.ClientStatus != "running" || a.DesiredStatus != "run" {
			continue
		}
		if n := node(a.NodeID); n == nil || n.Status != api.NodeStatusReady {
			continue
		}
		al, _, err := s.nomad.Allocations().Info(a.ID, nil)
		if err != nil {
			continue
		}
		out, err := s.execOut(ctx, al, d.Kind, []string{"psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", "postgres", "-qAtc", lsnQuery})
		if err != nil {
			slog.Warn("failover: member", "db", d.ID, "member", m, "err", err)
			continue
		}
		recovery, lsn, _ := strings.Cut(strings.TrimSpace(out), "|")
		if recovery != "t" {
			continue
		}
		if v, ok := parseLSN(lsn); ok {
			cands = append(cands, failoverCandidate{member: m, lsn: v})
		}
	}
	to, ok := pickFailover(cands)
	if !ok {
		slog.Warn("failover: the primary's node is down and no replica can take over", "db", d.ID, "node", pn.Name)
		return
	}
	from := d.Primary
	reason := fmt.Sprintf("node %s down since %s", pn.Name, down.UTC().Format(time.RFC3339))
	d.Failovers = append(d.Failovers, app.DBFailoverRecord{Time: now, From: from, To: to, Reason: reason})
	if len(d.Failovers) > app.MaxFailoverRecords {
		d.Failovers = d.Failovers[len(d.Failovers)-app.MaxFailoverRecords:]
	}
	if err := s.setPrimary(d, to); err != nil {
		slog.Warn("failover: promote", "db", d.ID, "member", to, "err", err)
		return
	}
	slog.Warn("db failover", "db", d.ID, "from", app.MemberGroup(from), "to", app.MemberGroup(to), "reason", reason)
	s.emit(store.Event{Time: now, Type: "audit", Project: d.Project, Name: d.ID, User: "auto-failover", Method: "POST",
		Path: "/api/addons/" + d.ID + "/promote", Status: 200, Detail: fmt.Sprintf("member %d promoted: %s", to, reason)})
}

// lsnQuery prints whether the server is in recovery and the newest WAL it
// has (received, or replayed when it has not streamed since its start).
const lsnQuery = `SELECT CASE WHEN pg_is_in_recovery() THEN 't' ELSE 'f' END || '|' ||
 COALESCE(GREATEST(pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn())::text, '')`

type failoverCandidate struct {
	member int
	lsn    uint64
}

// pickFailover chooses the replica with the most WAL (the fewest lost
// writes); on a tie the lower member.
func pickFailover(cands []failoverCandidate) (int, bool) {
	best := -1
	var lsn uint64
	for _, c := range cands {
		if best < 0 || c.lsn > lsn || c.lsn == lsn && c.member < best {
			best, lsn = c.member, c.lsn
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
	d.Primary = n
	if err := s.store.PutDB(d); err != nil {
		return err
	}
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
