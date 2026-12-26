package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// Pausing an app (app/pause.go). POST /api/apps/{name}/pause records the
// pause in the app's record (App.Paused, with each service's count at that
// moment in PausedCounts) and redeploys: the job renders every service
// with no instance and the autoscaler off, so the job, its volumes, links
// and backups stay. The app's domains go into the edge's SLEEPING list
// like a sleeping service's, and the control plane's /wake/_domain/ page
// answers them with a maintenance page instead of waking anything. The
// sleep and schedule loops leave a paused app alone, and service_down and
// crash_loop do not watch it. POST .../resume clears the pause, applies the
// schedule entry in force and deploys with the recorded counts (an
// autoscaled service starts at the count it had).

var (
	errPaused    = errors.New("the app is paused")
	errNotPaused = errors.New("the app is not paused")
)

type pauseRequest struct {
	// SuspendCron also suspends the app's cron entries until the resume.
	SuspendCron bool `json:"suspend_cron"`
}

// pauseApp: POST /api/apps/{name}/pause {"suspend_cron": true}.
func (s *Server) pauseApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	var req pauseRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	rec, err := s.pause(a.ID, who(r).Name, req.SuspendCron, time.Now().UTC())
	switch {
	case errors.Is(err, errPaused):
		httpErr(w, 409, err)
		return
	case err != nil:
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"app": rec.ID, "paused": rec.Paused, "paused_counts": rec.PausedCounts, "etag": s.setETag(w, "app", rec.ID, nil)})
}

// resumeApp: POST /api/apps/{name}/resume.
func (s *Server) resumeApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	rec, err := s.resume(a.ID, who(r).Name, time.Now().UTC())
	var qe quotaErr
	switch {
	case errors.Is(err, errNotPaused):
		httpErr(w, 409, err)
		return
	case errors.As(err, &qe):
		httpErr(w, 422, qe.error)
		return
	case err != nil:
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"app": rec.ID, "resumed": rec.Resumed, "counts": rec.ResumeCounts, "etag": s.setETag(w, "app", rec.ID, nil)})
}

// quotaErr marks a refusal by the project's quota.
type quotaErr struct{ error }

// pause pauses an app (under the lock sleeps, wakes and schedules take).
func (s *Server) pause(id, by string, suspendCron bool, now time.Time) (*app.App, error) {
	return s.pauseAs(id, by, "", suspendCron, now)
}

// pauseAs pauses an app and records the pause's origin ("" by hand,
// app.PauseOriginSchedule by the environment's schedule,
// app.PauseOriginArchive by archiving the project).
func (s *Server) pauseAs(id, by, origin string, suspendCron bool, now time.Time) (*app.App, error) {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	a, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	if a.IsPaused() {
		return nil, errPaused
	}
	live := map[string]int{} // autoscaled services: the job's count
	if job, _, err := s.nomad.Jobs().Info(a.ID, nil); err == nil {
		for _, tg := range job.TaskGroups {
			if tg.Scaling != nil && tg.Name != nil && tg.Count != nil {
				live[*tg.Name] = *tg.Count
			}
		}
	}
	a.PausedCounts = map[string]int{}
	for i := range a.Services {
		a.PausedCounts[a.Services[i].Name] = desiredCount(a, &a.Services[i], live)
	}
	a.Paused = &app.Pause{At: now, By: by, Origin: origin}
	if suspendCron {
		a.Paused.Cron = a.SuspendCronForPause()
	}
	// The edge first, so its domains keep a site once the instances stop.
	if err := s.setSleepEdge(func(m map[string]string) {
		for _, sv := range a.Services {
			for _, d := range pausedDomains(&sv) {
				m[d] = a.ID + "/" + sv.Name
			}
		}
	}); err != nil {
		return nil, err
	}
	if err := s.store.Put(a); err != nil {
		return nil, err
	}
	if _, err := s.deployApp(a); err != nil {
		return nil, err
	}
	if len(a.Paused.Cron) > 0 {
		if err := s.registerCron(a); err != nil {
			return nil, fmt.Errorf("cron: %w", err)
		}
	}
	slog.Info("app paused", "app", a.ID, "by", by)
	return a, nil
}

// resume gives a paused app its instances back.
func (s *Server) resume(id, by string, now time.Time) (*app.App, error) {
	return s.resumeAs(id, by, "", now)
}

// errPausedByHand: a scheduled resume finds a pause someone made by hand.
var errPausedByHand = errors.New("the app was paused by hand")

// resumeAs resumes an app; with an origin (app.PauseOriginSchedule,
// app.PauseOriginArchive) only a pause of that origin (errPausedByHand
// otherwise).
func (s *Server) resumeAs(id, by, origin string, now time.Time) (*app.App, error) {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	a, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	if !a.IsPaused() {
		return nil, errNotPaused
	}
	if origin != "" && a.Paused.Origin != origin {
		return nil, errPausedByHand // a scheduled (or archive's) resume ends only its own pauses
	}
	old := *a
	p := a.Paused
	a.ResumeCounts = a.PausedCounts
	a.Paused, a.PausedCounts = nil, nil
	a.Resumed = &app.Pause{At: now, By: by, PausedAt: p.At, Origin: origin}
	if err := s.appQuota(a, &old); err != nil {
		return nil, quotaErr{err}
	}
	cron := a.ResumeCron(p.Cron)
	a.ApplySchedule(now) // the entry in force now
	if err := s.store.Put(a); err != nil {
		return nil, err
	}
	if _, err := s.deployApp(a); err != nil {
		return nil, err
	}
	if cron {
		if err := s.registerCron(a); err != nil {
			return nil, fmt.Errorf("cron: %w", err)
		}
	}
	// Its domains stay on the edge's list (sleepGrace) until the
	// instances register.
	if err := s.syncSleepEdge(now); err != nil {
		slog.Warn("resume: edge", "app", a.ID, "err", err)
	}
	slog.Info("app resumed", "app", a.ID, "by", by)
	return a, nil
}

// pausedDomains are the domains of a service the edge answers while its
// app is paused (TCP and UDP services have no page).
func pausedDomains(sv *app.Service) []string {
	if sv.Port == 0 || sv.Layer4() {
		return nil
	}
	return sv.Domains
}

// recentlyResumed: the app's pause ended less than sleepGrace ago.
func recentlyResumed(a *app.App, now time.Time) bool {
	return a.Resumed != nil && now.Sub(a.Resumed.At) < sleepGrace
}

// pausedPage is the page a paused app's domain gets (the service's
// maintenance message when it has one).
func pausedPage(w http.ResponseWriter, a *app.App, svc, host string) {
	msg := html.EscapeString(host) + " is paused. Please try again later."
	if sv := a.Service(svc); sv != nil && sv.Maintenance != nil && sv.Maintenance.Message != "" {
		msg = app.PageHTML(sv.Maintenance.Message)
	}
	simplePageHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", "300")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprintf(w, pausedPageHTML, msg)
}

const pausedPageHTML = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Down for maintenance</title>
<style>body{font-family:system-ui,sans-serif;margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#f6f7f9;color:#1f2328}main{max-width:32rem;padding:2rem;text-align:center}h1{font-size:1.4rem;margin:0 0 .75rem}p{line-height:1.5;margin:0;color:#57606a}@media (prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}p{color:#9198a1}}</style>
<main><h1>Down for maintenance</h1><p>%s</p></main></html>`

// pauseEvents are the pauses and resumes since from (notifications and
// the event log).
func (s *Server) pauseEvents(from time.Time) []event {
	names, err := s.store.List()
	if err != nil {
		return nil
	}
	var out []event
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil {
			continue
		}
		out = append(out, appPauseEvents(a, from)...)
	}
	return out
}

func appPauseEvents(a *app.App, from time.Time) []event {
	var out []event
	paused := func(at time.Time, by string) {
		if !at.Before(from) {
			out = append(out, event{Key: fmt.Sprintf("pause/%s/%d", a.ID, at.UnixNano()), Event: "app_paused", Name: a.ID, Project: a.Project,
				Detail: "paused" + byWhom(by) + "; its services run no instance", Time: at})
		}
	}
	// An archive's pauses and resumes: one project_archived or
	// project_unarchived instead (archive.go).
	if p := a.Paused; p != nil && p.Origin != app.PauseOriginArchive {
		paused(p.At, p.By)
	}
	if r := a.Resumed; r != nil && r.Origin != app.PauseOriginArchive {
		if !r.PausedAt.IsZero() {
			paused(r.PausedAt, "") // a pause that ended before the loop saw it
		}
		if !r.At.Before(from) {
			out = append(out, event{Key: fmt.Sprintf("resume/%s/%d", a.ID, r.At.UnixNano()), Event: "app_resumed", Name: a.ID, Project: a.Project,
				Detail: "resumed" + byWhom(r.By), Time: r.At})
		}
	}
	return out
}

func byWhom(by string) string {
	if by == "" {
		return ""
	}
	return " by " + by
}
