package server

// Release pipelines (app.Pipeline): a project's environments in order,
// e.g. staging → production. A loop under a lease looks at each app of
// each stage but the last: once the deploy there is healthy, has stayed
// healthy for the stage's soak time and the stage's conditions hold (no
// firing alert of the app, its deploy verification passed, SLO burn below
// the stage's limit), the app's image is promoted to the next stage
// through the promote path (promote.go) as pipeline:<project>, a deployer
// of the project: a protected environment holds it as an approval, a
// freeze makes it wait, policies and signatures apply.
//
// Any new deploy of the stage restarts its soak: the time counts from
// the moment Nomad marked the deployment of the running version healthy.
// What the loop did per app and step is kept in flotila/pipelines/<project>
// (promotions, approvals, holds), from which the notify loop reads the
// events pipeline_promoted and pipeline_held. GET
// /api/projects/{project}/pipeline shows each app in each stage with the
// state of its move to the next.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	pipelineLease = 2 * time.Minute
	// pipelineRetry: a promotion that failed for an image is tried again
	// after this long (a policy, a signature, a store error).
	pipelineRetry = 10 * time.Minute
)

// Pipelines runs the release pipelines every interval until ctx ends.
func (s *Server) Pipelines(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("pipelines", func() { s.pipelinesOnce(time.Now().UTC()) })
		}
	}
}

// pipelinesOnce runs every project's pipeline once, as of now (tests pass
// a later time instead of waiting for a soak).
func (s *Server) pipelinesOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakePipelinesLease(replicaID, time.Now(), time.Now().Add(pipelineLease)); err != nil || !held {
		return
	}
	ps, err := s.store.ListProjects()
	if err != nil {
		slog.Warn("pipelines: projects", "err", err)
		return
	}
	for _, p := range ps {
		if p.Pipeline.Empty() {
			continue
		}
		if err := s.runPipeline(p, now); err != nil {
			slog.Warn("pipeline", "project", p.Name, "err", err)
		}
	}
}

// ---------- what each app looks like in each stage ----------

// stageHealth is an app's deploy in a stage.
type stageHealth struct {
	// State: healthy, deploying, failed (the deployment failed), paused
	// (the app is paused), stopped (no instances and no deployment) or
	// missing (no app of that name there).
	State   string
	Reason  string
	Since   time.Time // healthy since
	Version uint64    // the job version the deployment ran
}

// appStageHealth: is the app's running deploy healthy, since when? The
// deployment of the job's version (or an older one when the newer
// version needed none) must be successful and the job must run the
// record's image.
func (s *Server) appStageHealth(a *app.App) stageHealth {
	if a.Paused != nil {
		return stageHealth{State: "paused", Reason: "the app is paused"}
	}
	job, _, err := s.nomad.Jobs().Info(a.ID, store.Stale)
	if err != nil || job == nil {
		return stageHealth{State: "deploying", Reason: "not deployed yet"}
	}
	if img := jobAppImage(job.TaskGroups); img != "" && img != a.ImageRef() {
		return stageHealth{State: "deploying", Reason: "the job does not run " + a.Image + " yet"}
	}
	dep, _, err := s.nomad.Jobs().LatestDeployment(a.ID, store.Stale)
	if err == nil && dep == nil && jobCount(job.TaskGroups) == 0 {
		return stageHealth{State: "stopped", Reason: "no instances run"}
	}
	if err != nil || dep == nil {
		return stageHealth{State: "deploying", Reason: "no deployment yet"}
	}
	switch dep.Status {
	case "successful":
		return stageHealth{State: "healthy", Since: time.Unix(0, max(dep.ModifyTime, dep.CreateTime)).UTC(), Version: dep.JobVersion}
	case "failed", "cancelled":
		r := fmt.Sprintf("the deployment of version %d %s", dep.JobVersion, dep.Status)
		if dep.StatusDescription != "" {
			r += ": " + dep.StatusDescription
		}
		return stageHealth{State: "failed", Reason: r, Version: dep.JobVersion}
	}
	return stageHealth{State: "deploying", Reason: fmt.Sprintf("version %d is deploying", dep.JobVersion), Version: dep.JobVersion}
}

// jobAppImage is the image of the first "app" task of the job's groups.
func jobAppImage(groups []*api.TaskGroup) string {
	for _, g := range groups {
		for _, t := range g.Tasks {
			if t.Name == "app" {
				img, _ := t.Config["image"].(string)
				return img
			}
		}
	}
	return ""
}

// jobCount is the instances the job's groups ask for.
func jobCount(groups []*api.TaskGroup) int {
	n := 0
	for _, g := range groups {
		if g.Count != nil {
			n += *g.Count
		}
	}
	return n
}

// stageConditions: what holds the app's image in the stage (hold kind and
// reason; "" when nothing does).
func (s *Server) stageConditions(st app.PipelineStage, a *app.App, version uint64) (string, string) {
	if !st.AllowAlerts {
		if al := s.appAlert(a, time.Time{}, nil); al != "" {
			return "alert", "firing alert " + al
		}
	}
	switch v := s.verifyState(a.ID, version); v.Status {
	case "waiting", "verifying":
		return "verify", fmt.Sprintf("the verification of version %d is still running", version)
	case "failed", "rolled_back":
		r := fmt.Sprintf("the verification of version %d failed", version)
		if v.Reason != "" {
			r += ": " + v.Reason
		}
		return "verify", r
	}
	if st.MaxBurnRate > 0 {
		var targets []sloTarget
		for _, sv := range a.Services {
			if sv.SLO != nil && len(sv.Domains) > 0 {
				t := sloTarget{app: a, service: sv.Name, slo: sv.SLO}
				for _, d := range sv.Domains {
					t.hosts = append(t.hosts, strings.ToLower(d))
				}
				targets = append(targets, t)
			}
		}
		if len(targets) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			views, err := s.measureSLOs(ctx, targets)
			if err != nil {
				return "slo", "the SLO burn rate could not be measured: " + err.Error()
			}
			for _, v := range views {
				if v.Error != "" {
					return "slo", "the SLO burn rate could not be measured: " + v.Error
				}
				for _, o := range v.Objectives {
					if b, ok := o.Burn["1h"]; ok && b > st.MaxBurnRate {
						return "slo", fmt.Sprintf("%s %s burns its error budget %.1f× (at most %g×)", v.Service, o.Kind, b, st.MaxBurnRate)
					}
				}
			}
		}
	}
	return "", ""
}

// moveFacts is what decides an app's move from one stage to the next.
type moveFacts struct {
	NoSource, NoTarget bool
	Same               bool // the target runs the source's image
	Health             stageHealth
	Soak               time.Duration
	Paused             bool   // the pipeline is paused
	Frozen             string // the target environment's freeze ("" none)
	Locked             string // a lockdown covers the project ("" none; lockdown.go)
	// Rec: the loop's record of this move, when about the source's image.
	Rec *store.PipelineMove
	// Approval: the record's approval (nil when gone or none).
	Approval *store.Approval
}

// moveState is where a move stands. Status: none (no app in the source
// stage), no_target, in_sync, deploying, soaking, paused, held,
// pending_approval, rejected, failed or ready.
type moveState struct {
	Status    string
	Hold      string
	Reason    string
	SoakUntil time.Time
}

// decideMove: conds is asked only for a soaked image (it may query
// Prometheus).
func decideMove(f moveFacts, conds func() (string, string), now time.Time) moveState {
	switch {
	case f.NoSource:
		return moveState{Status: "none"}
	case f.NoTarget:
		return moveState{Status: "no_target", Reason: "no app of that name in the next stage"}
	case f.Same:
		return moveState{Status: "in_sync"}
	}
	if r := f.Rec; r != nil {
		switch r.Status {
		case "pending_approval":
			a := f.Approval
			switch {
			case a == nil:
				return moveState{Status: "rejected", Reason: "approval " + r.Approval + " is gone"}
			case a.Status == "pending":
				return moveState{Status: "pending_approval", Reason: "waits for approval " + a.ID}
			case a.Status == "approved" && a.Error != "":
				return moveState{Status: "failed", Reason: "approved, but applying it failed: " + a.Error}
			case a.Status != "approved":
				who := ""
				if a.DecidedBy != "" {
					who = " by " + a.DecidedBy
				}
				return moveState{Status: "rejected", Reason: fmt.Sprintf("approval %s %s%s", a.ID, a.Status, who)}
			}
		case "rejected":
			return moveState{Status: "rejected", Reason: r.Reason}
		case "failed":
			if now.Before(r.Since.Add(pipelineRetry)) {
				return moveState{Status: "failed", Reason: r.Reason}
			}
		}
	}
	h := f.Health
	switch h.State {
	case "failed":
		return moveState{Status: "held", Hold: "unhealthy", Reason: h.Reason}
	case "paused", "stopped":
		return moveState{Status: "held", Hold: h.State, Reason: h.Reason}
	case "healthy":
	default:
		return moveState{Status: "deploying", Reason: h.Reason}
	}
	until := h.Since.Add(f.Soak)
	if now.Before(until) {
		return moveState{Status: "soaking", SoakUntil: until}
	}
	if f.Paused {
		return moveState{Status: "paused", Reason: "the pipeline is paused", SoakUntil: until}
	}
	if f.Locked != "" {
		return moveState{Status: "held", Hold: "lockdown", Reason: f.Locked, SoakUntil: until}
	}
	if kind, why := conds(); kind != "" {
		return moveState{Status: "held", Hold: kind, Reason: why, SoakUntil: until}
	}
	if f.Frozen != "" {
		return moveState{Status: "held", Hold: "frozen", Reason: f.Frozen, SoakUntil: until}
	}
	return moveState{Status: "ready", SoakUntil: until}
}

// ---------- the view ----------

type pipelineMoveView struct {
	To        string    `json:"to"`
	Status    string    `json:"status"`
	Hold      string    `json:"hold,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Soak      string    `json:"soak"`
	SoakUntil time.Time `json:"soak_until,omitzero"`
	Approval  string    `json:"approval,omitempty"`
	// The last promotion of this move.
	Promoted      time.Time `json:"promoted,omitzero"`
	PromotedImage string    `json:"promoted_image,omitempty"`

	src, dst *app.App
	rec      *store.PipelineMove
}

type pipelineStageView struct {
	Environment  string            `json:"environment"`
	ID           string            `json:"id,omitempty"`
	Image        string            `json:"image,omitempty"`
	Commit       string            `json:"commit,omitempty"`
	Deploy       string            `json:"deploy"` // healthy | deploying | failed | paused | stopped | missing
	DeployReason string            `json:"deploy_reason,omitempty"`
	HealthySince time.Time         `json:"healthy_since,omitzero"`
	Next         *pipelineMoveView `json:"next,omitempty"`
}

type pipelineAppView struct {
	Name   string              `json:"name"`
	Stages []pipelineStageView `json:"stages"`
}

type pipelineView struct {
	Project  string            `json:"project"`
	Pipeline *app.Pipeline     `json:"pipeline"`
	Checked  time.Time         `json:"checked,omitzero"`
	Apps     []pipelineAppView `json:"apps"`
}

// evalPipeline looks at every app of the pipeline in every stage.
func (s *Server) evalPipeline(p *app.Project, st *store.PipelineState, now time.Time) (pipelineView, error) {
	pl := p.Pipeline
	v := pipelineView{Project: p.Name, Pipeline: pl, Checked: st.Checked, Apps: []pipelineAppView{}}
	byEnv := map[string]map[string]*app.App{}
	names := map[string]bool{}
	for _, stage := range pl.Stages {
		apps, _, err := s.envContents(p.Name, stage.Environment)
		if err != nil {
			return v, err
		}
		byEnv[stage.Environment] = map[string]*app.App{}
		for _, a := range apps {
			if pl.Includes(a.Name) {
				byEnv[stage.Environment][a.Name] = a
				names[a.Name] = true
			}
		}
	}
	frozen := map[string]string{}
	for _, stage := range pl.Stages[1:] {
		if f := p.FrozenAt(stage.Environment, now); f != nil && p.ProtectionOf(stage.Environment) == nil {
			frozen[stage.Environment] = frozenMsg(f, p.Name, stage.Environment)
		}
	}
	locked := s.lockedFor(p.Name)
	for _, n := range slices.Sorted(maps.Keys(names)) {
		av := pipelineAppView{Name: n}
		health := make([]stageHealth, len(pl.Stages))
		for i, stage := range pl.Stages {
			sv := pipelineStageView{Environment: stage.Environment, Deploy: "missing"}
			if a := byEnv[stage.Environment][n]; a != nil {
				health[i] = s.appStageHealth(a)
				sv.ID, sv.Image, sv.Commit = a.ID, a.Image, s.commitOf(a)
				sv.Deploy, sv.DeployReason, sv.HealthySince = health[i].State, health[i].Reason, health[i].Since
			}
			av.Stages = append(av.Stages, sv)
		}
		for i, step := range pl.Steps() {
			src, dst := byEnv[step.From.Environment][n], byEnv[step.To][n]
			mv := &pipelineMoveView{To: step.To, Soak: step.From.Soak, src: src, dst: dst}
			f := moveFacts{NoSource: src == nil, NoTarget: dst == nil, Health: health[i], Soak: step.From.SoakTime(),
				Paused: pl.Paused, Frozen: frozen[step.To], Locked: locked}
			if src != nil && dst != nil {
				f.Same = sameImage(src, dst, av.Stages[i].Commit, av.Stages[i+1].Commit)
			}
			if rec := st.Steps[store.MoveKey(n, step.To)]; rec != nil {
				mv.rec, mv.Promoted, mv.PromotedImage = rec, rec.Promoted, rec.PromotedImage
				if src != nil && rec.Image == src.Image {
					f.Rec = rec
					mv.Approval = rec.Approval
					if rec.Status == "pending_approval" && rec.Approval != "" {
						if a, _, err := s.store.GetApproval(rec.Approval); err == nil {
							f.Approval = a
						} else if !errors.Is(err, store.ErrNotFound) {
							return v, err
						}
					}
				}
			}
			conds := func() (string, string) { return s.stageConditions(step.From, src, health[i].Version) }
			ms := decideMove(f, conds, now)
			mv.Status, mv.Hold, mv.Reason, mv.SoakUntil = ms.Status, ms.Hold, ms.Reason, ms.SoakUntil
			av.Stages[i].Next = mv
		}
		v.Apps = append(v.Apps, av)
	}
	return v, nil
}

// ---------- the loop ----------

// runPipeline evaluates the project's pipeline and acts: promotes ready
// images, records holds, approvals and failures.
func (s *Server) runPipeline(p *app.Project, now time.Time) error {
	st, err := s.store.GetPipelineState(p.Name)
	if err != nil {
		return err
	}
	view, err := s.evalPipeline(p, st, now)
	if err != nil {
		return err
	}
	if st.Steps == nil {
		st.Steps = map[string]*store.PipelineMove{}
	}
	stamp := time.Now().UTC() // recorded times: the clock, even when now is a test's
	live := map[string]bool{}
	for _, av := range view.Apps {
		for _, sv := range av.Stages {
			mv := sv.Next
			if mv == nil || mv.src == nil {
				continue
			}
			key := store.MoveKey(av.Name, mv.To)
			live[key] = true
			rec := st.Steps[key]
			if rec == nil {
				rec = &store.PipelineMove{App: av.Name, From: sv.Environment, To: mv.To}
			}
			set := func(status, hold, reason string) {
				if rec.Status != status || rec.Hold != hold || rec.Image != mv.src.Image {
					rec.Since = stamp
				}
				rec.Status, rec.Hold, rec.Reason, rec.Image, rec.From = status, hold, clipReason(reason), mv.src.Image, sv.Environment
				st.Steps[key] = rec
			}
			switch mv.Status {
			case "ready":
				from := ""
				if mv.dst != nil {
					from = mv.dst.Image
				}
				res := s.pipelinePromote(p.Name, sv.Environment, mv.To, av.Name)
				switch {
				case res.Status == "promoted":
					set("promoted", "", "")
					rec.Approval, rec.Promoted, rec.PromotedImage, rec.PromotedFrom = "", stamp, mv.src.Image, from
				case res.Status == "pending approval":
					set("pending_approval", "", "waits for approval "+res.Approval)
					rec.Approval, rec.PromotedFrom = res.Approval, from
				case res.Status == "unchanged":
				case strings.Contains(res.Error, "is frozen until"):
					set("held", "frozen", res.Error)
				default:
					set("failed", "", cmp.Or(res.Error, "the promotion "+res.Status))
				}
				slog.Info("pipeline promote", "project", p.Name, "app", av.Name, "from", sv.Environment, "to", mv.To, "status", res.Status, "error", res.Error)
			case "held", "rejected":
				set(mv.Status, mv.Hold, mv.Reason)
			case "failed":
				if rec.Status == "pending_approval" { // approved, applying failed
					set("failed", "", mv.Reason)
				}
			case "in_sync":
				if rec.Status == "pending_approval" { // approved and applied
					set("promoted", "", "")
					rec.Promoted, rec.PromotedImage = stamp, mv.src.Image
				}
			default:
				if rec.Status == "held" { // no longer held: a new hold is news
					rec.Status, rec.Hold, rec.Reason = "", "", ""
				}
			}
		}
	}
	for k, r := range st.Steps {
		if !live[k] && r.Promoted.IsZero() {
			delete(st.Steps, k)
		}
	}
	st.Checked = stamp
	return s.store.PutPipelineState(st)
}

func clipReason(r string) string {
	if len(r) > 500 {
		return r[:497] + "..."
	}
	return r
}

// pipelineIdentity: the pipeline deploys as a deployer of its project.
func pipelineIdentity(project string) identity {
	ps := []string{project}
	return identity{Name: "pipeline:" + project, Role: auth.Deployer, Via: "pipeline", Projects: ps, base: auth.Deployer, baseIn: ps}
}

// pipelinePromote promotes one app's image from one environment to the
// next through POST /api/projects/{project}/promote as the pipeline.
func (s *Server) pipelinePromote(project, from, to, name string) promoteResult {
	body, _ := json.Marshal(promoteBody{From: from, To: to, Apps: []string{name}})
	path := "/api/projects/" + url.PathEscape(project) + "/promote"
	req := httptest.NewRequestWithContext(context.WithValue(context.Background(), hookIDKey{}, pipelineIdentity(project)), http.MethodPost, path, strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("project", project)
	rec := httptest.NewRecorder()
	s.need(auth.Deployer, s.promoteApps)(rec, req)
	var out struct {
		Error   string          `json:"error"`
		Results []promoteResult `json:"results"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code >= 300 || len(out.Results) == 0 {
		return promoteResult{App: name, Status: "failed", Error: cmp.Or(out.Error, fmt.Sprintf("the promotion answered %d", rec.Code))}
	}
	return out.Results[0]
}

// pipelineEvents: promotions and holds recorded since from.
func (s *Server) pipelineEvents(from time.Time) []event {
	states, err := s.store.PipelineStates()
	if err != nil {
		return nil
	}
	var out []event
	for _, st := range states {
		for _, k := range slices.Sorted(maps.Keys(st.Steps)) {
			m := st.Steps[k]
			id := app.MakeID(st.Project, m.To, m.App)
			base := "pipeline/" + st.Project + "/" + k
			if !m.Promoted.IsZero() && !m.Promoted.Before(from) {
				d := fmt.Sprintf("%s: %s promoted from %s to %s", m.App, m.PromotedImage, m.From, m.To)
				if m.PromotedFrom != "" {
					d += " (was " + m.PromotedFrom + ")"
				}
				out = append(out, event{Key: fmt.Sprintf("%s/promoted/%d", base, m.Promoted.UnixNano()), Event: "pipeline_promoted", Name: id, Project: st.Project, Time: m.Promoted, Detail: d})
			}
			if (m.Status == "held" || m.Status == "rejected" || m.Status == "failed") && !m.Since.Before(from) {
				d := fmt.Sprintf("%s: %s held in %s on its way to %s: %s", m.App, m.Image, m.From, m.To, m.Reason)
				out = append(out, event{Key: fmt.Sprintf("%s/held/%d", base, m.Since.UnixNano()), Event: "pipeline_held", Name: id, Project: st.Project, Time: m.Since, Detail: d})
			}
		}
	}
	return out
}

// ---------- API ----------

// getPipeline: GET /api/projects/{project}/pipeline: each app in each
// stage and where its move to the next stands.
func (s *Server) getPipeline(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	if p.Pipeline.Empty() {
		writeJSON(w, pipelineView{Project: p.Name, Apps: []pipelineAppView{}})
		return
	}
	st, err := s.store.GetPipelineState(p.Name)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	v, err := s.evalPipeline(p, st, time.Now().UTC())
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}
