package server

// Deploy progress (#710): one read of where an app's latest change is, as
// steps (build, approval, freeze, release, rollout, verification), for the
// app page's progress panel. Everything is derived from what exists (the
// build job, approvals, freezes, the release job, Nomad's deployment, the
// verification record, explain), so a page reload sees the same.

import (
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// progressStep is one step of a deploy. Status: pending (not reached),
// running, waiting (for someone or something: an approval, a freeze, a
// canary's promotion, databases), done, failed or skipped.
type progressStep struct {
	Key      string    `json:"key"` // build | approval | freeze | release | rollout | verify
	Status   string    `json:"status"`
	Detail   string    `json:"detail,omitempty"`
	Started  time.Time `json:"started,omitzero"`
	Finished time.Time `json:"finished,omitzero"`
	// Build: the build's ID and the last lines of its log (logs scope).
	Build string   `json:"build,omitempty"`
	Logs  []string `json:"logs,omitempty"`
	// Approval: the pending approval's ID.
	Approval string `json:"approval,omitempty"`
	// Services: the rollout's new instances per service.
	Services []progressService `json:"services,omitempty"`
}

type progressService struct {
	Name      string `json:"name"`
	Desired   int    `json:"desired"`
	Placed    int    `json:"placed"`
	Healthy   int    `json:"healthy"`
	Unhealthy int    `json:"unhealthy"`
	// Canary: new instances held for promotion, with the edge's weight.
	Canary   bool `json:"canary,omitempty"`
	Weight   int  `json:"weight,omitempty"`
	Promoted bool `json:"promoted,omitempty"`
}

// progressView: Status none (nothing deployed yet), running, waiting,
// succeeded or failed. Key names this deploy (the UI remembers a
// dismissal by it).
type progressView struct {
	Status   string         `json:"status"`
	Active   bool           `json:"active"`
	Key      string         `json:"key,omitempty"`
	Version  uint64         `json:"version,omitempty"`
	Image    string         `json:"image,omitempty"`
	Started  time.Time      `json:"started,omitzero"`
	Finished time.Time      `json:"finished,omitzero"`
	Steps    []progressStep `json:"steps"`
	// Explain: why the rollout failed or is not healthy yet.
	Explain *explanation `json:"explain,omitempty"`
}

// progressIn is what progressFrom reads; the handler fills it.
type progressIn struct {
	app      *app.App
	build    *buildView      // the newest build that ran or waits (not skipped); nil: none
	approval *store.Approval // a pending approval of a change to the app
	freeze   *app.FreezeState
	release  *releaseView // nil: no release command
	dep      *api.Deployment
	verify   store.Verification // of dep's version ("" status: none)
	weights  map[string]int     // CANARY_WEIGHTS
}

// progressFrom puts the steps together. A build newer than the latest
// deployment (or an approval asked for after it) starts a new deploy: its
// later steps are pending. Otherwise the steps describe that deployment.
func progressFrom(in progressIn) progressView {
	a := in.app
	v := progressView{Status: "none", Steps: []progressStep{}, Image: a.Image}
	var depStart, depEnd time.Time
	if in.dep != nil {
		v.Version = in.dep.JobVersion
		depStart = time.Unix(0, in.dep.CreateTime).UTC()
		if terminalDeployment(in.dep.Status) {
			depEnd = time.Unix(0, in.dep.ModifyTime).UTC()
		}
		v.Key = "v" + strconv.FormatUint(in.dep.JobVersion, 10)
	}
	b := in.build
	newBuild := b != nil && !b.Deployed && b.Status != "skipped" && (in.dep == nil || b.Started.After(depStart))
	newApproval := in.approval != nil && (in.dep == nil || in.approval.Requested.After(depStart))
	fresh := newBuild || newApproval // a deploy that has not reached Nomad yet
	add := func(st progressStep) { v.Steps = append(v.Steps, st) }

	// Build (git apps and followers).
	// A deployed build is shown with the deployment it started (not a
	// later redeploy or scaling of the same image).
	ownBuild := b != nil && b.Deployed && in.dep != nil && !b.Finished.IsZero() && b.Finished.After(depStart.Add(-time.Hour))
	if b != nil && (newBuild || ownBuild) {
		st := progressStep{Key: "build", Build: b.ID, Started: b.Started, Finished: b.Finished, Logs: b.logs}
		switch b.Status {
		case "queued":
			st.Status, st.Detail = "running", orDefault(b.Reason, "queued")
		case "running":
			st.Status, st.Detail = "running", "building "+b.Ref
		case "failed":
			st.Status, st.Detail = "failed", orDefault(b.Error, "the build failed")
		default:
			st.Status, st.Detail = "done", b.Ref
		}
		if newBuild {
			v.Key = "b" + b.ID
		}
		add(st)
	}
	buildDone := !newBuild || b.Status == "succeeded"
	// Approval and freeze: a change that waits before it reaches Nomad.
	if newApproval {
		add(progressStep{Key: "approval", Status: "waiting", Approval: in.approval.ID, Started: in.approval.Requested,
			Detail: "waiting for an approval: " + orDefault(in.approval.Summary, in.approval.Action)})
		if !newBuild {
			v.Key = "a" + in.approval.ID
		}
	}
	if f := in.freeze; f != nil && fresh && buildDone && !newApproval {
		detail := "the environment is frozen until " + f.Until.UTC().Format("2006-01-02 15:04 MST")
		if f.Reason != "" {
			detail += " (" + f.Reason + ")"
		}
		add(progressStep{Key: "freeze", Status: "waiting", Detail: detail})
	}
	// Release command.
	if r := in.release; r != nil {
		st := progressStep{Key: "release", Status: "pending"}
		switch {
		case fresh:
		case r.Pending && len(r.Waiting) > 0:
			st.Status, st.Detail = "waiting", "waiting for databases: "+strings.Join(r.Waiting, ", ")
		case r.Pending && r.Status == "failed":
			st.Status, st.Detail, st.Started, st.Finished = "failed", orDefault(r.Error, "the release command failed"), r.Started, r.Finished
		case r.Pending:
			st.Status, st.Started = "running", r.Started
			st.Detail = "running " + strings.Join(r.Command, " ")
		case r.Image == a.Image && r.Status == "succeeded":
			st.Status, st.Started, st.Finished = "done", r.Started, r.Finished
		default:
			st.Status = "skipped" // released before, or a change without a new image
		}
		add(st)
	}
	releasing := in.release != nil && in.release.Pending && !fresh
	// A succeeded build the reconciler handled without deploying it (its
	// approval was rejected, a signature or policy refused it).
	dropped := newBuild && b.Status == "succeeded" && a.Build == b.ID && !newApproval && in.freeze == nil
	// Rollout.
	ro := progressStep{Key: "rollout", Status: "pending"}
	switch {
	case dropped:
		ro.Status, ro.Detail = "failed", "build "+b.ID+" is not deployed: its canary was aborted, its verification failed, its approval was rejected or a policy refused it (see Events)"
	case fresh || releasing:
	case in.dep == nil:
		ro.Status = "skipped"
		ro.Detail = "no deployment: the job has none (a global app) or was not deployed yet"
	default:
		d := in.dep
		ro.Started = depStart
		ro.Finished = depEnd
		staged := false
		for _, name := range slices.Sorted(maps.Keys(d.TaskGroups)) {
			g := d.TaskGroups[name]
			ps := progressService{Name: name, Desired: g.DesiredTotal, Placed: g.PlacedAllocs, Healthy: g.HealthyAllocs, Unhealthy: g.UnhealthyAllocs}
			if g.DesiredCanaries > 0 {
				ps.Canary, ps.Promoted, ps.Desired = true, g.Promoted, max(g.DesiredCanaries, ps.Desired)
				if !g.Promoted {
					ps.Desired = g.DesiredCanaries
					staged = true
				}
				if sv := a.Service(name); sv != nil {
					ps.Weight = sv.CanaryWeight()
					if w, ok := in.weights[a.ConsulName(name)]; ok {
						ps.Weight = w
					}
				}
			}
			ro.Services = append(ro.Services, ps)
		}
		switch d.Status {
		case "successful":
			ro.Status = "done"
		case "failed", "cancelled":
			ro.Status, ro.Detail = "failed", deployEnd(d.StatusDescription)
		case "running":
			ro.Status = "running"
			if staged && allHealthy(ro.Services) {
				ro.Status, ro.Detail = "waiting", "new instances healthy: waiting for promotion"
			}
		case "paused", "blocked", "pending", "initializing":
			ro.Status, ro.Detail = "waiting", d.StatusDescription
		default:
			ro.Status, ro.Detail = "running", d.StatusDescription
		}
	}
	add(ro)
	// Verification.
	if a.Verifies() {
		st := progressStep{Key: "verify", Status: "pending"}
		if !fresh && !releasing && in.dep != nil {
			vr := in.verify
			st.Started, st.Finished = vr.Since, vr.Finished
			switch vr.Status {
			case "":
				st.Status, st.Detail = "skipped", "nothing to verify: only instance counts changed"
			case "waiting":
				st.Started = time.Time{}
				if ro.Status == "failed" {
					st.Status = "skipped"
				}
			case "verifying":
				st.Status, st.Detail = "running", verifyingDetail(&vr)
			case "passed":
				st.Status, st.Detail = "done", vr.Reason
			case "failed":
				st.Status, st.Detail = "failed", vr.Reason
			case "rolled_back":
				st.Status, st.Detail = "failed", vr.Reason+"; rolled back to version "+strconv.FormatUint(vr.RolledBackTo, 10)
			default:
				st.Status, st.Detail = "skipped", vr.Reason
			}
		}
		add(st)
	}
	// The whole: failed when a step failed, done when every step is,
	// waiting while the first unfinished step waits.
	v.Status = "succeeded"
	for _, st := range v.Steps {
		if !st.Started.IsZero() && (v.Started.IsZero() || st.Started.Before(v.Started)) {
			v.Started = st.Started
		}
		v.Finished = later(v.Finished, st.Finished)
	}
	for _, st := range v.Steps {
		if st.Status == "failed" {
			v.Status = "failed"
			break
		}
		if st.Status == "done" || st.Status == "skipped" {
			continue
		}
		v.Status = "running"
		if st.Status == "waiting" {
			v.Status = "waiting"
		}
		break
	}
	if in.dep == nil && !fresh && v.Status == "succeeded" {
		v.Status = "none"
	}
	v.Active = v.Status == "running" || v.Status == "waiting"
	if v.Active {
		v.Finished = time.Time{}
	}
	return v
}

func terminalDeployment(status string) bool {
	return status == "successful" || status == "failed" || status == "cancelled"
}

func allHealthy(ss []progressService) bool {
	for _, s := range ss {
		if s.Canary && !s.Promoted && s.Healthy < s.Desired {
			return false
		}
	}
	return true
}

// progressLogLines: the build log lines a progress step carries.
const progressLogLines = 8

// getProgress: GET /api/apps/{name}/progress.
func (s *Server) getProgress(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	writeJSON(w, s.progress(a, who(r).can(scopeLogs)))
}

// progress reads an app's latest deploy as steps (logs: build and
// explain log lines, the logs scope).
func (s *Server) progress(a *app.App, logs bool) progressView {
	in := progressIn{app: a}
	if a.Source != nil {
		if bs, err := s.builds(a.ID); err == nil {
			for i := range bs {
				if bs[i].Status != "skipped" {
					in.build = &bs[i]
					break
				}
			}
		}
		if b := in.build; b != nil && logs && b.allocID != "" && (b.Status == "running" || b.Status == "failed") {
			b.logs = s.maskLines(a.ID, "build output", s.lastLogLines(b.allocID, "build", progressLogLines))
		}
	}
	if p, err := s.store.GetProject(a.Project); err == nil && p.ProtectionOf(a.Environment) != nil {
		if all, err := s.store.ListApprovals(); err == nil {
			for _, ap := range all { // newest first
				if ap.Target == a.ID && ap.Status == store.ApprovalPending && (ap.Kind == "app" || ap.Kind == "build" || ap.Kind == "release") {
					in.approval = ap
					break
				}
			}
		}
	}
	in.freeze = s.frozenIn(a.Project, a.Environment, time.Now())
	if len(a.Release) > 0 {
		if rv, err := s.release(a); err == nil {
			in.release = rv
		}
	}
	deps, _, _ := s.nomad.Jobs().Deployments(a.ID, false, nil)
	if dep := latestDeployment(deps); dep != nil {
		// Nomad's return to the version before: the deploy is the one that failed.
		if d := revertedFrom(deps, dep.JobVersion); d != nil {
			dep = d
		}
		in.dep = dep
		in.verify = s.verifyState(a.ID, dep.JobVersion)
		for _, g := range dep.TaskGroups {
			if g.DesiredCanaries > 0 {
				in.weights, _ = s.canaryWeights()
				break
			}
		}
	}
	v := progressFrom(in)
	// Why the rollout failed or is stuck.
	for _, st := range v.Steps {
		if st.Key == "rollout" && (st.Status == "failed" || st.Status == "running" || st.Status == "waiting") {
			version := v.Version
			if e, err := s.explain(a, &version); err == nil && e.Kind != "" {
				if !logs {
					e.Logs = nil
				}
				v.Explain = e
			}
		}
	}
	return v
}
