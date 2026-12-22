package server

import (
	"errors"
	"net/http"
	"sort"
	"strings"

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
	a.Tracing = s.tracingOn()
	resp, err := s.registerApp(a)
	if err == nil {
		s.clearWeights(a) // a new version starts at its own weight
		s.noteDeploy(a)
		s.recordDeploy(a)
	}
	return resp, err
}

// registerApp registers the app's job, keeping autoscaled counts.
func (s *Server) registerApp(a *app.App) (*api.JobRegisterResponse, error) {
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
	if _, _, err := s.nomad.Jobs().Info(a.ID, nil); isNotFound(err) {
		a.FirstVersion = true
	} else if err != nil {
		return nil, err
	}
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
		live := map[string]int{}
		for _, tg := range cur.TaskGroups {
			if tg.Name != nil && tg.Count != nil {
				live[*tg.Name] = *tg.Count
			}
		}
		for _, tg := range job.TaskGroups {
			n, ok := live[*tg.Name]
			if c, resumed := a.ResumeCounts[*tg.Name]; resumed && n == 0 {
				n, ok = c, true // resumed (pause.go): the count it had when paused
			}
			if ok && tg.Scaling != nil && n > 0 && !a.Asleep(*tg.Name) && (tg.Scaling.Enabled == nil || *tg.Scaling.Enabled) {
				n = max(int(*tg.Scaling.Min), min(n, int(*tg.Scaling.Max)))
				tg.Count = &n
			}
		}
		resp, _, err := s.nomad.Jobs().RegisterOpts(job, &api.RegisterOptions{EnforceIndex: true, ModifyIndex: *cur.JobModifyIndex}, nil)
		if err != nil && strings.Contains(err.Error(), "modify index") {
			continue // scaled meanwhile
		}
		return resp, err
	}
	return nil, errors.New("the app keeps being scaled; try again")
}

// scalingView is a service's autoscaling state as Nomad has it.
type scalingView struct {
	Service string         `json:"service"`
	Desired int            `json:"desired"`
	Running int            `json:"running"`
	Events  []scalingEvent `json:"events"`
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
		sort.Slice(v.Events, func(i, j int) bool { return v.Events[i].Time > v.Events[j].Time })
		if len(v.Events) > 20 {
			v.Events = v.Events[:20]
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}
