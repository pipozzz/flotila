package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// deployApp registers an app's job. Services the Nomad Autoscaler scales
// keep their live instance count (moved into min–max): a deploy changes
// the image or settings, not how many instances the load asked for. The
// register is checked against the job's modify index, so a scaling in
// between makes it read the counts again.
//
// An app whose current image waits for its release command gets the
// release job instead (nil response): the reconciler deploys after it.
func (s *Server) deployApp(a *app.App) (*api.JobRegisterResponse, error) {
	if err := s.resolveEnv(a); err != nil {
		return nil, err
	}
	if err := s.resolveFiles(a); err != nil {
		return nil, err
	}
	if err := s.writeResolvedEnv(a); err != nil {
		return nil, err
	}
	if a.NeedsRelease() {
		return nil, s.startRelease(a, false)
	}
	if err := s.setShellEntrypoint(a); err != nil {
		return nil, err
	}
	a.Tracing = s.tracingOn()
	a.Profiling = s.profilingAddr()
	resp, err := s.registerApp(a)
	if err == nil {
		s.clearWeights(a) // a new version starts at its own weight
		s.noteDeploy(a)
		s.recordDeploy(a)
	}
	return resp, err
}

// registerApp registers the app's job, keeping autoscaled counts, and
// records it as flotila's version (jobdrift.go).
func (s *Server) registerApp(a *app.App) (*api.JobRegisterResponse, error) {
	resp, err := s.registerAppJob(a)
	if err == nil {
		s.noteJob(defaultNS, a.ID, "app", a.ID)
	}
	return resp, err
}

func (s *Server) registerAppJob(a *app.App) (*api.JobRegisterResponse, error) {
	if (a.HasFiles() && a.FilesResolved == nil) || (a.DerivedEnv() && a.Resolved == nil) {
		// Registered without deployApp (volume restores): the config files'
		// items and the resolved env (a service's own env, groups) must
		// match what the job renders.
		if err := s.resolveEnv(a); err != nil {
			return nil, err
		}
		if err := s.resolveFiles(a); err != nil {
			return nil, err
		}
		if err := s.writeResolvedEnv(a); err != nil {
			return nil, err
		}
	}
	if cur, _, err := s.nomad.Jobs().Info(a.ID, nil); isNotFound(err) {
		a.FirstVersion = true
	} else if err != nil {
		return nil, err
	} else if purged, err := s.switchJobType(a, cur); err != nil {
		return nil, fmt.Errorf("switching the app's job to %s: %w", jobTypeOf(a), err)
	} else if purged {
		a.FirstVersion = true // replicated <-> global (global.go)
	}
	if err := s.setLinkPorts(a); err != nil {
		return nil, err
	}
	a.WaitLinks = s.startingLinks(a)
	s.resolveAppDepends(a)
	s.setImageArchs(a)
	for range 5 {
		job := render.AppJob(a)
		scaled := false
		for _, tg := range job.TaskGroups {
			scaled = scaled || tg.Scaling != nil
		}
		if !scaled {
			resp, _, err := s.nomad.Jobs().Register(job, nil)
			return resp, err
		}
		cur, _, err := s.nomad.Jobs().Info(a.ID, nil)
		if isNotFound(err) {
			resp, _, err := s.nomad.Jobs().Register(job, nil)
			return resp, err
		} else if err != nil {
			return nil, err
		}
		keepScaledCounts(a, job, cur)
		resp, _, err := s.nomad.Jobs().RegisterOpts(job, &api.RegisterOptions{EnforceIndex: true, ModifyIndex: *cur.JobModifyIndex}, nil)
		if err != nil && strings.Contains(err.Error(), "modify index") {
			continue // scaled meanwhile
		}
		return resp, err
	}
	return nil, errors.New("the app keeps being scaled; try again")
}

// keepScaledCounts gives the autoscaled services of job (a's, rendered)
// the counts they run with in cur, the registered job, moved into their
// min–max; a resumed app's (pause.go) the count it had when paused.
// registerApp and a dry run's plan (dryrun.go) both use it.
func keepScaledCounts(a *app.App, job, cur *api.Job) {
	live := map[string]int{}
	for _, tg := range cur.TaskGroups {
		if tg.Name != nil && tg.Count != nil {
			live[*tg.Name] = *tg.Count
		}
	}
	for _, tg := range job.TaskGroups {
		n, ok := live[*tg.Name]
		if c, resumed := a.ResumeCounts[*tg.Name]; resumed && n == 0 {
			n, ok = c, true
		}
		if ok && tg.Scaling != nil && n > 0 && !a.Asleep(*tg.Name) && (tg.Scaling.Enabled == nil || *tg.Scaling.Enabled) {
			n = max(int(*tg.Scaling.Min), min(n, int(*tg.Scaling.Max)))
			tg.Count = &n
		}
	}
}

// scalingView is a service's autoscaling state as Nomad has it.
type scalingView struct {
	Service string         `json:"service"`
	Desired int            `json:"desired"`
	Running int            `json:"running"`
	Events  []scalingEvent `json:"events"`
	// Metric: the service's metric target and its current value.
	Metric *scalingMetric `json:"metric,omitempty"`
}

// scalingMetric is a metric target as the autoscaler sees it now.
type scalingMetric struct {
	Kind     string  `json:"kind"` // query or queue
	Describe string  `json:"describe"`
	Target   float64 `json:"target"`
	// Value per instance (what the check compares with the target) and,
	// for totals (a queue's depth, a rate or sum), the total before it is
	// divided by the running instances.
	Value       *float64 `json:"value,omitempty"`
	Total       *float64 `json:"total,omitempty"`
	PerInstance bool     `json:"per_instance,omitempty"`
	// Error: why there is no value (Prometheus away, no data yet).
	Error string `json:"error,omitempty"`
	// Query: the PromQL the scaling policy runs.
	Query string `json:"query"`
}

// scaleMetricNow reads a service's metric target from Prometheus.
func (s *Server) scaleMetricNow(ctx context.Context, a *app.App, sv *app.Service) *scalingMetric {
	m := sv.Autoscale.Metric
	out := &scalingMetric{Kind: "query", Describe: m.Describe(), Target: m.Target, PerInstance: m.PerInstance(), Query: render.MetricQuery(a, sv)}
	if m.Queue != nil {
		out.Kind = "queue"
	}
	prom, err := s.prometheus()
	if err != nil {
		out.Error = "needs the Prometheus of app autoscaling: " + err.Error()
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	one := func(q string) (*float64, error) {
		res, err := promQuery(ctx, prom, q)
		if err != nil {
			return nil, err
		}
		if len(res) == 0 || math.IsNaN(res[0].Value) {
			return nil, nil
		}
		return &res[0].Value, nil
	}
	if out.Value, err = one(out.Query); err != nil {
		out.Error = err.Error()
		return out
	}
	if out.PerInstance {
		out.Total, _ = one(render.MetricValueQuery(a, sv))
	}
	if out.Value == nil {
		out.Error = "no data yet"
		if m.Queue != nil {
			out.Error += ": the control plane reads the queue every 20 s and Prometheus scrapes it every 30 s (the database must run and the queue exist)"
		} else {
			out.Error += ": the metric has no series for this app in the window"
		}
	}
	return out
}

type scalingEvent struct {
	Time    int64          `json:"time"` // unix ns
	Count   *int64         `json:"count,omitempty"`
	Prev    int64          `json:"previous_count"`
	Message string         `json:"message"`
	Error   bool           `json:"error,omitempty"`
	Meta    map[string]any `json:"meta,omitempty"`
}

// appScaling: GET /api/apps/{name}/scaling, the live count and the last
// scaling events of each service (the autoscaler's reasons included).
func (s *Server) appScaling(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	st, _, err := s.nomad.Jobs().ScaleStatus(a.ID, nil)
	if isNotFound(err) {
		writeJSON(w, []scalingView{})
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	out := []scalingView{}
	for _, sv := range a.Services {
		g, ok := st.TaskGroups[sv.Name]
		if !ok {
			continue
		}
		v := scalingView{Service: sv.Name, Desired: g.Desired, Running: g.Running, Events: []scalingEvent{}}
		for _, e := range g.Events {
			v.Events = append(v.Events, scalingEvent{Time: int64(e.Time), Count: e.Count, Prev: e.PreviousCount, Message: e.Message, Error: e.Error, Meta: e.Meta})
		}
		if sv.Autoscale != nil && sv.Autoscale.Metric != nil {
			v.Metric = s.scaleMetricNow(r.Context(), a, &sv)
		}
		sort.Slice(v.Events, func(i, j int) bool { return v.Events[i].Time > v.Events[j].Time })
		if len(v.Events) > 20 {
			v.Events = v.Events[:20]
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}
