package server

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"sort"
	"time"

	"github.com/hashicorp/cronexpr"
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Cron entries of an app are periodic batch jobs (render.CronJob). A job can
// read only its own variables, so each cron job gets a copy of the app's env
// (nomad/jobs/<cron job>) and of its link passwords (…/<cron job>/cron).

// syncCron writes the cron jobs' variables, registers them with the app's
// current image and removes the entries old had and a has not. An app
// without an image yet (the first build of a git app) gets its cron jobs
// when the build deploys (registerCron).
func (s *Server) syncCron(a, old *app.App, linkPw map[string]string) error {
	if err := s.resolveEnv(a); err != nil {
		return err
	}
	if a.Resolved != nil && len(a.Resolved.Passwords) > 0 {
		linkPw = maps.Clone(linkPw)
		if linkPw == nil {
			linkPw = map[string]string{}
		}
		maps.Copy(linkPw, a.Resolved.Passwords)
	}
	for _, c := range a.Cron {
		id := app.CronJobID(a.ID, c.Name)
		if err := s.store.PutVar("default", store.EnvPath(id), a.RunEnv()); err != nil {
			return err
		}
		if err := s.store.PutVar("default", render.LinkPath(id, render.CronGroup), appAddrItems(a, linkPw)); err != nil {
			return err
		}
	}
	if old != nil {
		for _, c := range old.Cron {
			if !a.HasCron(c.Name) {
				if err := s.removeCron(app.CronJobID(a.ID, c.Name)); err != nil {
					return err
				}
				s.store.DeleteCronRuns(a.ID, c.Name)
			}
		}
	}
	return s.registerCron(a)
}

// registerCron (re-)registers every cron job of a, e.g. after a new image.
func (s *Server) registerCron(a *app.App) error {
	if a.Image == "" {
		return nil
	}
	if err := s.resolveEnv(a); err != nil {
		return err
	}
	if err := s.setShellEntrypoint(a); err != nil {
		return err
	}
	if err := s.setLinkPorts(a); err != nil {
		return err
	}
	s.setImageArchs(a)
	for _, c := range a.Cron {
		job := render.CronJob(a, c)
		// Nomad does not turn a periodic job into a parameterized one or
		// back (a schedule added to or removed from a chained entry).
		if old, _, err := s.nomad.Jobs().Info(*job.ID, nil); err == nil && old != nil &&
			(old.ParameterizedJob != nil) != (job.ParameterizedJob != nil) {
			if err := s.purgeJob(*job.ID, nil); err != nil {
				return fmt.Errorf("cron %s: %w", c.Name, err)
			}
		}
		if _, _, err := s.nomad.Jobs().Register(job, nil); err != nil {
			return fmt.Errorf("cron %s: %w", c.Name, err)
		}
		s.noteJob(defaultNS, *job.ID, "cron", a.ID)
	}
	return nil
}

// removeCron deregisters a cron job (runs in progress are stopped) and
// deletes its variables.
func (s *Server) removeCron(id string) error {
	if err := s.purgeWithRuns(id, nil); err != nil {
		return err
	}
	if err := s.store.PutVar("default", render.LinkPath(id, render.CronGroup), nil); err != nil {
		return err
	}
	if err := s.store.PutVar("default", render.PullAuthPath(id, render.CronGroup), nil); err != nil {
		return err
	}
	return s.store.PutVar("default", store.EnvPath(id), nil)
}

// jobsWithMeta lists jobs (with an ID prefix) including their meta, which
// Nomad's job list leaves out unless asked.
func (s *Server) jobsWithMeta(prefix string, q *api.QueryOptions) ([]*api.JobListStub, error) {
	qo := api.QueryOptions{}
	if q != nil {
		qo = *q
	}
	qo.Prefix = prefix
	stubs, _, err := s.nomad.Jobs().ListOptions(&api.JobListOptions{Fields: &api.JobListFields{Meta: true}}, &qo)
	return stubs, err
}

// removeAllCron removes every cron job of an app, also ones its record no
// longer names (a record lost or edited by hand).
func (s *Server) removeAllCron(appID string) error {
	stubs, err := s.jobsWithMeta(app.CronJobID(appID, ""), nil)
	if err != nil {
		return err
	}
	for _, j := range stubs {
		// The prefix also matches runs (child jobs) and, for an app from
		// before projects, other apps' jobs: the meta says whose it is.
		if j.ParentID != "" || j.Meta["flotila"] != "cron" || j.Meta["flotila.app"] != appID {
			continue
		}
		if err := s.removeCron(j.ID); err != nil {
			return err
		}
		s.store.DeleteCronRuns(appID, j.Meta["flotila.cron"])
	}
	return nil
}

type cronView struct {
	app.Cron
	Job  string    `json:"job"`
	Next time.Time `json:"next,omitzero"`
	// Runs: the newest first, live from Nomad (which keeps finished runs
	// for a few hours) and from the recorded history (cronruns.go).
	Runs []store.CronRun `json:"runs"`
}

// listCron: the app's cron entries with their next run and recent runs.
func (s *Server) listCron(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []cronView{}
	for _, c := range a.Cron {
		id := app.CronJobID(a.ID, c.Name)
		v := cronView{Cron: c, Job: id}
		if !c.Suspended {
			v.Next = nextRun(c, time.Now())
		}
		live, err := s.cronRuns(id, 10, false)
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		h, _ := s.store.CronRuns(a.ID, c.Name) // best effort: the live runs alone
		v.Runs = mergeCronRuns(live, h, time.Now())
		if len(v.Runs) > 10 {
			v.Runs = v.Runs[:10]
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

func nextRun(c app.Cron, now time.Time) time.Time {
	e, err := cronexpr.Parse(c.Schedule)
	if err != nil {
		return time.Time{}
	}
	loc := time.UTC
	if c.TimeZone != "" {
		if l, err := time.LoadLocation(c.TimeZone); err == nil {
			loc = l
		}
	}
	return e.Next(now.In(loc)).UTC()
}

// cronRuns lists the newest runs of a cron job that Nomad still knows.
// withLog: finished runs get the last lines of their output (the loop
// that records them).
func (s *Server) cronRuns(id string, n int, withLog bool) ([]store.CronRun, error) {
	// periodic launches and dispatches (an entry without a schedule)
	stubs, _, err := s.nomad.Jobs().PrefixList(id + "/")
	if err != nil {
		return nil, err
	}
	sort.Slice(stubs, func(i, j int) bool { return stubs[i].SubmitTime > stubs[j].SubmitTime })
	runs := []store.CronRun{}
	for _, j := range stubs {
		if j.ParentID != id {
			continue
		}
		if len(runs) == n {
			break
		}
		run, err := s.childRun(j, withLog)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// childRun is the state of one run (a child job of a cron job).
func (s *Server) childRun(j *api.JobListStub, withLog bool) (store.CronRun, error) {
	run := store.CronRun{ID: j.ID, Started: time.Unix(0, j.SubmitTime).UTC(), Status: "pending"}
	allocs, _, err := s.nomad.Jobs().Allocations(j.ID, true, store.Stale)
	if err != nil {
		return run, err
	}
	if len(allocs) == 0 {
		if j.Status == "dead" {
			run.Status, run.Error = "failed", "not placed"
		}
		return run, nil
	}
	sort.Slice(allocs, func(a, b int) bool { return allocs[a].CreateTime > allocs[b].CreateTime })
	al := allocs[0]
	run.Alloc = al.ID
	switch al.ClientStatus {
	case "running":
		run.Status = "running"
	case "complete":
		run.Status = "succeeded"
	case "failed":
		run.Status = "failed"
	case "lost":
		run.Status = "lost"
	}
	if ts := al.TaskStates["app"]; ts != nil {
		if !ts.FinishedAt.IsZero() {
			run.Finished = ts.FinishedAt.UTC()
		}
		if run.Status == "failed" {
			run.Error = taskError(ts)
		}
		if run.Final() {
			run.ExitCode = exitCode(ts)
		}
	}
	if withLog && run.Final() {
		if full, _, err := s.nomad.Allocations().Info(al.ID, store.Stale); err == nil {
			run.Log = s.runLogTail(full, "app", 10, 2048)
		}
	}
	return run, nil
}

// exitCode is the code of the task's last exit (nil: it never ran).
func exitCode(ts *api.TaskState) *int {
	for i := len(ts.Events) - 1; i >= 0; i-- {
		if e := ts.Events[i]; e.Type == api.TaskTerminated {
			c := e.ExitCode
			return &c
		}
	}
	return nil
}

// taskError is the last event of a failed task that says why.
func taskError(ts *api.TaskState) string {
	// The exit first: what follows it ("Policy allows no restarts") says
	// only that Nomad left it at that.
	if c := exitCode(ts); c != nil && *c != 0 {
		return fmt.Sprintf("exit code %d", *c)
	}
	for i := len(ts.Events) - 1; i >= 0; i-- {
		if e := ts.Events[i]; e.DisplayMessage != "" && e.FailsTask {
			return e.DisplayMessage
		}
	}
	return ""
}

// runCron starts a run now, outside the schedule.
func (s *Server) runCron(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	c := a.CronEntry(r.PathValue("cron"))
	switch {
	case c == nil:
		httpErr(w, 404, errors.New("no such cron entry"))
		return
	case c.Suspended:
		httpErr(w, 409, errors.New("this cron entry is suspended"))
		return
	case a.Image == "":
		httpErr(w, 409, errors.New("the app has no image yet (its first build has not finished)"))
		return
	}
	id := app.CronJobID(a.ID, c.Name)
	eval, _, err := s.startCronRun(c, id, nil)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("cron run", "app", a.ID, "cron", c.Name, "by", who(r).Name)
	writeJSON(w, map[string]string{"eval_id": eval})
}
