package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Canary and blue-green deploys (app.DeployStrategy). A staged service's
// job update holds its new instances as Nomad canaries (no auto promote);
// they register with the tag flotila.canary, and the edge sends them the
// service's weight of the traffic (meta flotila_weight from the spec, or a
// live override in the edge variable's CANARY_WEIGHTS, which a change of
// weight writes so it does not need a new job version), plus every request
// with the header X-Flotila-Canary: 1 or the cookie flotila_canary=1.
//
// Promote is Nomad's promote: the canaries become the version and the old
// instances go. Abort fails the deployment: Nomad's auto-revert puts the
// previous job version back, and the app's record gets its previous spec
// (store.PreviousSpec; the env stays as it is now). The Canary loop
// promotes services with auto_promote_seconds once their new instances
// have been healthy that long, and aborts when an alert of the app fires
// meanwhile.

const canaryWeightsItem = "CANARY_WEIGHTS"

type canaryService struct {
	Service      string `json:"service"`
	Strategy     string `json:"strategy"`
	Weight       int    `json:"weight"`
	Desired      int    `json:"desired"` // new instances wanted
	Placed       int    `json:"placed"`
	Healthy      int    `json:"healthy"`
	Unhealthy    int    `json:"unhealthy"`
	Promoted     bool   `json:"promoted"`
	HealthySince string `json:"healthy_since,omitempty"` // all of them
	AutoPromote  int    `json:"auto_promote_seconds,omitempty"`
	PromoteAt    string `json:"auto_promote_at,omitempty"`
}

type canaryView struct {
	// Active: a deployment holds new instances for promotion.
	Active     bool            `json:"active"`
	Deployment string          `json:"deployment,omitempty"`
	Version    uint64          `json:"version,omitempty"`
	Status     string          `json:"status,omitempty"`
	Started    string          `json:"started,omitempty"`
	Ready      bool            `json:"ready"` // every new instance is healthy
	Services   []canaryService `json:"services"`
	Header     string          `json:"header"`
	Cookie     string          `json:"cookie"`
}

// stagedDeployment: the job's running deployment that waits for promotion
// of some task group (nil if none). One that goes back to a stable version
// after an abort is not a new version to decide on (goesBack).
func (s *Server) stagedDeployment(id string) (*api.Deployment, error) {
	dep, _, err := s.nomad.Jobs().LatestDeployment(id, nil)
	if err != nil || dep == nil || dep.Status != "running" {
		return nil, err
	}
	for _, g := range dep.TaskGroups {
		if g.DesiredCanaries > 0 && !g.Promoted {
			if back, err := s.goesBack(dep); err != nil || back {
				return nil, err
			}
			return dep, nil
		}
	}
	return nil, nil
}

// goesBack: the deployment is Nomad's own return to the last stable
// version (auto_revert). It copies that version with its stable mark; a
// version flotila registers gets the mark only when its deployment
// succeeded.
func (s *Server) goesBack(dep *api.Deployment) (bool, error) {
	job, _, err := s.nomad.Jobs().Info(dep.JobID, nil)
	if err != nil {
		return false, err
	}
	return job.Version != nil && *job.Version == dep.JobVersion && job.Stable != nil && *job.Stable, nil
}

// canaryWeights reads CANARY_WEIGHTS: consul service name → weight.
func (s *Server) canaryWeights() (map[string]int, error) {
	v, err := s.store.EdgeVarItem(canaryWeightsItem)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, f := range strings.Fields(v) {
		name, w, ok := strings.Cut(f, "=")
		if n, err := strconv.Atoi(w); ok && err == nil {
			out[name] = n
		}
	}
	return out, nil
}

// setCanaryWeights changes CANARY_WEIGHTS (weight < 0 removes a service),
// retrying when another writer got there first.
func (s *Server) setCanaryWeights(change map[string]int) error {
	var err error
	for range 5 {
		var cur map[string]int
		if cur, err = s.canaryWeights(); err != nil {
			return err
		}
		for k, w := range change {
			if w < 0 {
				delete(cur, k)
			} else {
				cur[k] = w
			}
		}
		var fs []string
		for _, k := range slices.Sorted(maps.Keys(cur)) {
			fs = append(fs, k+"="+strconv.Itoa(cur[k]))
		}
		if err = s.store.SetEdgeVar(canaryWeightsItem, strings.Join(fs, " ")); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

// canaryState builds the view of an app's staged deployment.
func (s *Server) canaryState(a *app.App) (canaryView, *api.Deployment, error) {
	v := canaryView{Services: []canaryService{}, Header: "X-Flotila-Canary: 1", Cookie: "flotila_canary=1"}
	dep, err := s.stagedDeployment(a.ID)
	if err != nil || dep == nil {
		return v, nil, err
	}
	weights, _ := s.canaryWeights()
	v.Active, v.Deployment, v.Version, v.Status = true, dep.ID, dep.JobVersion, dep.StatusDescription
	if dep.CreateTime > 0 {
		v.Started = time.Unix(0, dep.CreateTime).UTC().Format(time.RFC3339)
	}
	v.Ready = true
	for _, name := range slices.Sorted(maps.Keys(dep.TaskGroups)) {
		g := dep.TaskGroups[name]
		if g.DesiredCanaries == 0 {
			continue
		}
		cs := canaryService{Service: name, Desired: g.DesiredCanaries, Placed: len(g.PlacedCanaries), Healthy: g.HealthyAllocs,
			Unhealthy: g.UnhealthyAllocs, Promoted: g.Promoted, Strategy: app.StrategyRolling}
		if sv := a.Service(name); sv != nil {
			cs.Weight = sv.CanaryWeight()
			if sv.Deploy != nil {
				cs.Strategy, cs.AutoPromote = sv.Deploy.Strategy, sv.Deploy.AutoPromote
			}
			if w, ok := weights[a.ConsulName(name)]; ok {
				cs.Weight = w
			}
		}
		// Healthy since: the latest of the canaries' health times.
		if cs.Healthy >= cs.Desired {
			var last time.Time
			for _, id := range g.PlacedCanaries {
				al, _, err := s.nomad.Allocations().Info(id, nil)
				if err != nil || al.DeploymentStatus == nil || al.DeploymentStatus.Healthy == nil || !*al.DeploymentStatus.Healthy {
					continue
				}
				last = later(last, al.DeploymentStatus.Timestamp)
			}
			if !last.IsZero() {
				cs.HealthySince = last.UTC().Format(time.RFC3339)
				if cs.AutoPromote > 0 {
					cs.PromoteAt = last.Add(time.Duration(cs.AutoPromote) * time.Second).UTC().Format(time.RFC3339)
				}
			}
		} else {
			v.Ready = false
		}
		v.Services = append(v.Services, cs)
	}
	return v, dep, nil
}

// getCanary: GET /api/apps/{name}/canary.
func (s *Server) getCanary(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	v, _, err := s.canaryState(a)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

// promoteCanary: POST /api/apps/{name}/canary/promote, every service's
// new instances become the version (they must all be healthy).
func (s *Server) promoteCanary(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	if err := s.promote(a); err != nil {
		httpErr(w, canaryCode(err), err)
		return
	}
	v, _, _ := s.canaryState(a)
	writeJSON(w, v)
}

// abortCanary: POST /api/apps/{name}/canary/abort, the new instances go
// and the previous version stays.
func (s *Server) abortCanary(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	if err := s.abort(a, "aborted by "+who(r).Name); err != nil {
		httpErr(w, canaryCode(err), err)
		return
	}
	v, _, _ := s.canaryState(a)
	writeJSON(w, v)
}

var errNoCanary = errors.New("no deployment waits for promotion")

type conflictErr struct{ error }

func canaryCode(err error) int {
	var c conflictErr
	switch {
	case errors.Is(err, errNoCanary), errors.As(err, &c):
		return 409
	}
	return 502
}

func (s *Server) promote(a *app.App) error {
	v, dep, err := s.canaryState(a)
	if err != nil {
		return err
	}
	if dep == nil {
		return errNoCanary
	}
	if !v.Ready {
		return conflictErr{errors.New("the new instances are not all healthy yet: wait, or abort")}
	}
	if _, _, err := s.nomad.Deployments().PromoteAll(dep.ID, nil); err != nil {
		return err
	}
	s.clearWeights(a)
	return nil
}

func (s *Server) abort(a *app.App, why string) error {
	dep, err := s.stagedDeployment(a.ID)
	if err != nil {
		return err
	}
	if dep == nil {
		return errNoCanary
	}
	// Nomad reverts the job to its last stable version (auto_revert).
	if _, _, err := s.nomad.Deployments().Fail(dep.ID, nil); err != nil {
		return err
	}
	s.clearWeights(a)
	// The record follows: its spec before the change (the env stays).
	prev, err := s.store.PreviousSpec(a.ID)
	if err != nil || prev == nil {
		slog.Warn("canary abort: no previous spec", "app", a.ID, "err", err)
		return nil
	}
	cur, err := s.store.Get(a.ID)
	if err != nil {
		return err
	}
	keepState(prev, cur)
	prev.Env, prev.EnvVersion = cur.Env, cur.EnvVersion
	for i := range prev.Services { // the services' env stays too
		if sv := cur.Service(prev.Services[i].Name); sv != nil {
			prev.Services[i].Env = sv.Env
		}
	}
	if err := s.store.Put(prev); err != nil {
		return fmt.Errorf("deployment aborted, but the previous settings were not put back: %w", err)
	}
	slog.Info("canary aborted", "app", a.ID, "version", dep.JobVersion, "why", why)
	return nil
}

func (s *Server) clearWeights(a *app.App) {
	cur, err := s.canaryWeights()
	if err != nil {
		slog.Warn("canary weights", "app", a.ID, "err", err)
		return
	}
	ch := map[string]int{}
	for _, sv := range a.Services {
		if _, ok := cur[a.ConsulName(sv.Name)]; ok {
			ch[a.ConsulName(sv.Name)] = -1
		}
	}
	if len(ch) == 0 {
		return
	}
	if err := s.setCanaryWeights(ch); err != nil {
		slog.Warn("canary weights", "app", a.ID, "err", err)
	}
}

// putCanaryWeight: PUT /api/apps/{name}/canary/weight {"service","weight"},
// the share of traffic the new instances get until promote or abort (no
// new job version; gone with the deployment).
func (s *Server) putCanaryWeight(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	var body struct {
		Service string `json:"service"`
		Weight  *int   `json:"weight"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.Service == "" {
		body.Service = "web"
	}
	sv := a.Service(body.Service)
	switch {
	case sv == nil:
		httpErr(w, 404, fmt.Errorf("no service %q", body.Service))
		return
	case sv.Port == 0:
		httpErr(w, 422, errors.New("a worker gets no traffic: weight is for services with a port"))
		return
	case body.Weight == nil || *body.Weight < 0 || *body.Weight > 100:
		httpErr(w, 422, errors.New("weight: a percentage, 0-100"))
		return
	}
	v, dep, err := s.canaryState(a)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if dep == nil || !slices.ContainsFunc(v.Services, func(c canaryService) bool { return c.Service == sv.Name }) {
		httpErr(w, 409, fmt.Errorf("service %s: %w", sv.Name, errNoCanary))
		return
	}
	if err := s.setCanaryWeights(map[string]int{a.ConsulName(sv.Name): *body.Weight}); err != nil {
		httpErr(w, 502, err)
		return
	}
	v, _, _ = s.canaryState(a)
	writeJSON(w, v)
}

// Canary runs on every replica; the one holding the lease auto-promotes
// and auto-aborts, and drops weights of deployments that are over.
func (s *Server) Canary(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("canary", func() { s.canaryOnce(time.Now().UTC()) })
		}
	}
}

type canaryLoopState struct{ canaryMu sync.Mutex }

func (s *Server) canaryOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	s.canaryMu.Lock()
	defer s.canaryMu.Unlock()
	if held, err := s.store.TakeCanaryLease(replicaID, now, now.Add(time.Minute)); err != nil || !held {
		return
	}
	deps, _, err := s.nomad.Deployments().List(nil)
	if err != nil {
		slog.Warn("canary: deployments", "err", err)
		return
	}
	staged := map[string]bool{} // consul service names with a staged deployment
	for _, d := range deps {
		if d.Status != "running" || d.Namespace != "default" {
			continue
		}
		waiting := false
		for _, g := range d.TaskGroups {
			waiting = waiting || (g.DesiredCanaries > 0 && !g.Promoted)
		}
		if !waiting {
			continue
		}
		if back, err := s.goesBack(d); err != nil {
			slog.Warn("canary: job", "app", d.JobID, "err", err)
		} else if back {
			// An instance of the aborted version is replaced (one that had
			// moved from a lost node): nothing to decide. Nomad refuses
			// until the replacement is healthy.
			if _, _, err := s.nomad.Deployments().PromoteAll(d.ID, nil); err != nil {
				slog.Debug("canary: promote the stable version", "app", d.JobID, "err", err)
			}
			continue
		}
		a, err := s.store.Get(d.JobID)
		if err != nil {
			continue
		}
		for _, sv := range a.Services {
			staged[a.ConsulName(sv.Name)] = true
		}
		s.autoCanary(a, now)
	}
	// Weights of deployments that are over (promoted or failed elsewhere).
	weights, err := s.canaryWeights()
	if err != nil {
		return
	}
	drop := map[string]int{}
	for k := range weights {
		if !staged[k] {
			drop[k] = -1
		}
	}
	if len(drop) > 0 {
		if err := s.setCanaryWeights(drop); err != nil {
			slog.Warn("canary weights", "err", err)
		}
	}
}

// promoteDue: whether the staged services promote by themselves (auto),
// and each has waited its time (due). One by hand holds all of them.
func promoteDue(a *app.App, services []canaryService, now time.Time) (auto, due bool) {
	due = true
	for _, c := range services {
		if sv := a.Service(c.Service); sv != nil && !sv.Staged() {
			continue // rolling: it goes along with the staged ones
		}
		if c.AutoPromote == 0 {
			due = false // one by hand: the whole deployment waits
			continue
		}
		auto = true
		at, err := time.Parse(time.RFC3339, c.PromoteAt)
		if err != nil || now.Before(at) {
			due = false
		}
	}
	return auto, due
}

// autoCanary: services with auto_promote_seconds whose new instances are
// all healthy. An alert of the app that started firing with the
// deployment aborts it; otherwise, once every such service has waited its
// time, the deployment is promoted.
func (s *Server) autoCanary(a *app.App, now time.Time) {
	v, dep, err := s.canaryState(a)
	if err != nil || dep == nil {
		return
	}
	auto, due := promoteDue(a, v.Services, now)
	if !auto {
		return
	}
	if alert := s.appAlert(a, time.Unix(0, dep.CreateTime), canaryAlerts); alert != "" {
		if err := s.abort(a, "alert: "+alert); err != nil {
			slog.Warn("canary auto abort", "app", a.ID, "err", err)
			return
		}
		s.emit(store.Event{Time: now, Type: "audit", Project: a.Project, Name: a.ID, User: "auto-promote", Method: "POST",
			Path: "/api/apps/" + a.ID + "/canary/abort", Status: 200, Detail: fmt.Sprintf("version %d aborted: %s", dep.JobVersion, alert)})
		return
	}
	if !due || !v.Ready {
		return
	}
	if err := s.promote(a); err != nil {
		slog.Warn("canary auto promote", "app", a.ID, "err", err)
		return
	}
	s.emit(store.Event{Time: now, Type: "audit", Project: a.Project, Name: a.ID, User: "auto-promote", Method: "POST",
		Path: "/api/apps/" + a.ID + "/canary/promote", Status: 200, Detail: fmt.Sprintf("version %d promoted", dep.JobVersion)})
}

// canaryAlerts are the alerts that say something about how a new version
// runs (not a certificate, a budget or a job changed by hand).
var canaryAlerts = append([]string{"check_down", "slo_fast_burn", "slo_slow_burn", "memory_high", "log_match", "error_new", "metric"}, app.VerifyAlertKinds...)

// appAlert: a firing (not silenced) alert of the app of these kinds (nil:
// any) whose condition began
// after since, "" if none. One from before is not the new version's doing
// (it may well be the fix).
func (s *Server) appAlert(a *app.App, since time.Time, kinds []string) string {
	st, _, err := s.store.NotifyState()
	if err != nil || st == nil {
		return ""
	}
	for _, k := range slices.Sorted(maps.Keys(st.Firing)) {
		al := st.Firing[k]
		if al.Silenced || al.Name != a.ID || !al.Since.After(since) || (kinds != nil && !slices.Contains(kinds, al.Event)) {
			continue
		}
		return al.Event + ": " + al.Detail
	}
	return ""
}

// stagedCount: how many instances of a group should run now. While its new
// version waits for a promotion only the canaries run beside the stable
// version's instances, so a count that goes up is not reached yet.
func (s *Server) stagedCount(id, group string, want int) int {
	dep, err := s.stagedDeployment(id)
	if err != nil || dep == nil {
		return want
	}
	if g := dep.TaskGroups[group]; g == nil || g.DesiredCanaries == 0 || g.Promoted {
		return want
	}
	versions, _, _, err := s.nomad.Jobs().Versions(id, false, nil)
	if err != nil {
		return want
	}
	return min(want, stableCount(versions, dep.JobVersion, group, want))
}

// stableCount: the group's count in the newest stable version before
// version (def without one).
func stableCount(versions []*api.Job, version uint64, group string, def int) int {
	count, newest, found := def, uint64(0), false
	for _, j := range versions {
		if j.Version == nil || j.Stable == nil || !*j.Stable || *j.Version >= version || (found && *j.Version < newest) {
			continue
		}
		newest, found, count = *j.Version, true, 0
		for _, tg := range j.TaskGroups {
			if ptrStr(tg.Name) == group {
				count = ptrInt(tg.Count)
			}
		}
	}
	return count
}
