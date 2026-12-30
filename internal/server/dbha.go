package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Databases with replicas (render/ha.go): each member has its own volume,
// the variable's PRIMARY names the primary, and a promote only changes it.

// ensureDBVolumes creates each member's data volume. A replica's volume
// goes to the roomiest node without another member's volume, so losing
// one node leaves a member; with a single node, members share it and the
// returned warning says so.
func (s *Server) ensureDBVolumes(d *app.Database) (string, error) {
	if !d.HA() {
		return "", s.ensureVolume(d)
	}
	used := map[string]bool{}
	for i := range d.Members() {
		if v, err := s.findVolume(d.MemberVolume(i)); err != nil {
			return "", err
		} else if v != nil {
			used[v.NodeID] = true
		}
	}
	var shared []string
	for i := range d.Members() {
		name := d.MemberVolume(i)
		if v, err := s.findVolume(name); err != nil {
			return "", err
		} else if v != nil {
			continue
		}
		node := s.placedNode(d.Placement, func(id string) bool { return !used[id] })
		if node == "" {
			node = s.placedNode(d.Placement, nil)
			shared = append(shared, app.MemberGroup(i))
		}
		n, err := s.ensureVol(name, node, 0)
		if err != nil {
			return "", err
		}
		used[n] = true
	}
	if len(shared) > 0 {
		return fmt.Sprintf("no other node for %s: members share a node, so losing it loses them all", strings.Join(shared, ", ")), nil
	}
	return "", nil
}

// syncDBRole writes the primary's group into the database's variable (the
// members read it) for a database with replicas.
func (s *Server) syncDBRole(d *app.Database) error {
	if !d.HA() || d.Kind == "mongodb" { // MongoDB's members agree among themselves
		return nil
	}
	return s.store.SetDBVars(d.ID, map[string]string{render.PrimaryKey: app.MemberGroup(d.Primary)})
}

// linksTo lists the apps with a link to db that matches (the read-only
// endpoint, the pooler).
func (s *Server) linksTo(db string, match func(app.DBLink) bool) ([]string, error) {
	names, err := s.store.List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil {
			continue
		}
		if slices.ContainsFunc(a.Databases, func(l app.DBLink) bool { return l.DB == db && match(l) }) {
			out = append(out, n)
		}
	}
	return out, nil
}

// dbMember is one server of a database with replicas.
type dbMember struct {
	Member int    `json:"member"`
	Group  string `json:"group"`
	// Role: primary, replica or "" (not running); Primary: the member the
	// variable names (a promote in progress has Role and Primary differ).
	Role    string `json:"role,omitempty"`
	Primary bool   `json:"primary"`
	Node    string `json:"node,omitempty"`
	Alloc   string `json:"alloc,omitempty"`
	Status  string `json:"status"` // the allocation's: running, pending, ...
	// Replicas: streaming from the primary, and how far behind the replay
	// is (postgres: bytes of WAL received but not applied, seconds since
	// the last applied transaction, 0 when it is streaming and has applied
	// all it received;
	// mysql, mariadb: replicating, and the seconds behind it reports).
	Streaming  bool    `json:"streaming,omitempty"`
	LagBytes   int64   `json:"lag_bytes,omitempty"`
	LagSeconds float64 `json:"lag_seconds,omitempty"`
	Error      string  `json:"error,omitempty"`
}

// memberQuery prints role|streaming|lag bytes|lag seconds.
const memberQuery = `SELECT CASE WHEN pg_is_in_recovery() THEN 'replica' ELSE 'primary' END
 || '|' || COALESCE((SELECT status = 'streaming' FROM pg_stat_wal_receiver LIMIT 1), false)
 || '|' || COALESCE(pg_wal_lsn_diff(pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn()), 0)::bigint
 || '|' || CASE WHEN NOT pg_is_in_recovery() THEN 0
 WHEN pg_last_wal_receive_lsn() = pg_last_wal_replay_lsn() AND EXISTS (SELECT 1 FROM pg_stat_wal_receiver WHERE status = 'streaming') THEN 0
 ELSE COALESCE(EXTRACT(EPOCH FROM now() - pg_last_xact_replay_timestamp()), 0) END::numeric(12,1)`

// dbMembers reports each member, asking the running ones with psql.
func (s *Server) dbMembers(ctx context.Context, d *app.Database) []dbMember {
	out := make([]dbMember, d.Members())
	for i := range out {
		out[i] = dbMember{Member: i, Group: app.MemberGroup(i), Primary: i == d.Primary, Status: "missing"}
	}
	allocs, _, err := s.nomad.Jobs().Allocations(d.ID, false, store.Stale)
	if err != nil {
		return out
	}
	// Per group the running allocation, else the newest.
	slices.SortFunc(allocs, func(a, b *api.AllocationListStub) int {
		if (a.ClientStatus == "running") != (b.ClientStatus == "running") {
			if a.ClientStatus == "running" {
				return -1
			}
			return 1
		}
		return int(b.CreateIndex) - int(a.CreateIndex)
	})
	for _, stub := range allocs {
		i := slices.IndexFunc(out, func(m dbMember) bool { return m.Group == stub.TaskGroup })
		if i < 0 || out[i].Alloc != "" {
			continue
		}
		m := &out[i]
		m.Alloc, m.Node, m.Status = stub.ID[:8], stub.NodeName, stub.ClientStatus
		if stub.ClientStatus != "running" || d.Kind == "mongodb" {
			continue
		}
		al, _, err := s.nomad.Allocations().Info(stub.ID, store.Stale)
		if err != nil {
			m.Error = err.Error()
			continue
		}
		cmd, fields := []string{"psql", "-h", "/var/run/postgresql", "-U", app.DBUser, "-d", "postgres", "-qAtc", memberQuery}, 4
		if d.Kind != "postgres" {
			cmd, fields = []string{"sh", "-c", render.MyMemberStatus(d.Kind)}, 3
		}
		res, err := s.execOut(ctx, al, d.Kind, cmd)
		if err != nil {
			m.Error = err.Error()
			continue
		}
		f := strings.Split(strings.TrimSpace(res), "|")
		if len(f) != fields {
			m.Error = "unexpected answer: " + res
			continue
		}
		m.Role, m.Streaming = f[0], f[1] == "true"
		if fields == 3 {
			m.LagSeconds, _ = strconv.ParseFloat(f[2], 64)
			continue
		}
		m.LagBytes, _ = strconv.ParseInt(f[2], 10, 64)
		m.LagSeconds, _ = strconv.ParseFloat(f[3], 64)
	}
	if d.Kind == "mongodb" {
		s.fillMongoMembers(ctx, d, out)
	}
	return out
}

// execOut runs a command in a task and returns its output (exit code 0).
func (s *Server) execOut(ctx context.Context, al *api.Allocation, task string, cmd []string) (string, error) {
	return s.execOutFor(ctx, al, task, cmd, 10*time.Second)
}

// execOutFor is execOut with its own time limit.
func (s *Server) execOutFor(ctx context.Context, al *api.Allocation, task string, cmd []string, limit time.Duration) (string, error) {
	// Not only pointless: an exec into a stopped container can crash the
	// Nomad agent (seen with 2.1.1).
	if st := al.TaskStates[task]; st != nil && st.State != "running" {
		return "", fmt.Errorf("%s is not running", task)
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var out, errOut bytes.Buffer
	code, err := s.execFull(ctx, al, task, cmd, nil, &out, &errOut)
	if err != nil {
		return "", err
	}
	if code != 0 {
		msg := strings.TrimSpace(errOut.String())
		if msg == "" {
			msg = fmt.Sprintf("exit code %d", code)
		}
		return "", errors.New(msg)
	}
	return out.String(), nil
}

// haDB loads a database for the HA endpoints.
func (s *Server) haDB(w http.ResponseWriter, r *http.Request) *app.Database {
	d, err := s.store.GetDB(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil
	} else if err != nil {
		httpErr(w, 500, err)
		return nil
	}
	if !d.HA() {
		httpErr(w, 422, errors.New("the database has no replicas"))
		return nil
	}
	return d
}

// getDBMembers: GET /api/addons/{name}/members.
func (s *Server) getDBMembers(w http.ResponseWriter, r *http.Request) {
	d := s.haDB(w, r)
	if d == nil {
		return
	}
	out := map[string]any{"primary": d.Primary, "members": s.dbMembers(r.Context(), d)}
	if d.Stable() {
		out["address"] = fmt.Sprintf("%s:%d", app.StableHost(d.ID), d.MemberPort)
	}
	writeJSON(w, out)
}

// memberArg reads {"member": n} and checks it names a member.
func memberArg(w http.ResponseWriter, r *http.Request, d *app.Database) (int, bool) {
	var req struct {
		Member *int `json:"member"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&req); err != nil || req.Member == nil {
		httpErr(w, 400, errors.New(`body: {"member": <number>}`))
		return 0, false
	}
	if *req.Member < 0 || *req.Member >= d.Members() {
		httpErr(w, 422, fmt.Errorf("member %d does not exist (0-%d)", *req.Member, d.Members()-1))
		return 0, false
	}
	return *req.Member, true
}

// promoteDB: POST /api/addons/{name}/promote {"member": n}. The member becomes
// the primary; the old primary, once it notices (or when its node comes
// back), restarts as a replica and copies the data from the new one.
// Writes the old primary made after the member's last received WAL are
// lost: with the old primary running, the member waits for its last WAL.
func (s *Server) promoteDB(w http.ResponseWriter, r *http.Request) {
	d := s.haDB(w, r)
	if d == nil {
		return
	}
	n, ok := memberArg(w, r, d)
	if !ok {
		return
	}
	if n == d.Primary {
		httpErr(w, 409, fmt.Errorf("member %d is the primary already", n))
		return
	}
	old := d.Primary
	set := s.setPrimary
	if d.Kind == "mongodb" {
		set = func(d *app.Database, n int) error { return s.promoteMongo(r.Context(), d, n) }
	}
	if err := set(d, n); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("db primary changed", "db", d.ID, "from", app.MemberGroup(old), "to", app.MemberGroup(n))
	writeJSON(w, map[string]any{"primary": n, "previous": old})
}

// resyncDB: POST /api/addons/{name}/resync {"member": n}. The replica drops
// its data and copies it from the primary again (after it fell too far
// behind and its slot lost WAL it needed).
func (s *Server) resyncDB(w http.ResponseWriter, r *http.Request) {
	d := s.haDB(w, r)
	if d == nil {
		return
	}
	n, ok := memberArg(w, r, d)
	if !ok {
		return
	}
	if n == d.Primary {
		httpErr(w, 409, fmt.Errorf("member %d is the primary; only a replica can copy the data again", n))
		return
	}
	if d.Kind == "mongodb" {
		if err := s.resyncMongo(r.Context(), d, n); err != nil {
			httpErr(w, 409, err)
			return
		}
	} else if err := s.store.SetDBVars(d.ID, map[string]string{render.ResyncKey(app.MemberGroup(n)): strconv.FormatInt(time.Now().UnixNano(), 36)}); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("db replica resync", "db", d.ID, "member", n)
	writeJSON(w, map[string]any{"member": n})
}
