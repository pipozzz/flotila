package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Environment schedules (app/envschedule.go). An environment's record in
// flotila/env-schedules/<project>/<env> holds its pause and resume
// entries and the entry applied now (State). A replica holding the lease
// looks every 30 s: when an entry newer than State has passed, it becomes
// the State, and every app of the environment that is not excluded and
// not yet in State.Done gets its action through the same pause and resume
// as the app's own routes. The action is applied once per app and entry
// (apps created later get it on the next pass), so a person who resumes
// one app by hand keeps it running until the next entry. A scheduled pause
// is recorded with Origin "schedule"; a scheduled resume ends only those
// pauses, never one made by hand. Freezes do not hold it (a pause is not a
// deploy); protected environments refuse a schedule. An override applies
// pause or resume to the whole environment now, until the next entry.

var envScheduleMu sync.Mutex // one pass at a time

// EnvSchedules runs on every replica; the one holding the lease does the work.
func (s *Server) EnvSchedules(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("env-schedules", func() { s.envScheduleOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) envScheduleOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	envScheduleMu.Lock()
	defer envScheduleMu.Unlock()
	recs, err := s.store.ListEnvSchedules("")
	if err != nil || len(recs) == 0 {
		return
	}
	if held, err := s.store.TakeEnvScheduleLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !held {
		return
	}
	apps, err := s.envApps()
	if err != nil {
		slog.Warn("env schedule: apps", "err", err)
		return
	}
	for _, rec := range recs {
		p, err := s.store.GetProject(rec.Project)
		if err != nil || !slices.Contains(p.Environments, rec.Environment) || p.ProtectionOf(rec.Environment) != nil || p.IsArchived() {
			continue
		}
		if err := s.runEnvSchedule(rec, apps[rec.Project+"/"+rec.Environment], "", now); err != nil {
			slog.Warn("env schedule", "project", rec.Project, "environment", rec.Environment, "err", err)
		}
	}
}

// envApps: the apps of every environment ("<project>/<env>").
func (s *Server) envApps() (map[string][]*app.App, error) {
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	out := map[string][]*app.App{}
	for _, id := range ids {
		if a, err := s.store.Get(id); err == nil && a.Project != "" {
			k := a.Project + "/" + a.Environment
			out[k] = append(out[k], a)
		}
	}
	for _, l := range out {
		sort.Slice(l, func(i, j int) bool { return l[i].Name < l[j].Name })
	}
	return out, nil
}

// advance makes the schedule's entry in force the state when it is newer
// than the state (the last one goes into the history).
func advance(rec *store.EnvScheduleRec, now time.Time) bool {
	cur, _ := rec.Schedule.At(now)
	if cur == nil || rec.State != nil && !cur.Since.After(rec.State.Since) {
		return false
	}
	setEnvState(rec, &store.EnvScheduleState{Action: cur.Action, Cron: cur.Cron, Since: cur.Since, Applied: now})
	return true
}

func setEnvState(rec *store.EnvScheduleRec, st *store.EnvScheduleState) {
	if old := rec.State; old != nil {
		h := *old
		h.Done, h.Errors = nil, nil
		rec.History = append([]store.EnvScheduleState{h}, rec.History...)
		if len(rec.History) > store.MaxEnvScheduleHistory {
			rec.History = rec.History[:store.MaxEnvScheduleHistory]
		}
	}
	rec.State = st
}

// runEnvSchedule advances the state and applies it to the apps it did not
// reach yet, then writes the record if anything changed. by is the person
// of an override ("" for the loop).
func (s *Server) runEnvSchedule(rec *store.EnvScheduleRec, apps []*app.App, by string, now time.Time) error {
	changed := advance(rec, now)
	st := rec.State
	if st == nil {
		return nil
	}
	if by == "" {
		by = st.By
	}
	who := "schedule:" + rec.Project + "/" + rec.Environment
	if by != "" {
		who = by
	}
	names := map[string]bool{}
	for _, a := range apps {
		names[a.Name] = true
	}
	// Apps deleted meanwhile leave Done (one made again under the name
	// gets the action).
	if n := len(st.Done); n > 0 {
		st.Done = slices.DeleteFunc(st.Done, func(x string) bool { return !names[x] })
		changed = changed || len(st.Done) != n
	}
	for _, a := range apps {
		if rec.Schedule.Excludes(a.Name) || slices.Contains(st.Done, a.Name) {
			continue
		}
		did, err := s.envAction(st.Action, a.ID, who, rec.Schedule.SuspendCron, now)
		changed = true
		if err != nil {
			if st.Errors == nil {
				st.Errors = map[string]string{}
			}
			st.Errors[a.Name] = err.Error()
			continue
		}
		delete(st.Errors, a.Name)
		if len(st.Errors) == 0 {
			st.Errors = nil
		}
		st.Done = append(st.Done, a.Name)
		if did {
			st.Changed = append(st.Changed, a.Name)
			slog.Info("env schedule", "app", a.ID, "action", st.Action, "by", who)
		}
	}
	if !changed {
		return nil
	}
	return s.store.PutEnvSchedule(rec)
}

// envAction pauses or resumes one app; did: it changed the app (a paused
// app stays paused, an app paused by hand or running stays as it is).
func (s *Server) envAction(action, id, by string, suspendCron bool, now time.Time) (bool, error) {
	var err error
	if action == app.EnvPause {
		_, err = s.pauseAs(id, by, app.PauseOriginSchedule, suspendCron, now)
		if errors.Is(err, errPaused) {
			return false, nil
		}
	} else {
		_, err = s.resumeAs(id, by, app.PauseOriginSchedule, now)
		if errors.Is(err, errNotPaused) || errors.Is(err, errPausedByHand) {
			return false, nil
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	var qe quotaErr
	if errors.As(err, &qe) {
		err = qe.error
	}
	return err == nil, err
}

// envScheduleView is an environment's schedule as the API shows it.
type envScheduleView struct {
	Project     string                   `json:"project"`
	Environment string                   `json:"environment"`
	Schedule    app.EnvSchedule          `json:"schedule"`
	By          string                   `json:"by,omitempty"`
	Updated     time.Time                `json:"updated"`
	Current     *app.EnvScheduleEntry    `json:"current,omitempty"` // the schedule's entry in force
	Next        *app.EnvScheduleEntry    `json:"next,omitempty"`
	State       *store.EnvScheduleState  `json:"state,omitempty"`
	History     []store.EnvScheduleState `json:"history,omitempty"`
	// Protected: the environment became protected; the schedule waits.
	Protected bool `json:"protected,omitempty"`
	// Apps of the environment; Paused: those paused now, ByHand: paused
	// by hand (a scheduled resume leaves them).
	Apps   int      `json:"apps"`
	Paused []string `json:"paused,omitempty"`
	ByHand []string `json:"paused_by_hand,omitempty"`
}

func viewEnvSchedule(rec *store.EnvScheduleRec, p *app.Project, apps []*app.App, now time.Time) envScheduleView {
	cur, next := rec.Schedule.At(now)
	v := envScheduleView{Project: rec.Project, Environment: rec.Environment, Schedule: rec.Schedule, By: rec.By, Updated: rec.Updated,
		Current: cur, Next: next, State: rec.State, History: rec.History, Apps: len(apps)}
	if p != nil && p.ProtectionOf(rec.Environment) != nil {
		v.Protected = true
	}
	if v.State != nil {
		st := *v.State
		st.Done = nil // the apps count is enough
		v.State = &st
	}
	for _, a := range apps {
		if a.IsPaused() {
			v.Paused = append(v.Paused, a.Name)
			if !a.PausedBySchedule() {
				v.ByHand = append(v.ByHand, a.Name)
			}
		}
	}
	return v
}

// listEnvSchedules: GET /api/projects/{project}/env-schedules.
func (s *Server) listEnvSchedules(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	recs, err := s.store.ListEnvSchedules(p.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	apps, err := s.envApps()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	out := []envScheduleView{}
	for _, rec := range recs {
		if slices.Contains(p.Environments, rec.Environment) {
			out = append(out, viewEnvSchedule(rec, p, apps[p.Name+"/"+rec.Environment], now))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return slices.Index(p.Environments, out[i].Environment) < slices.Index(p.Environments, out[j].Environment)
	})
	writeJSON(w, map[string]any{"schedules": out})
}

// envScheduleTarget loads the project and checks the environment.
func (s *Server) envScheduleTarget(w http.ResponseWriter, r *http.Request) (*app.Project, string, bool) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return nil, "", false
	}
	env := r.PathValue("env")
	if !slices.Contains(p.Environments, env) {
		httpErr(w, 404, fmt.Errorf("project %s has no environment %q", p.Name, env))
		return nil, "", false
	}
	return p, env, true
}

// getEnvSchedule: GET /api/projects/{project}/environments/{env}/schedule.
func (s *Server) getEnvSchedule(w http.ResponseWriter, r *http.Request) {
	p, env, ok := s.envScheduleTarget(w, r)
	if !ok {
		return
	}
	rec, err := s.store.GetEnvSchedule(p.Name, env)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("environment %s/%s has no schedule", p.Name, env))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	apps, err := s.envApps()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, viewEnvSchedule(rec, p, apps[p.Name+"/"+env], time.Now().UTC()))
}

// putEnvSchedule: PUT /api/projects/{project}/environments/{env}/schedule
// (an admin of the project). The entry in force is applied by the loop
// within 30 s, unless an override or an earlier pass already applied it.
func (s *Server) putEnvSchedule(w http.ResponseWriter, r *http.Request) {
	p, env, ok := s.envScheduleTarget(w, r)
	if !ok {
		return
	}
	var sch app.EnvSchedule
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sch); err != nil {
		httpErr(w, 400, err)
		return
	}
	if p.ProtectionOf(env) != nil {
		httpErr(w, 422, fmt.Errorf("environment %s is protected: its changes wait for approvals, so it cannot have a schedule", env))
		return
	}
	if err := sch.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	rec, err := s.store.GetEnvSchedule(p.Name, env)
	if errors.Is(err, store.ErrNotFound) {
		rec = &store.EnvScheduleRec{Project: p.Name, Environment: env}
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	rec.Schedule, rec.By, rec.Updated = sch, who(r).Name, now.Truncate(time.Second)
	if err := s.store.PutEnvSchedule(rec); err != nil {
		httpErr(w, 409, fmt.Errorf("changed meanwhile, try again: %w", err))
		return
	}
	apps, err := s.envApps()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, viewEnvSchedule(rec, p, apps[p.Name+"/"+env], now))
}

// deleteEnvSchedule: DELETE /api/projects/{project}/environments/{env}/schedule.
// Apps the schedule paused stay paused (resume them, or the environment
// with an override first).
func (s *Server) deleteEnvSchedule(w http.ResponseWriter, r *http.Request) {
	p, env, ok := s.envScheduleTarget(w, r)
	if !ok {
		return
	}
	if _, err := s.store.GetEnvSchedule(p.Name, env); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("environment %s/%s has no schedule", p.Name, env))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.DeleteEnvSchedule(p.Name, env); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// overrideEnvSchedule: POST /api/projects/{project}/environments/{env}/schedule/override
// {"action": "pause"|"resume"} (a deployer): the action for every app of
// the environment now, in force until the schedule's next entry.
func (s *Server) overrideEnvSchedule(w http.ResponseWriter, r *http.Request) {
	p, env, ok := s.envScheduleTarget(w, r)
	if !ok {
		return
	}
	var body struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.Action != app.EnvPause && body.Action != app.EnvResume {
		httpErr(w, 422, errors.New(`action: "pause" or "resume"`))
		return
	}
	if p.ProtectionOf(env) != nil {
		httpErr(w, 422, fmt.Errorf("environment %s is protected", env))
		return
	}
	envScheduleMu.Lock()
	defer envScheduleMu.Unlock()
	rec, err := s.store.GetEnvSchedule(p.Name, env)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, fmt.Errorf("environment %s/%s has no schedule", p.Name, env))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	advance(rec, now) // the entry in force goes into the history first
	setEnvState(rec, &store.EnvScheduleState{Action: body.Action, Since: now, Applied: now, Override: true, By: who(r).Name})
	if err := s.store.PutEnvSchedule(rec); err != nil {
		httpErr(w, 409, fmt.Errorf("changed meanwhile, try again: %w", err))
		return
	}
	apps, err := s.envApps()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.runEnvSchedule(rec, apps[p.Name+"/"+env], who(r).Name, now); err != nil {
		slog.Warn("env schedule override", "project", p.Name, "environment", env, "err", err)
	}
	if apps, err = s.envApps(); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, viewEnvSchedule(rec, p, apps[p.Name+"/"+env], now))
}

// deleteEnvSchedules removes the schedules of a project (env "" all) or
// of one environment.
func (s *Server) deleteEnvSchedules(project, env string) {
	recs, err := s.store.ListEnvSchedules(project)
	if err != nil {
		return
	}
	for _, rec := range recs {
		if env == "" || rec.Environment == env {
			if err := s.store.DeleteEnvSchedule(rec.Project, rec.Environment); err != nil {
				slog.Warn("env schedule: delete", "project", rec.Project, "environment", rec.Environment, "err", err)
			}
		}
	}
}

// envScheduleEvents: env_paused and env_resumed when an entry (or an
// override) was applied.
func (s *Server) envScheduleEvents(from time.Time) []event {
	recs, err := s.store.ListEnvSchedules("")
	if err != nil {
		return nil
	}
	var out []event
	for _, rec := range recs {
		out = append(out, envStateEvents(rec, from)...)
	}
	return out
}

func envStateEvents(rec *store.EnvScheduleRec, from time.Time) []event {
	name := rec.Project + "/" + rec.Environment
	var out []event
	add := func(st *store.EnvScheduleState) {
		if st.Applied.Before(from) {
			return
		}
		verb, ev := "paused", "env_paused"
		if st.Action == app.EnvResume {
			verb, ev = "resumed", "env_resumed"
		}
		d := fmt.Sprintf("environment %s %s by its schedule (%s)", name, verb, st.Cron)
		if st.Override {
			d = fmt.Sprintf("environment %s %s%s until the schedule's next entry", name, verb, byWhom(st.By))
		}
		out = append(out, event{Key: fmt.Sprintf("envsched/%s/%s/%d", name, st.Action, st.Since.UnixNano()), Event: ev, Name: name,
			Project: rec.Project, Detail: d, Time: st.Applied})
	}
	if rec.State != nil {
		add(rec.State)
	}
	for i := range rec.History {
		add(&rec.History[i])
	}
	return out
}
