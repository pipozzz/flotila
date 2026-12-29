package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Moving a database to other nodes (#977). A volume lives on one node, so
// a server moves by being made anew on the other node, where it copies the
// data as a replica: a replica first, the primary after another member has
// taken over. A database with one server gets temporary replicas for the
// time of the move.
//
// The move is part of the database's record (app.DBMove). A loop, on the
// control-plane replica that holds its lease, looks every few seconds at
// where the volumes are and how the members replicate (planMove) and takes
// the next step; a step may run again after a crash. Every write of the
// record is check-and-set, so a failover at the same time is not lost.
// While a move is on, other changes of the database answer 409 (moveGate).

const (
	moveWait  = 15 * time.Minute // for the database to be healthy before anything is changed
	moveLimit = 12 * time.Hour   // for one step (a server's copy of the data)
	// moveRegisterAgain: a server to be stopped that still runs after this
	// long is stopped again (a crash before the job was registered).
	moveRegisterAgain = time.Minute
)

// moveBlocked are the routes that would change a moving database.
var moveBlocked = map[string]bool{
	"PUT /api/addons/{name}":                     true,
	"POST /api/addons/{name}/restore":            true,
	"POST /api/addons/{name}/refresh":            true,
	"POST /api/addons/{name}/import":             true,
	"POST /api/addons/{name}/update":             true,
	"POST /api/addons/{name}/upgrade":            true,
	"POST /api/addons/{name}/rotate":             true,
	"POST /api/addons/{name}/promote":            true,
	"POST /api/addons/{name}/resync":             true,
	"DELETE /api/addons/{name}/extensions/{ext}": true,
}

// moveGate answers 409 to a change of a database that is moving. One whose
// move stopped halfway can still be purged (not moved to the trash: it
// could not start from there).
func (s *Server) moveGate(w http.ResponseWriter, r *http.Request) bool {
	del := r.Pattern == "DELETE /api/addons/{name}"
	if !moveBlocked[r.Pattern] && !del || isDryRun(r) {
		return true
	}
	d, err := s.store.GetDB(r.PathValue("name"))
	if err != nil || d.Move == nil || del && !d.Move.Running() && r.URL.Query().Get("purge") == "true" {
		return true // the handler answers for a missing one
	}
	if d.Move.Running() {
		httpErr(w, 409, fmt.Errorf("the database is moving (%s); wait for it", d.Move.To))
	} else {
		httpErr(w, 409, fmt.Errorf("the database's move (%s) stopped halfway; continue it, or move the database elsewhere, first (POST /api/addons/%s/move)", d.Move.To, d.ID))
	}
	return false
}

// postDBMove: POST /api/addons/{name}/move starts a move, or goes on with
// one that stopped (202). Body: {"pool"}, {"node"} (one server) or
// {"member","node"}; empty: the stopped move as it was.
func (s *Server) postDBMove(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetDBFresh(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	var to app.DBMoveTarget
	if b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<12)); len(strings.TrimSpace(string(b))) > 0 {
		if err := json.Unmarshal(b, &to); err != nil {
			httpErr(w, 400, errors.New(`body must be {"pool": "<node pool>"}, {"node": "<node>"} or {"member": <n>, "node": "<node>"}`))
			return
		}
	}
	if d.Move.Running() {
		httpErr(w, 409, fmt.Errorf("the database is moving already (%s)", d.Move.To))
		return
	}
	if to == (app.DBMoveTarget{}) && d.Move != nil {
		to = d.Move.To
	}
	if !slices.Contains(app.MoveKinds, d.Kind) {
		httpErr(w, 422, fmt.Errorf("%s cannot move by itself (only %s): create a new one there and restore a backup into it", d.Kind, strings.Join(app.MoveKinds, ", ")))
		return
	}
	if d.Move == nil {
		if busy := s.dbBusy(d); busy != "" {
			httpErr(w, 409, fmt.Errorf("%s; move the database once it is done", busy))
			return
		}
	}
	vols, err := s.memberVolumes(d)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	snap, err := s.capacitySnapshot(r.Context(), true)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	size, disks := s.moveSizes(d)
	mv, code, err := planTargets(d, to, vols, snap, size, disks)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	// The new place obeys the policies like a save would.
	after := *d
	after.Placement = cmp.Or(mv.Placement, d.Placement)
	if ps, err := s.policiesFor(d.Project); err != nil {
		httpErr(w, 500, err)
		return
	} else if v := dbViolations(ps, &after); poolOf(after.Placement) != poolOf(d.Placement) && v.Error() != nil {
		httpErr(w, 422, v.Error())
		return
	}
	now := time.Now().UTC()
	mv.ID, mv.By, mv.Started, mv.StepStarted = maintID(), who(r).Name, now, now
	errMoving := errors.New("the database is moving already")
	d, err = s.store.UpdateDB(d.ID, func(cur *app.Database) error {
		if cur.Move.Running() {
			return errMoving
		}
		if old := cur.Move; old != nil { // goes on from where it stopped
			mv.Temp, mv.Held, mv.Moved, mv.Status = old.Temp, old.Held, old.Moved, app.MoveMoving
		}
		cur.Move = mv
		return nil
	})
	switch {
	case errors.Is(err, errMoving):
		httpErr(w, 409, err)
		return
	case err != nil:
		httpErr(w, 500, err)
		return
	}
	slog.Info("db move queued", "db", d.ID, "to", mv.To.String(), "by", mv.By)
	writeJSONCode(w, http.StatusAccepted, map[string]any{"addon": d.ID, "move": mv})
}

// memberVolumes is the node of each member's volume (none: absent).
func (s *Server) memberVolumes(d *app.Database) (map[int]string, error) {
	vols, _, err := s.nomad.HostVolumes().List(&api.HostVolumeListRequest{}, nil)
	if err != nil {
		return nil, err
	}
	out := map[int]string{}
	for i := range d.Members() {
		for _, v := range vols {
			if v.Name == d.MemberVolume(i) && (v.Namespace == "" || v.Namespace == defaultNS) {
				out[i] = v.NodeID
			}
		}
	}
	return out, nil
}

// moveSizes: the database's last measured size and the nodes' free disk
// (empty when the volumes were not measured yet).
func (s *Server) moveSizes(d *app.Database) (int64, map[string]int64) {
	var size int64
	if u, err := s.store.VolumeUsage(d.ID); err == nil {
		for _, v := range u.Volumes {
			size = max(size, v.Bytes)
		}
	}
	free := map[string]int64{}
	if st, _, err := s.store.VolumeUsageState(); err == nil && st != nil {
		for id, n := range st.Nodes {
			if n != nil && n.Error == "" && n.TotalBytes > 0 {
				free[id] = n.FreeBytes
			}
		}
	}
	return size, free
}

// moveTemps is how many temporary replicas a database with one server
// needs: MongoDB elects a primary among three.
func moveTemps(kind string) int {
	if kind == "mongodb" {
		return 2
	}
	return 1
}

// planTargets checks a move and picks each member's node: where it is when
// that is good, else the node with the most free memory. The error comes
// with its HTTP status.
func planTargets(d *app.Database, to app.DBMoveTarget, vols map[int]string, snap *capSnapshot, size int64, disks map[string]int64) (*app.DBMove, int, error) {
	bad := func(code int, f string, a ...any) (*app.DBMove, int, error) { return nil, code, fmt.Errorf(f, a...) }
	temps := 0
	if d.Move != nil {
		temps = d.Move.Temp
	}
	servers := d.Members() - temps // the ones that stay
	mv := &app.DBMove{To: to, Status: app.MoveWaiting, Nodes: map[int]string{}}

	dem := app.DBDemands(d)[0]
	needCPU, needMem := int64(dem.CPU), int64(dem.MemoryMB)
	if !d.HA() { // the replica's setup task beside the server
		grown := *d
		grown.Replicas = moveTemps(d.Kind)
		dem = app.DBDemands(&grown)[0]
		needCPU, needMem = int64(dem.CPU), int64(dem.MemoryMB)
	}
	nodes := map[string]*app.CapNode{}
	var order []*app.CapNode
	for i := range snap.Nodes {
		n := snap.Nodes[i].CapNode
		nodes[n.ID] = &n
		order = append(order, &n)
	}
	name := func(id string) string {
		if n := nodes[id]; n != nil {
			return n.Name
		}
		return "a node that is not ready"
	}
	// why: what keeps a server off n ("" when it has room).
	why := func(n *app.CapNode) string {
		switch {
		case snap.Homes != nil && !slices.Contains(snap.Homes, n.ID):
			return "was made by an autoscaling group, which does not keep data"
		case n.MemoryMB < needMem || n.CPU < needCPU:
			return fmt.Sprintf("has %d MB of memory and %d MHz free; the server needs %d MB and %d MHz", n.MemoryMB, n.CPU, needMem, needCPU)
		}
		if free, ok := disks[n.ID]; ok && size > 0 && free < size+size/5 {
			return fmt.Sprintf("has %s of disk free; the database takes %s", app.FmtMB(free>>20), app.FmtMB(size>>20))
		}
		return ""
	}
	take := func(n *app.CapNode) {
		n.CPU, n.MemoryMB = n.CPU-needCPU, n.MemoryMB-needMem
		if _, ok := disks[n.ID]; ok {
			disks[n.ID] -= size
		}
	}
	find := func(s string) *app.CapNode {
		for _, n := range order {
			if n.Name == s || n.ID == s {
				return n
			}
		}
		return nil
	}

	switch {
	case to.Pool != "" && (to.Node != "" || to.Member != nil):
		return bad(400, "give a pool, or a node (with the member it is for)")
	case to.Node == "" && to.Pool == "":
		return bad(400, `where to? {"pool": "<node pool>"} or {"node": "<node>"}`)
	case to.Node != "":
		n := find(to.Node)
		if n == nil {
			return bad(422, "node %q is not there, or not ready and eligible", to.Node)
		}
		mv.To.Node = n.Name
		m := 0
		if to.Member != nil {
			m = *to.Member
		} else if servers > 1 {
			return bad(422, "the database has %d servers: say which one goes to node %s (\"member\"), or move all of them to a pool", servers, n.Name)
		}
		if m < 0 || m >= servers {
			return bad(422, "member %d does not exist (0-%d)", m, servers-1)
		}
		for i := range servers {
			mv.Nodes[i] = vols[i]
		}
		if d.Move != nil && servers > 1 { // the others go on to where they were going
			maps.Copy(mv.Nodes, d.Move.Nodes)
		}
		for i := range servers {
			if i != m && mv.Nodes[i] == n.ID {
				return bad(422, "node %s holds %s already: losing it would lose both", n.Name, app.MemberGroup(i))
			}
		}
		if d.Move == nil && vols[m] == n.ID {
			return bad(409, "the database is on node %s already", n.Name)
		}
		if vols[m] != n.ID {
			if w := why(n); w != "" {
				return bad(422, "node %s %s", n.Name, w)
			}
			take(n)
		}
		mv.Nodes[m] = n.ID
		pools := d.Placement.PoolNames()
		if d.Move != nil && d.Move.Placement != nil && servers > 1 {
			pools, mv.Placement = d.Move.Placement.PoolNames(), d.Move.Placement
		}
		if !slices.Contains(pools, n.Pool) {
			if servers > 1 {
				return bad(422, "node %s is in pool %s; the database's servers are in %s: move all of them to the pool instead", n.Name, n.Pool, strings.Join(pools, " or "))
			}
			mv.Placement = &app.Placement{Pool: n.Pool}
		}
	default: // a pool
		if _, ok := snap.Pools[to.Pool]; !ok {
			return bad(422, "no node is in pool %q", to.Pool)
		}
		used := map[string]bool{}
		for i := range servers { // what is there already stays
			if n := nodes[vols[i]]; n != nil && n.Pool == to.Pool && !used[n.ID] {
				mv.Nodes[i], used[n.ID] = n.ID, true
			}
		}
		if len(mv.Nodes) == servers && d.Move == nil && poolOf(d.Placement) == to.Pool {
			return bad(409, "the database is in pool %s already; to change its node, name the node", to.Pool)
		}
		for i := range servers {
			if mv.Nodes[i] != "" {
				continue
			}
			var best *app.CapNode
			var no []string
			for _, n := range order {
				switch {
				case n.Pool != to.Pool:
				case used[n.ID]:
					no = append(no, "node "+n.Name+" holds another server of it")
				default:
					if w := why(n); w != "" {
						no = append(no, "node "+n.Name+" "+w)
					} else if best == nil || n.MemoryMB > best.MemoryMB {
						best = n
					}
				}
			}
			if best == nil {
				if len(no) == 0 {
					no = []string{"it has no ready node"}
				}
				return bad(422, "pool %s has no node for %s: %s", to.Pool, app.MemberGroup(i), strings.Join(no, "; "))
			}
			mv.Nodes[i], used[best.ID] = best.ID, true
			take(best)
		}
		if d.Placement == nil || d.Placement.Pool != to.Pool && !(d.Placement.Pool == "" && to.Pool == app.DefaultPool) || d.Placement.Prefer {
			mv.Placement = &app.Placement{Pool: to.Pool}
		}
	}

	if d.Move != nil { // its temporary replicas stay where they are
		for i := servers; i < d.Members(); i++ {
			mv.Nodes[i] = cmp.Or(vols[i], d.Move.Nodes[i])
		}
		return mv, 0, nil
	}
	if servers > 1 {
		return mv, 0, nil
	}
	// The temporary replicas: on another node of the pools when one has
	// room, else beside the server, else at its new place.
	pools := append(d.Placement.PoolNames(), nodes[mv.Nodes[0]].Pool)
	rank := func(n *app.CapNode) int {
		switch n.ID {
		case vols[0]:
			return 1
		case mv.Nodes[0]:
			return 2
		}
		return 0
	}
	for i := 1; i <= moveTemps(d.Kind); i++ {
		var best *app.CapNode
		for _, n := range order {
			if !slices.Contains(pools, n.Pool) || why(n) != "" {
				continue
			}
			if best == nil || rank(n) < rank(best) || rank(n) == rank(best) && n.MemoryMB > best.MemoryMB {
				best = n
			}
		}
		if best == nil {
			return bad(422, "the move to node %s needs room for a temporary replica (%d MB of memory, %d MHz) on some node of pool %s", name(mv.Nodes[0]), needMem, needCPU, strings.Join(slices.Compact(pools), " or "))
		}
		mv.Nodes[i] = best.ID
		take(best)
	}
	return mv, 0, nil
}

// moveStep is what a move does next.
type moveStep struct {
	do     string // wait, hold, replace, release, promote, finish
	member int
	why    string // wait: for what
}

// memberReady: the member serves its role: the primary is one, a replica
// follows it with little lag.
func memberReady(kind string, m dbMember) bool {
	if m.Primary {
		return m.Role == "primary"
	}
	return m.Role == "replica" && m.Streaming && (m.LagSeconds <= 30 || kind == "postgres" && m.LagBytes == 0)
}

// planMove looks at where the volumes are and how the members do.
func planMove(d *app.Database, vols map[int]string, members []dbMember) moveStep {
	mv := d.Move
	if mv.Held != nil {
		if m := *mv.Held; vols[m] == mv.Nodes[m] {
			return moveStep{do: "release", member: m}
		} else {
			return moveStep{do: "replace", member: m}
		}
	}
	// Whether all are ready, but one that is about to be made anew.
	notReady := func(but int) string {
		for _, m := range members {
			if m.Member == but || memberReady(d.Kind, m) {
				continue
			}
			switch {
			case m.Primary && m.Role == "":
				return app.MemberGroup(m.Member) + " starts"
			case m.Primary:
				return app.MemberGroup(m.Member) + " takes over as the primary"
			case m.Role == "":
				return app.MemberGroup(m.Member) + " starts and copies the data"
			}
			return app.MemberGroup(m.Member) + " copies the data and catches up"
		}
		return ""
	}
	next := -1
	for i := range members {
		if vols[i] != mv.Nodes[i] && (next < 0 || next == d.Primary) { // the primary last
			next = i
		}
	}
	switch {
	case next < 0:
		if mv.Temp > 0 && d.Primary == 0 && memberReady(d.Kind, members[0]) {
			return moveStep{do: "finish"} // the temporary replicas go anyway
		}
		if why := notReady(-1); why != "" {
			return moveStep{do: "wait", why: why}
		}
		if mv.Temp > 0 && d.Primary != 0 {
			return moveStep{do: "promote", member: 0}
		}
		return moveStep{do: "finish"}
	case next != d.Primary:
		// Without it, every other one must be complete.
		if why := notReady(next); why != "" {
			return moveStep{do: "wait", why: why}
		}
		return moveStep{do: "hold", member: next}
	}
	if why := notReady(-1); why != "" {
		return moveStep{do: "wait", why: why}
	}
	// Another one takes over: one that stays, if there is one.
	for i := range members {
		if i != d.Primary {
			return moveStep{do: "promote", member: i}
		}
	}
	return moveStep{do: "wait", why: "a replica to take over"} // never: a move has two servers at least
}

// DBMoves advances the databases' moves until ctx ends.
func (s *Server) DBMoves(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("db-moves", func() { s.movesOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) movesOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	names, err := s.store.ListDBs()
	if err != nil {
		slog.Warn("db moves: list databases", "err", err)
		return
	}
	held := false
	for _, d := range s.store.GetDBs(names) {
		if d == nil || !d.Move.Running() || s.dbArchived(d) {
			continue
		}
		if !held { // only a cluster with a move writes the lease
			if held, err = s.store.TakeDBMovesLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !held {
				return
			}
		}
		if d, err = s.store.GetDBFresh(d.ID); err != nil || !d.Move.Running() {
			continue
		}
		if err := s.moveAdvance(ctx, d, now); err != nil {
			slog.Warn("db move", "db", d.ID, "status", d.Move.Status, "err", err)
			s.moveReason(d, firstLine(err.Error()))
		}
	}
}

// moveSet changes the move's record, unless it is another move by now.
func (s *Server) moveSet(d *app.Database, fn func(cur *app.Database, mv *app.DBMove)) (*app.Database, error) {
	return s.store.UpdateDB(d.ID, func(cur *app.Database) error {
		if cur.Move == nil || cur.Move.ID != d.Move.ID {
			return errors.New("the move is not there any more")
		}
		fn(cur, cur.Move)
		return nil
	})
}

func (s *Server) moveReason(d *app.Database, why string) {
	if d.Move.Reason == why {
		return
	}
	if _, err := s.moveSet(d, func(_ *app.Database, mv *app.DBMove) { mv.Reason = why }); err != nil {
		slog.Warn("db move: state not written", "db", d.ID, "err", err)
	}
}

// moveFail ends the move: undone while the servers are where they were,
// else it stops and can be continued.
func (s *Server) moveFail(d *app.Database, why string, now time.Time) error {
	slog.Warn("db move failed", "db", d.ID, "to", d.Move.To.String(), "reason", why)
	_, err := s.moveSet(d, func(cur *app.Database, mv *app.DBMove) {
		switch {
		case mv.Status == app.MoveWaiting || mv.Status == app.MoveBackingUp:
			cur.RecordMove("failed", why, now)
			cur.Move = nil
		case !mv.Moved && (mv.Temp == 0 || cur.Primary == 0):
			mv.Status, mv.Failed, mv.Reason, mv.Held, mv.JobVersion, mv.StepStarted = app.MoveFinishing, why, "undoing the move", nil, 0, now
			cur.Replicas -= mv.Temp
		default:
			mv.Status, mv.Reason = app.MoveStopped, why
			cur.RecordMove("stopped", why, now)
		}
	})
	return err
}

// moveAdvance takes the move's next step; an error is tried again.
func (s *Server) moveAdvance(ctx context.Context, d *app.Database, now time.Time) error {
	mv := d.Move
	switch mv.Status {
	case app.MoveWaiting:
		if why := s.moveNotReady(ctx, d); why != "" {
			if now.After(mv.StepStarted.Add(moveWait)) {
				return s.moveFail(d, why+"; nothing was changed", now)
			}
			s.moveReason(d, why)
			return nil
		}
		if d.Backup == nil {
			return s.moveStart(d, now)
		}
		id := render.BackupJobID(d.ID)
		if _, _, err := s.nomad.Jobs().PeriodicForce(id, sysW); err != nil {
			if now.After(mv.StepStarted.Add(moveWait)) {
				return s.moveFail(d, "starting the backup before the move: "+firstLine(err.Error())+"; nothing was changed", now)
			}
			return fmt.Errorf("starting the backup before the move: %w", err)
		}
		_, err := s.moveSet(d, func(_ *app.Database, mv *app.DBMove) {
			mv.Status, mv.Backup, mv.StepStarted, mv.Reason = app.MoveBackingUp, id, now, "backup before the move"
		})
		return err
	case app.MoveBackingUp:
		done, err := s.forcedDone([]string{mv.Backup}, mv.StepStarted)
		switch {
		case err != nil:
			return s.moveFail(d, "backup before the move: "+err.Error(), now)
		case done:
			return s.moveStart(d, now)
		case now.After(mv.StepStarted.Add(updateBackupWait)):
			return s.moveFail(d, "the backup before the move did not finish within "+updateBackupWait.String()+"; nothing was changed", now)
		}
		return nil
	}

	if mv.JobVersion == 0 {
		err := s.moveRegister(d, now)
		if err != nil && mv.Status == app.MoveMoving && now.After(mv.StepStarted.Add(moveWait)) {
			return s.moveFail(d, firstLine(err.Error()), now)
		}
		return err
	}
	state := s.deployState(d.ID, mv.JobVersion)
	if mv.Status == app.MoveFinishing {
		return s.moveFinish(ctx, d, state, now)
	}
	if state == "failed" {
		return s.moveFail(d, "a server did not come up healthy (see its logs)", now)
	}
	vols, err := s.memberVolumes(d)
	if err != nil {
		return err
	}
	st := planMove(d, vols, s.dbMembers(ctx, d))
	if st.do == "wait" {
		// A server nothing can run (its new node went down): the move does
		// not wait hours for it.
		why := s.moveUnplaced(d.ID)
		if (why == "") != mv.Blocked.IsZero() {
			if d, err = s.moveSet(d, func(_ *app.Database, mv *app.DBMove) {
				if mv.Blocked = now; why == "" {
					mv.Blocked = time.Time{}
				}
			}); err != nil {
				return err
			}
			mv = d.Move
		}
		if why != "" {
			if st.why = why; now.After(mv.Blocked.Add(moveWait)) {
				return s.moveFail(d, why, now)
			}
		}
	}
	switch {
	case st.do == "wait" && now.After(mv.StepStarted.Add(moveLimit)):
		return s.moveFail(d, "not done within "+moveLimit.String()+": "+st.why, now)
	case st.do == "replace" && now.After(mv.StepStarted.Add(moveWait)):
		return s.moveFail(d, "the volume of "+app.MemberGroup(st.member)+" could not be made anew within "+moveWait.String()+": "+mv.Reason+" (a node that is gone for good: remove it on the Cluster page first)", now)
	}
	if st.do != "wait" && st.do != "replace" {
		slog.Info("db move: "+st.do, "db", d.ID, "member", st.member)
	}
	switch st.do {
	case "wait":
		s.moveReason(d, st.why)
		return nil
	case "hold", "release":
		_, err := s.moveSet(d, func(cur *app.Database, mv *app.DBMove) {
			if cur.Primary == st.member && st.do == "hold" {
				return // a failover meanwhile: look again
			}
			mv.JobVersion, mv.StepStarted = 0, now
			if mv.Held = nil; st.do == "hold" {
				mv.Held = &st.member
				mv.Reason = app.MemberGroup(st.member) + " stops, to be made anew on the other node"
			}
		})
		if err != nil {
			return err
		}
		if d, err = s.store.GetDBFresh(d.ID); err != nil || !d.Move.Running() || d.Move.JobVersion != 0 {
			return err
		}
		return s.moveRegister(d, now)
	case "replace":
		return s.moveReplace(d, st.member, vols[st.member], now)
	case "promote":
		if d.Kind == "mongodb" {
			err = s.promoteMongo(ctx, d, st.member)
		} else {
			err = s.setPrimary(d, st.member)
		}
		if err != nil {
			return err
		}
		_, err = s.moveSet(d, func(_ *app.Database, mv *app.DBMove) {
			mv.StepStarted, mv.Reason = now, app.MemberGroup(st.member)+" takes over as the primary"
		})
		return err
	}
	_, err = s.moveSet(d, func(cur *app.Database, mv *app.DBMove) {
		mv.Status, mv.JobVersion, mv.StepStarted, mv.Reason = app.MoveFinishing, 0, now, "last checks"
		cur.Replicas -= mv.Temp
		if mv.Temp > 0 {
			mv.Reason = "removing the temporary replica"
			cur.JobPools = nil // the server restarts anyway
		} else if cur.JobPools == nil {
			pools := ""
			if cur.Placement != nil {
				pools = cur.Placement.Pool
			}
			cur.JobPools = &pools
		}
		if mv.Placement != nil {
			cur.Placement = mv.Placement
		}
	})
	return err
}

// moveUnplaced: why Nomad cannot start one of the servers ("": it can).
func (s *Server) moveUnplaced(id string) string {
	job, _, err := s.nomad.Jobs().Info(id, nil)
	if err != nil {
		return ""
	}
	evals, _, err := s.nomad.Jobs().Evaluations(id, nil)
	if err != nil {
		return ""
	}
	return unplaced(job, evals)
}

func unplaced(job *api.Job, evals []*api.Evaluation) string {
	e := &explanation{}
	if !blockedPlacement(e, job, evals) {
		return ""
	}
	_, why, _ := strings.Cut(e.Reason, ": ")
	return e.Service + " cannot start on its node: " + why + "; check that the node is up, eligible and has room"
}

// moveNotReady: why the move cannot begin yet.
func (s *Server) moveNotReady(ctx context.Context, d *app.Database) string {
	if !s.dbHealthy(d.ID) {
		return "waiting for the database to be healthy"
	}
	if !d.HA() {
		return ""
	}
	for _, m := range s.dbMembers(ctx, d) {
		if !memberReady(d.Kind, m) {
			return "waiting for " + m.Group + " to be up to date"
		}
	}
	return ""
}

// moveStart lets the servers move: a database with one gets its temporary
// replicas.
func (s *Server) moveStart(d *app.Database, now time.Time) error {
	temps := 0
	if !d.HA() {
		temps = moveTemps(d.Kind)
		// A volume left by a replica removed long ago holds old data.
		for i := 1; i <= temps; i++ {
			if err := s.dropVolume(d.MemberVolume(i)); err != nil {
				return fmt.Errorf("volume %s of a former replica: %w", d.MemberVolume(i), err)
			}
		}
	}
	port := *d
	port.Replicas += temps
	if err := s.assignMemberPort(&port); err != nil {
		return err
	}
	d, err := s.moveSet(d, func(cur *app.Database, mv *app.DBMove) {
		mv.Status, mv.Temp, mv.JobVersion, mv.StepStarted, mv.Reason = app.MoveMoving, temps, 0, now, "starting"
		cur.Replicas += temps
		cur.MemberPort = port.MemberPort
		if temps > 0 {
			mv.Reason = "a temporary replica starts and copies the data"
		}
	})
	if err != nil {
		return err
	}
	return s.moveRegister(d, now)
}

// moveRegister makes the volumes of servers that have none and registers
// the job as the record says.
func (s *Server) moveRegister(d *app.Database, now time.Time) error {
	if d.Move.Status == app.MoveMoving {
		for i := range d.Members() {
			if d.Move.Holds(i) {
				continue
			}
			if _, err := s.ensureVol(d.MemberVolume(i), d.Move.Nodes[i], app.VolumeUID(d.Kind)); err != nil {
				return fmt.Errorf("volume %s: %w", d.MemberVolume(i), err)
			}
		}
	}
	if err := s.syncDBRole(d); err != nil {
		return err
	}
	v, err := s.registerJobOf(d)
	if err != nil {
		return fmt.Errorf("registering the job: %w", err)
	}
	_, err = s.moveSet(d, func(_ *app.Database, mv *app.DBMove) { mv.JobVersion, mv.StepStarted = v, now })
	return err
}

// moveReplace makes the stopped member's volume anew on its new node.
func (s *Server) moveReplace(d *app.Database, m int, from string, now time.Time) error {
	allocs, _, err := s.nomad.Jobs().Allocations(d.ID, false, nil)
	if err != nil {
		return err
	}
	for _, a := range allocs {
		if a.TaskGroup != app.MemberGroup(m) || slices.Contains([]string{"complete", "failed", "lost"}, a.ClientStatus) {
			continue
		}
		if a.DesiredStatus == api.AllocDesiredStatusRun && now.After(d.Move.StepStarted.Add(moveRegisterAgain)) {
			return s.moveRegister(d, now)
		}
		return nil // still stopping
	}
	if from != "" {
		// The others have the data: this copy goes.
		if !d.Move.Moved {
			if d, err = s.moveSet(d, func(_ *app.Database, mv *app.DBMove) { mv.Moved = true }); err != nil {
				return err
			}
		}
		if err := s.dropVolume(d.MemberVolume(m)); err != nil {
			return fmt.Errorf("removing the volume of %s from its old node: %w", app.MemberGroup(m), err)
		}
	}
	if _, err := s.ensureVol(d.MemberVolume(m), d.Move.Nodes[m], app.VolumeUID(d.Kind)); err != nil {
		return fmt.Errorf("the volume of %s on its new node: %w", app.MemberGroup(m), err)
	}
	return nil // the next look releases it
}

// dropVolume deletes a volume once (none: fine); deleteVolume waits.
func (s *Server) dropVolume(name string) error {
	v, err := s.findVolume(name)
	if err != nil || v == nil {
		return err
	}
	if _, _, err = s.nomad.HostVolumes().Delete(&api.HostVolumeDeleteRequest{ID: v.ID}, nil); err != nil {
		// Force only helps with a node that was removed from the cluster.
		if _, _, ferr := s.nomad.HostVolumes().Delete(&api.HostVolumeDeleteRequest{ID: v.ID, Force: true}, nil); ferr == nil {
			return nil
		}
	}
	return err
}

// moveFinish waits for the job's last version and removes what the
// temporary replicas leave.
func (s *Server) moveFinish(ctx context.Context, d *app.Database, state string, now time.Time) error {
	mv := d.Move
	ready := state == "successful"
	if d.Kind == "mongodb" || d.HA() {
		for _, m := range s.dbMembers(ctx, d) {
			ready = ready && memberReady(d.Kind, m)
		}
	}
	if !ready && !now.After(mv.StepStarted.Add(updateStepLimit)) {
		return nil
	}
	for i := range mv.Temp {
		if err := s.dropVolume(d.MemberVolume(d.Members() + i)); err != nil && !now.After(mv.StepStarted.Add(updateStepLimit)) {
			return fmt.Errorf("the temporary replica's volume: %w", err)
		}
	}
	status, reason := "succeeded", ""
	switch {
	case mv.Failed != "":
		status, reason = "failed", mv.Failed+"; the database stays where it was"
	case !ready:
		reason = "the database moved, but it was not healthy at the end: check it"
	}
	_, err := s.moveSet(d, func(cur *app.Database, _ *app.DBMove) {
		cur.RecordMove(status, reason, now)
		cur.Move = nil
	})
	if err == nil {
		slog.Info("db move: "+status, "db", d.ID, "to", mv.To.String(), "reason", reason)
	}
	return err
}

// moveEvents are the moves that ended since from (db_moved,
// db_move_failed).
func (s *Server) moveEvents(from time.Time) []event {
	names, err := s.store.ListDBs()
	if err != nil {
		return nil
	}
	var out []event
	for _, d := range s.store.GetDBs(names) {
		if d == nil {
			continue
		}
		for _, m := range d.Moves {
			if m.Finished.Before(from) {
				continue
			}
			e := event{Key: "dbmove/" + d.ID + "/" + m.ID, Event: "db_moved", Name: d.ID, Project: d.Project, Time: m.Finished,
				Detail: "moved to " + m.To.String() + " (started by " + m.By + ")"}
			if m.Status != "succeeded" {
				e.Event, e.Detail = "db_move_failed", "the move to "+m.To.String()+" (started by "+m.By+") "+map[string]string{"failed": "failed", "stopped": "stopped halfway"}[m.Status]+": "+m.Reason
			} else if m.Reason != "" {
				e.Detail += "; " + m.Reason
			}
			out = append(out, e)
		}
	}
	return out
}
