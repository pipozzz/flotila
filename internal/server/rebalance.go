package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Rebalance: Nomad never moves an instance that runs, so a node that
// filled up while it was alone stays full when others join. An admin looks
// at the moves flotila proposes (rebalancePlan) and starts them; a loop
// under a lease carries them out one after the other and stops at the
// first failure.
//
// While an instance moves, its node takes no new instances (for the few
// seconds until Nomad has placed the new one): Nomad would otherwise put
// it back, always so with a sticky disk. Nomad then picks the node, which
// is why the target in the plan is only likely. A service with one
// instance is redeployed, so the new one runs before the old one stops;
// with more, one is stopped while the others serve. flotila's own services
// with a local disk (logs, metrics, ...) stop, and Nomad copies the disk.
// Anything with a volume stays with its data.

const (
	rebalanceMoves   = 10   // in one run
	rebalanceGain    = 0.05 // a move has to lower the fuller node of the two by this much
	rebalanceSettled = 15 * time.Second
	rebalancePlaced  = time.Minute // the node takes instances again after this at the latest
	rebalanceTimeout = 20 * time.Minute
)

// rebalanceData are flotila's own services that move with their disk. The
// build registry is not one: its address is its node's.
var rebalanceData = map[string]string{
	"flotila-logs":         "Central logs",
	"flotila-autoscaler":   "Metrics and app autoscaling",
	"flotila-traces":       "Tracing",
	ProfilesJob:            "Profiling",
	render.CrowdSecLAPIJob: "CrowdSec",
}

type rebalanceNode struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Pool  string  `json:"pool"`
	Now   float64 `json:"now"`   // % reserved of CPU or memory, the higher one
	After float64 `json:"after"` // with the moves done

	cpu, mem, disk                float64 // reserved
	totalCPU, totalMem, totalDisk float64
}

func (n *rebalanceNode) load(cpu, mem int64) float64 {
	return max((n.cpu+float64(cpu))/max(1, n.totalCPU), (n.mem+float64(mem))/max(1, n.totalMem))
}

func (n *rebalanceNode) add(m *capAlloc, sign float64) {
	n.cpu += sign * float64(m.CPU)
	n.mem += sign * float64(m.MemoryMB)
	n.disk += sign * float64(m.DiskMB)
}

// rebalanceable is an instance that may move.
type rebalanceable struct {
	capAlloc
	app, label, how string
}

// rebalancePlan proposes moves that even out each pool: again and again the
// one that relieves the fullest node most, until none helps enough. Each
// app or service moves once.
func rebalancePlan(nodes []*rebalanceNode, can []rebalanceable) []store.RebalanceStep {
	for _, n := range nodes {
		n.Now = pctOf(n.load(0, 0))
	}
	steps := []store.RebalanceStep{}
	moved := map[string]bool{}
	for len(steps) < rebalanceMoves {
		full := slices.Clone(nodes)
		slices.SortStableFunc(full, func(a, b *rebalanceNode) int { return cmp.Compare(b.load(0, 0), a.load(0, 0)) })
		var best *rebalanceable
		var from, to *rebalanceNode
		for _, src := range full {
			gain, onto := rebalanceGain, 0.0
			for i := range can {
				c := &can[i]
				if c.Node != src.ID || moved[c.JobID] {
					continue
				}
				for _, dst := range nodes {
					if dst == src || dst.Pool != src.Pool || dst.disk+float64(c.DiskMB) > dst.totalDisk {
						continue
					}
					then := dst.load(c.CPU, c.MemoryMB)
					g := src.load(0, 0) - max(src.load(-c.CPU, -c.MemoryMB), then)
					// As good for the full node: the emptier one takes it.
					if g > gain || best == c && g == gain && then < onto {
						best, from, to, gain, onto = c, src, dst, g, then
					}
				}
			}
			if best != nil {
				break
			}
		}
		if best == nil {
			break
		}
		from.add(&best.capAlloc, -1)
		to.add(&best.capAlloc, 1)
		moved[best.JobID] = true
		steps = append(steps, store.RebalanceStep{ID: best.ID, Namespace: best.Namespace, Job: best.JobID, Group: best.Group, App: best.app,
			Label: best.label, From: from.ID, FromName: from.Name, To: to.Name, How: best.how, CPU: best.CPU, MemoryMB: best.MemoryMB, Status: "pending"})
	}
	for _, n := range nodes {
		n.After = pctOf(n.load(0, 0))
	}
	return steps
}

func pctOf(f float64) float64 { return float64(int(f*1000+0.5)) / 10 }

// rebalanceView is GET /api/cluster/rebalance.
type rebalanceView struct {
	// Spread: Nomad prefers the emptier nodes; without it, it would fill
	// the fullest one again and nothing can be started.
	Spread bool                  `json:"spread"`
	Nodes  []*rebalanceNode      `json:"nodes"`
	Moves  []store.RebalanceStep `json:"moves"`
	Notes  []string              `json:"notes"`
	Run    *store.Rebalance      `json:"run,omitempty"` // the one under way, or the last
}

// rebalanceNow works out the plan from the cluster as it is.
func (s *Server) rebalanceNow(ctx context.Context) (*rebalanceView, error) {
	snap, err := s.capacitySnapshot(ctx, true)
	if err != nil {
		return nil, err
	}
	cfg, err := s.schedulerConfig(false)
	if err != nil {
		return nil, err
	}
	run, err := s.store.GetRebalance()
	if err != nil {
		return nil, err
	}
	agents, err := s.store.ListAgents()
	if err != nil {
		return nil, err
	}
	v := &rebalanceView{Spread: cfg.SchedulerAlgorithm == api.SchedulerAlgorithmSpread, Nodes: []*rebalanceNode{}, Notes: []string{}, Run: run}
	names := map[string]string{}
	for _, n := range snap.Nodes {
		names[n.ID] = n.Name
		v.Nodes = append(v.Nodes, &rebalanceNode{ID: n.ID, Name: n.Name, Pool: n.Pool,
			cpu: float64(n.TotalCPU - n.CPU), mem: float64(n.TotalMemoryMB - n.MemoryMB), disk: float64(n.TotalDiskMB - n.DiskMB),
			totalCPU: float64(n.TotalCPU), totalMem: float64(n.TotalMemoryMB), totalDisk: float64(n.TotalDiskMB)})
	}
	specs := map[string]*app.App{}
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	for i, a := range s.store.GetSpecs(ids) {
		if a != nil {
			specs[ids[i]] = a
		}
	}
	var can []rebalanceable
	stuck := map[string]bool{}
	for _, al := range snap.Allocs {
		if names[al.Node] == "" || len(al.Devices) > 0 {
			continue
		}
		if title := rebalanceData[al.JobID]; title != "" && al.Namespace == render.SystemNamespace {
			// Without that name in its Nomad's certificate the other node
			// would start with an empty disk.
			if ag := agents[al.Node]; ag == nil || ag.MovesData != "yes" {
				stuck[names[al.Node]] = true
				continue
			}
			can = append(can, rebalanceable{al, "", title, "data"})
			continue
		}
		if a := specs[al.JobID]; a != nil && al.Namespace == "default" {
			if how := rebalanceHow(a, al.Group); how != "" {
				label := a.ID
				if len(a.Services) > 1 {
					label += " " + al.Group
				}
				can = append(can, rebalanceable{al, a.ID, label, how})
			}
		}
	}
	slices.SortFunc(can, func(a, b rebalanceable) int { return cmp.Compare(a.JobID+a.ID, b.JobID+b.ID) })
	v.Moves = rebalancePlan(v.Nodes, can)
	if len(stuck) > 0 {
		on := make([]string, 0, len(stuck))
		for n := range stuck {
			on = append(on, n)
		}
		slices.Sort(on)
		v.Notes = append(v.Notes, fmt.Sprintf("Logs, metrics and the like stay on %s: Nomad there cannot hand their disk to another node yet. Upgrade flotila on every node (Upgrades), then look again.", strings.Join(on, ", ")))
	}
	return v, nil
}

// rebalanceHow: how an instance of the service moves, "" when it stays:
// its data is on the node, it does not run on its own terms (paused, being
// restored, one per node), or a new version of it waits for promotion.
func rebalanceHow(a *app.App, group string) string {
	if a.Global() || a.IsPaused() || a.Restoring != nil || len(a.Filling) > 0 || a.VolumeMove.Active() {
		return ""
	}
	how := ""
	for i := range a.Services {
		sv := &a.Services[i]
		if sv.Name == group && len(sv.Volumes) == 0 && !sv.Staged() {
			how = "redeploy"
			if sv.Count > 1 && sv.Autoscale == nil {
				return "stop"
			}
		}
	}
	// A redeploy replaces every service of the app, not just this one.
	if slices.ContainsFunc(a.Services, func(sv app.Service) bool { return len(sv.Volumes) > 0 || sv.Staged() }) {
		return ""
	}
	return how
}

func (s *Server) getRebalance(w http.ResponseWriter, r *http.Request) {
	v, err := s.rebalanceNow(r.Context())
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

// startRebalance: POST /api/cluster/rebalance {"moves": [ids]} starts the
// moves of the plan that were shown → 202 with the run.
func (s *Server) startRebalance(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Moves []string `json:"moves"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	v, err := s.rebalanceNow(r.Context())
	switch {
	case err != nil:
		httpErr(w, 502, err)
		return
	case !v.Spread:
		httpErr(w, 409, errors.New("Nomad fills one node after the other: switch new instances to spread over the nodes first"))
		return
	case v.Run != nil && v.Run.Status == "running":
		httpErr(w, 409, errors.New("a rebalance is running"))
		return
	case !slices.EqualFunc(v.Moves, b.Moves, func(m store.RebalanceStep, id string) bool { return m.ID == id }):
		httpErr(w, 409, errors.New("the cluster changed since the plan was made: look at the new plan"))
		return
	case len(v.Moves) == 0:
		httpErr(w, 422, errors.New("nothing to move: the nodes are as even as their instances allow"))
		return
	}
	if u, err := s.store.GetUpgrade(); err == nil && u.State == "running" {
		httpErr(w, 409, errors.New("a rolling upgrade is running"))
		return
	}
	run := &store.Rebalance{By: who(r).Name, Started: time.Now().UTC(), Status: "running", Steps: v.Moves}
	if v.Run != nil {
		run.Index = v.Run.Index
	}
	if err := s.store.PutRebalance(run); err != nil {
		httpErr(w, 409, fmt.Errorf("another rebalance was started: %w", err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(202)
	json.NewEncoder(w).Encode(run)
}

// stopRebalance: DELETE /api/cluster/rebalance: the move under way ends,
// the rest is cancelled.
func (s *Server) stopRebalance(w http.ResponseWriter, r *http.Request) {
	for range 3 {
		run, err := s.store.GetRebalance()
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		if run == nil || run.Status != "running" {
			httpErr(w, 409, errors.New("no rebalance is running"))
			return
		}
		run.Stopping = true
		if s.store.PutRebalance(run) == nil {
			writeJSON(w, run)
			return
		}
	}
	httpErr(w, 409, errors.New("try again"))
}

// Rebalancing carries out a rebalance every interval until ctx ends.
func (s *Server) Rebalancing(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("rebalance", func() { s.rebalanceOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) rebalanceOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	run, err := s.store.GetRebalance()
	if err != nil || run == nil || run.Status != "running" && run.Cordoned == "" {
		return
	}
	if held, err := s.store.TakeRebalanceLease(replicaID, now, now.Add(time.Minute)); err != nil || !held {
		return
	}
	if run, err = s.store.GetRebalance(); err != nil || run == nil {
		return
	}
	if err := s.stepRebalance(ctx, run, now); err != nil {
		slog.Warn("rebalance", "err", err) // tried again
	}
}

// stepRebalance does the next thing of a run. The record is written before
// a node is closed and after it is open again, so a replica that dies in
// between leaves it to the next one.
func (s *Server) stepRebalance(ctx context.Context, run *store.Rebalance, now time.Time) error {
	i := slices.IndexFunc(run.Steps, func(st store.RebalanceStep) bool { return st.Status == "pending" || st.Status == "moving" })
	if i < 0 || run.Status != "running" || run.Steps[i].Status == "pending" && run.Stopping {
		if err := s.uncordon(run); err != nil {
			return err
		}
		if run.Status == "running" {
			run.Status, run.Ended = "done", now
			if i >= 0 {
				run.Status = "stopped"
			}
		}
		cancelRest(run)
		return s.finishRebalance(run)
	}
	st := &run.Steps[i]
	end := func(status, detail string) error {
		if err := s.uncordon(run); err != nil {
			return err
		}
		st.Status, st.Detail, st.Ended = status, detail, now
		if status == "failed" {
			run.Status, run.Ended = "failed", now
			cancelRest(run)
			return s.finishRebalance(run)
		}
		return s.store.PutRebalance(run)
	}
	if st.Status == "pending" {
		return s.beginMove(ctx, run, st, now, end)
	}

	allocs, _, err := s.nomad.Jobs().Allocations(st.Job, false, &api.QueryOptions{Namespace: st.Namespace})
	if err != nil {
		return err
	}
	placed, running := movedTo(allocs, st)
	if run.Cordoned != "" && (placed != nil || now.Sub(st.Started) > rebalancePlaced) {
		if err := s.uncordon(run); err != nil {
			return err
		}
		if err := s.store.PutRebalance(run); err != nil {
			return err
		}
	}
	done := running != nil && now.Sub(time.Unix(0, running.CreateTime)) > rebalanceSettled
	if st.How == "redeploy" {
		d, _, err := s.nomad.Jobs().LatestDeployment(st.Job, &api.QueryOptions{Namespace: st.Namespace})
		if err != nil {
			return err
		}
		done = done && d != nil && d.JobVersion > st.Version && d.Status == api.DeploymentStatusSuccessful
		if d != nil && d.JobVersion > st.Version && (d.Status == api.DeploymentStatusFailed || d.Status == api.DeploymentStatusCancelled) {
			return end("failed", "the new instance did not become healthy: "+d.StatusDescription)
		}
	}
	switch {
	case done:
		st.To = running.NodeName
		if running.NodeID == st.From {
			return end("skipped", "no other node had room: it is back on "+st.FromName)
		}
		return end("done", "")
	case now.Sub(st.Started) > rebalanceTimeout:
		return end("failed", "no healthy new instance after "+rebalanceTimeout.String())
	}
	return nil
}

// beginMove closes the node for new instances and moves the instance off.
func (s *Server) beginMove(ctx context.Context, run *store.Rebalance, st *store.RebalanceStep, now time.Time, end func(status, detail string) error) error {
	al, _, err := s.nomad.Allocations().Info(st.ID, &api.QueryOptions{Namespace: st.Namespace})
	if err != nil && !isNotFound(err) {
		return err
	}
	if err != nil || al.DesiredStatus != api.AllocDesiredStatusRun || al.ClientStatus != api.AllocClientStatusRunning {
		return end("skipped", "it does not run there any more")
	}
	node, _, err := s.nomad.Nodes().Info(st.From, nil)
	if err != nil {
		return err
	}
	if run.Cordoned == "" && node.SchedulingEligibility == api.NodeSchedulingEligible {
		run.Cordoned = st.From
		if err := s.store.PutRebalance(run); err != nil {
			return err
		}
	}
	if run.Cordoned != "" {
		if _, err := s.nomad.Nodes().ToggleEligibility(st.From, false, nil); err != nil {
			return end("failed", "closing the node for new instances: "+err.Error())
		}
	}
	if st.How == "redeploy" {
		job, _, err := s.nomad.Jobs().Info(st.Job, &api.QueryOptions{Namespace: st.Namespace})
		if err != nil {
			return end("failed", err.Error())
		}
		st.Version = *job.Version
		if status, why := s.redeployAs(ctx, run.By, st.App); status != "" {
			return end(status, why)
		}
	} else if _, err := s.nomad.Allocations().Stop(al, &api.QueryOptions{Namespace: st.Namespace}); err != nil {
		return end("failed", err.Error())
	}
	st.Status, st.Started = "moving", now
	return s.store.PutRebalance(run)
}

// redeployAs is PATCH {"restarted"} by the admin who started it, through
// the usual checks. A freeze or an approval leaves the app where it is.
func (s *Server) redeployAs(ctx context.Context, by, id string) (status, why string) {
	body, _ := json.Marshal(map[string]string{"restarted": time.Now().UTC().Format(time.RFC3339Nano)})
	code, out := s.asHook(ctx, identity{Name: by, Role: auth.Admin, Via: "rebalance", base: auth.Admin, baseAll: true},
		http.MethodPatch, "/api/apps/"+url.PathEscape(id), id, body, s.need(auth.Deployer, s.gate("app.patch", s.patchApp)))
	var v struct {
		Error string `json:"error"`
	}
	json.Unmarshal(out, &v)
	switch {
	case code == http.StatusAccepted:
		return "skipped", "its redeploy waits for an approval"
	case code == http.StatusLocked:
		return "skipped", v.Error
	case code >= 300:
		return "failed", cmp.Or(v.Error, http.StatusText(code))
	}
	return "", ""
}

// uncordon opens the node the run closed; the caller writes the record.
func (s *Server) uncordon(run *store.Rebalance) error {
	if run.Cordoned == "" {
		return nil
	}
	if _, err := s.nomad.Nodes().ToggleEligibility(run.Cordoned, true, nil); err != nil && !isNotFound(err) {
		return fmt.Errorf("opening the node for new instances again: %w", err)
	}
	run.Cordoned = ""
	return nil
}

func cancelRest(run *store.Rebalance) {
	for i := range run.Steps {
		if run.Steps[i].Status == "pending" {
			run.Steps[i].Status = "cancelled"
		}
	}
}

func (s *Server) finishRebalance(run *store.Rebalance) error {
	if err := s.store.PutRebalance(run); err != nil {
		return err
	}
	n := map[string]int{}
	detail := ""
	for _, st := range run.Steps {
		n[st.Status]++
		if st.Status == "failed" {
			detail = "; " + st.Label + ": " + st.Detail
		}
	}
	s.emit(store.Event{Time: run.Ended, Type: "cluster_rebalanced", Name: "cluster", User: run.By,
		Detail: fmt.Sprintf("%s: %d of %d moved%s", run.Status, n["done"], len(run.Steps), detail)})
	return nil
}

// movedTo: the group's instance made for the move, and the same once every
// task of it runs.
func movedTo(allocs []*api.AllocationListStub, st *store.RebalanceStep) (placed, running *api.AllocationListStub) {
	for _, a := range allocs {
		if a.TaskGroup != st.Group || a.ID == st.ID || a.DesiredStatus != api.AllocDesiredStatusRun || time.Unix(0, a.CreateTime).Before(st.Started.Add(-5*time.Second)) {
			continue
		}
		if placed == nil || a.CreateTime > placed.CreateTime {
			placed = a
		}
	}
	if placed != nil && placed.ClientStatus == api.AllocClientStatusRunning {
		return placed, placed
	}
	return placed, nil
}
