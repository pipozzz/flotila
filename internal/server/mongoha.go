package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// MongoDB replica sets (render/ha.go: mongoMember). MongoDB replicates and
// elects its primary without flotila; a loop puts the members into the
// set's configuration (after the first deploy, a member with a new disk on
// another node, a change of the replicas) and records which one is the
// primary, so that the rest of flotila (console, credentials, backups)
// talks to that one.

// mongoHello is what a member's answer to hello says.
type mongoHello struct {
	Role    string   // primary, secondary or other (starting, copying, no set)
	InSet   bool     // it has a set's configuration
	Members []string // the set's members, host:port, sorted
	Written time.Time
}

var mongoHost = regexp.MustCompile(`\d+(?:\.\d+){3}:\d+`)

// parseMongoHello reads the hello script's role|answer (base64, BSON).
func parseMongoHello(out string) (mongoHello, error) {
	role, b64, ok := strings.Cut(strings.TrimSpace(out), "|")
	raw, err := base64.StdEncoding.DecodeString(b64)
	if !ok || err != nil || len(raw) == 0 {
		return mongoHello{}, fmt.Errorf("unexpected answer: %s", truncate(out, 200))
	}
	h := mongoHello{Role: role, InSet: bytes.Contains(raw, []byte("\x02setName\x00"))}
	for _, m := range mongoHost.FindAll(raw, -1) {
		h.Members = append(h.Members, string(m))
	}
	slices.Sort(h.Members)
	h.Members = slices.Compact(h.Members)
	if _, v, ok := bytes.Cut(raw, []byte("\x09lastWriteDate\x00")); ok && len(v) >= 8 {
		h.Written = time.UnixMilli(int64(binary.LittleEndian.Uint64(v))).UTC()
	}
	return h, nil
}

// mongoNode is one running member.
type mongoNode struct {
	member int
	addr   string
	alloc  *api.Allocation
	hello  mongoHello
	err    error
}

// mongoNodes asks the running members, the recorded primary first.
func (s *Server) mongoNodes(ctx context.Context, d *app.Database) ([]mongoNode, error) {
	allocs, _, err := s.nomad.Jobs().Allocations(d.ID, false, nil)
	if err != nil {
		return nil, err
	}
	var out []mongoNode
	for _, a := range allocs {
		m := memberIndex(a.TaskGroup)
		if m < 0 || m >= d.Members() || a.ClientStatus != "running" || a.DesiredStatus != "run" {
			continue
		}
		al, _, err := s.nomad.Allocations().Info(a.ID, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, mongoNode{member: m, alloc: al, addr: allocPort(al, "db")})
	}
	slices.SortFunc(out, func(a, b mongoNode) int {
		if (a.member == d.Primary) != (b.member == d.Primary) {
			if a.member == d.Primary {
				return -1
			}
			return 1
		}
		return a.member - b.member
	})
	for i := range out {
		n := &out[i]
		n.hello, n.err = s.mongoHello(ctx, d, n.alloc)
	}
	return out, nil
}

func (s *Server) mongoHello(ctx context.Context, d *app.Database, al *api.Allocation) (mongoHello, error) {
	out, err := s.execOutFor(ctx, al, d.Kind, render.MongoHello, 5*time.Second)
	if err != nil {
		return mongoHello{}, err
	}
	return parseMongoHello(out)
}

// mongoStep is what the set needs now.
type mongoStep struct {
	primary  int    // the member that is the primary, -1: none
	do       string // "", "initiate", "add" (add or move members), "alone" (drop the others)
	on       int    // the member to do it on
	wait     string // why nothing can be done yet
	want     []mongoWant
	complete bool
}

type mongoWant struct {
	ID   int    `json:"_id"`
	Host string `json:"host"`
}

// planMongoSet compares the members with the set's configuration.
func planMongoSet(d *app.Database, nodes []mongoNode) mongoStep {
	st := mongoStep{primary: -1}
	var hosts, known []string
	inSet, asked := 0, 0
	for _, n := range nodes {
		if n.addr == "" {
			continue
		}
		st.want = append(st.want, mongoWant{n.member, n.addr})
		hosts = append(hosts, n.addr)
		if n.err != nil {
			continue
		}
		asked++
		if n.hello.InSet {
			inSet++
		}
		if n.hello.Role == "primary" && st.primary < 0 {
			st.primary, known = n.member, n.hello.Members
		}
	}
	slices.SortFunc(st.want, func(a, b mongoWant) int { return a.ID - b.ID })
	slices.Sort(hosts)
	if !d.HA() {
		// One server left of a set: the only one that may drop the others.
		for _, n := range nodes {
			switch {
			case n.member != 0 || n.err != nil || n.addr == "":
			case !n.hello.InSet:
				st.do = "initiate"
			case !slices.Equal(n.hello.Members, hosts):
				st.do = "alone"
			default:
				st.complete = true
			}
		}
		return st
	}
	switch {
	case st.primary >= 0:
		missing := slices.ContainsFunc(hosts, func(h string) bool { return !slices.Contains(known, h) })
		st.complete = !missing && len(hosts) == d.Members()
		if missing {
			st.do, st.on = "add", st.primary
		} else if !st.complete {
			st.wait = "a member is not running"
		}
	case inSet > 0:
		st.wait = "the members are electing a primary"
	case len(hosts) < d.Members() || asked < d.Members():
		// All of them must say that there is no set: a first member with
		// a new disk must join the others, not start a set of its own.
		st.wait = "waiting for all members to start"
	default:
		st.do = "initiate"
	}
	return st
}

// mongoSetScript changes the set's configuration, one member at a time as
// MongoDB requires; each step may run again.
func mongoSetScript(st mongoStep) string {
	want, _ := json.Marshal(st.want)
	return mongoPrelude() + `const want = ` + string(want) + `;
const primary = () => { for (let i = 0; i < 60; i++) { if (db.hello().isWritablePrimary) return; sleep(500); } throw new Error('no primary after 30 s'); };
` + map[string]string{
		"initiate": `try { rs.initiate({_id: 'flotila', members: [want[0]]}); } catch (e) { if (e.codeName !== 'AlreadyInitialized') throw e; }
primary();
`,
		"alone": `const c = rs.conf();
c.members = c.members.filter(m => m._id === want[0]._id);
if (!c.members.length) throw new Error('this server is not a member of its set');
c.members[0].host = want[0].host; c.version++;
const r = rs.reconfig(c, {force: true});
if (!r.ok) throw new Error(r.errmsg);
primary();
`,
	}[st.do] + `if (` + fmt.Sprint(st.do != "alone") + `) for (const w of want) for (let i = 0; ; i++) {
  const c = rs.conf(), m = c.members.find(m => m._id === w._id);
  if (m && m.host === w.host) break;
  if (m) m.host = w.host; else c.members.push(w);
  c.version++;
  try { rs.reconfig(c); break; } catch (e) { if (i >= 20) throw e; sleep(1000); }
}
say(rs.conf().members.map(m => m.host));`
}

// MongoSets runs on every replica; the one holding the lease looks after
// the replica sets.
func (s *Server) MongoSets(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("mongo-sets", func() { s.mongoSetsOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) mongoSetsOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	names, err := s.store.ListDBs()
	if err != nil {
		return
	}
	held := false
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil || !d.MongoSet() || s.dbArchived(d) {
			continue
		}
		if !held { // only a cluster with a set writes the lease
			if held, err = s.store.TakeMongoSetsLease(replicaID, now, now.Add(time.Minute)); err != nil || !held {
				return
			}
		}
		if err := s.mongoSet(ctx, d, now); err != nil {
			slog.Warn("mongodb replica set", "db", d.ID, "err", err)
		}
	}
}

func (s *Server) mongoSet(ctx context.Context, d *app.Database, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	nodes, err := s.mongoNodes(ctx, d)
	if err != nil || len(nodes) == 0 {
		return err // no member runs: service_down's
	}
	st := planMongoSet(d, nodes)
	if st.primary >= 0 && st.primary != d.Primary {
		if err := s.mongoElected(d.ID, d.Primary, st.primary, now); err != nil {
			return err
		}
	}
	if st.do == "" {
		return nil
	}
	i := slices.IndexFunc(nodes, func(n mongoNode) bool { return n.member == st.on })
	if i < 0 {
		return nil
	}
	var hosts []string
	if err := s.mongosh(ctx, d, nodes[i].alloc, 45*time.Second, mongoSetScript(st), &hosts); err != nil {
		return fmt.Errorf("%s: %w", st.do, err)
	}
	slog.Info("mongodb replica set changed", "db", d.ID, "step", st.do, "members", strings.Join(hosts, " "))
	return nil
}

// mongoElected records the primary MongoDB elected. The record is read
// again: the members took a while to answer.
func (s *Server) mongoElected(id string, from, to int, now time.Time) error {
	d, err := s.store.GetDB(id)
	if err != nil || d.Primary != from {
		return err
	}
	const reason = "the previous primary stopped or lost the others; MongoDB elected a new one"
	d.Failovers = append(d.Failovers, app.DBFailoverRecord{Time: now, From: from, To: to, Reason: reason})
	if n := len(d.Failovers); n > app.MaxFailoverRecords {
		d.Failovers = d.Failovers[n-app.MaxFailoverRecords:]
	}
	if err := s.setPrimary(d, to); err != nil {
		return err
	}
	slog.Warn("mongodb primary changed", "db", id, "from", app.MemberGroup(from), "to", app.MemberGroup(to))
	s.emit(store.Event{Time: now, Type: "audit", Project: d.Project, Name: id, User: "auto-failover", Method: "POST",
		Path: "/api/addons/" + id + "/promote", Status: 200, Detail: fmt.Sprintf("member %d is the primary: %s", to, reason)})
	return nil
}

// promoteMongo makes member n the primary: it calls an election it wins
// once it has everything the primary wrote.
func (s *Server) promoteMongo(ctx context.Context, d *app.Database, n int) error {
	nodes, err := s.mongoNodes(ctx, d)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(nodes, func(x mongoNode) bool { return x.member == n })
	if i < 0 {
		return fmt.Errorf("member %d is not running", n)
	}
	switch h := nodes[i].hello; {
	case nodes[i].err != nil:
		return nodes[i].err
	case h.Role == "primary":
	case h.Role != "secondary":
		return fmt.Errorf("member %d is not ready: it is still starting or copying the data", n)
	default:
		var ok bool
		if err := s.mongosh(ctx, d, nodes[i].alloc, 30*time.Second, mongoPrelude()+`const r = admin.runCommand({replSetStepUp: 1});
if (!r.ok) throw new Error(r.errmsg);
for (let i = 0; i < 20 && !db.hello().isWritablePrimary; i++) sleep(500);
say(db.hello().isWritablePrimary);`, &ok); err != nil {
			return err
		} else if !ok {
			return errors.New("the member did not win the election; try again")
		}
	}
	return s.setPrimary(d, n)
}

// resyncMongo makes member n drop its data and copy it again.
func (s *Server) resyncMongo(ctx context.Context, d *app.Database, n int) error {
	nodes, err := s.mongoNodes(ctx, d)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(nodes, func(x mongoNode) bool { return x.member == n })
	if i < 0 {
		return fmt.Errorf("member %d is not running", n)
	}
	if nodes[i].hello.Role == "primary" {
		return fmt.Errorf("member %d is the primary; only a replica can copy the data again", n)
	}
	// Its data goes: the others must be up and complete.
	for _, x := range nodes {
		if x.member != n && (x.err != nil || x.hello.Role != "primary" && x.hello.Role != "secondary") {
			return fmt.Errorf("member %d is not up to date; it is needed while member %d copies the data", x.member, n)
		}
	}
	if len(nodes) < d.Members() {
		return errors.New("a member is not running; it is needed while another one copies the data")
	}
	if _, err := s.execOut(ctx, nodes[i].alloc, d.Kind, []string{"touch", app.Kinds[d.Kind].DataDir + "/flotila-resync"}); err != nil {
		return err
	}
	return s.nomad.Allocations().Restart(nodes[i].alloc, d.Kind, nil)
}

// fillMongoMembers adds the roles and lags to the members list.
func (s *Server) fillMongoMembers(ctx context.Context, d *app.Database, out []dbMember) {
	nodes, err := s.mongoNodes(ctx, d) // the primary first: it is never behind
	if err != nil {
		return
	}
	var written time.Time
	for _, n := range nodes {
		if n.hello.Role == "primary" {
			written = n.hello.Written
		}
	}
	for _, n := range nodes {
		m := &out[n.member]
		switch {
		case n.err != nil:
			m.Error = n.err.Error()
		case n.hello.Role == "primary":
			m.Role = "primary"
		default:
			m.Role, m.Streaming = "replica", n.hello.Role == "secondary"
			if m.Streaming && n.hello.Written.Before(written) {
				m.LagSeconds = written.Sub(n.hello.Written).Seconds()
			}
		}
	}
}

// assignMemberPort gives a MongoDB database with replicas its fixed ports,
// free over all databases (each takes a block for the most members).
func (s *Server) assignMemberPort(d *app.Database) error {
	if d.Kind != "mongodb" || !d.HA() || d.MemberPort > 0 {
		return nil
	}
	p, err := s.freeMemberPort()
	if err == nil {
		d.MemberPort = p
	}
	return err
}

// replicatedPorts are the blocks of fixed ports kept for databases with
// replicas (MongoDB's cannot run without).
const replicatedPorts = 60

// freeMemberPort is the first of a block of fixed ports no database has.
func (s *Server) freeMemberPort() (int, error) {
	used, err := s.memberPorts("", false)
	if err != nil {
		return 0, err
	}
	if free := freeMemberPorts(used); len(free) > 0 {
		return free[0], nil
	}
	return 0, fmt.Errorf("no free ports for the members (%d-%d)", app.MemberPortMin, app.MemberPortMax)
}

// freeMemberPorts are the first ports of the blocks not in used.
func freeMemberPorts(used map[int]bool) []int {
	var out []int
	for p := app.MemberPortMin; p+app.MaxReplicas <= app.MemberPortMax; p += app.MaxReplicas + 1 {
		if !used[p] {
			out = append(out, p)
		}
	}
	return out
}

// memberPorts are the fixed ports of the databases other than except,
// fresh: read from the leader.
func (s *Server) memberPorts(except string, fresh bool) (map[int]bool, error) {
	list, get := s.store.ListDBs, s.store.GetDB
	if fresh {
		list, get = s.store.ListDBsFresh, s.store.GetDBFresh
	}
	names, err := list()
	if err != nil {
		return nil, err
	}
	used := map[int]bool{}
	for _, n := range names {
		if n == except {
			continue
		}
		o, err := get(n)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		if o.MemberPort > 0 {
			used[o.MemberPort] = true
		}
	}
	trash, err := s.store.ListTrash("") // comes back with its ports
	if err != nil {
		return nil, err
	}
	for _, e := range trash {
		if o, err := e.DB(); err == nil && o != nil {
			used[o.MemberPort] = true
		}
	}
	return used, nil
}

// mongoNotReady is why the next member must not be stopped yet, "" when it
// may (or the database is not a MongoDB replica set).
func (s *Server) mongoNotReady(d *app.Database) string {
	if d.Kind != "mongodb" || !d.HA() {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	nodes, err := s.mongoNodes(ctx, d)
	if err != nil {
		return err.Error()
	}
	primary, ready := false, 0
	for _, n := range nodes {
		if n.err == nil && (n.hello.Role == "primary" || n.hello.Role == "secondary") {
			ready++
			primary = primary || n.hello.Role == "primary"
		}
	}
	if ready < d.Members() || !primary {
		return fmt.Sprintf("%d of %d members are up to date", ready, d.Members())
	}
	return ""
}
