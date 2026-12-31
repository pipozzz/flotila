package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// One-off runs (flotila run): a command in an app's image with its env and
// links, as its own batch job (render.RunJob). A non-interactive run is the
// command itself; its output is the job's log. An interactive run keeps
// its task alive until the deadline and the command runs through exec with
// a terminal (GET …/exec?run=<job>); the run is removed when that session
// ends. reconcileRuns stops runs past their deadline and removes finished
// ones after runKeep, with their variables.

// runKeep is how long a finished run (its state and output) is kept.
var runKeep = time.Hour

const (
	// MaxActiveRuns per app at a time.
	MaxActiveRuns     = 5
	runDefaultTimeout = time.Hour
	runMaxTimeout     = 24 * time.Hour
)

// runView is the state of one run.
type runView struct {
	ID          string    `json:"id"`
	Job         string    `json:"job"` // for GET …/logs?run=<job>&alloc= and …/exec?run=<job>
	Command     []string  `json:"command"`
	Interactive bool      `json:"interactive"`
	User        string    `json:"user,omitempty"`
	Image       string    `json:"image"`
	Status      string    `json:"status"` // pending | running | succeeded | failed | stopped
	ExitCode    *int      `json:"exit_code,omitempty"`
	Error       string    `json:"error,omitempty"`
	Alloc       string    `json:"alloc,omitempty"`
	Created     time.Time `json:"created"`
	Started     time.Time `json:"started,omitzero"`
	Finished    time.Time `json:"finished,omitzero"`
	Deadline    time.Time `json:"deadline"`
}

func newRunID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// runJob loads the job of run (a short ID or the job ID) of an app.
func (s *Server) runJob(appID, run string) (*api.Job, error) {
	id := run
	if !strings.HasPrefix(run, appID+app.Sep+"run-") {
		id = app.RunJobID(appID, run)
	}
	j, _, err := s.nomad.Jobs().Info(id, store.Stale)
	if isNotFound(err) || (err == nil && (j.Meta["flotila"] != "run" || j.Meta["flotila.app"] != appID)) {
		return nil, store.ErrNotFound
	}
	return j, err
}

// runState reads a run's state from its job and allocation.
func (s *Server) runState(j *api.Job) runView {
	m := j.Meta
	v := runView{ID: m["flotila.run"], Job: *j.ID, User: m["flotila.user"], Image: m["flotila.image"],
		Interactive: m["flotila.interactive"] == "true", Status: "pending", Command: []string{}}
	json.Unmarshal([]byte(m["flotila.command"]), &v.Command)
	v.Deadline, _ = time.Parse(time.RFC3339, m["flotila.deadline"])
	if j.SubmitTime != nil {
		v.Created = time.Unix(0, *j.SubmitTime).UTC()
	}
	allocs, _, err := s.nomad.Jobs().Allocations(*j.ID, true, store.Stale)
	if err != nil {
		v.Error = err.Error()
		return v
	}
	var al *api.AllocationListStub
	for _, a := range allocs {
		if al == nil || a.CreateTime > al.CreateTime {
			al = a
		}
	}
	stopped := j.Stop != nil && *j.Stop
	if al == nil {
		if stopped {
			v.Status = "stopped"
		}
		return v
	}
	v.Alloc = al.ID
	ts := al.TaskStates["app"]
	if ts != nil && !ts.StartedAt.IsZero() {
		v.Started = ts.StartedAt.UTC()
	}
	if ts != nil && !ts.FinishedAt.IsZero() {
		v.Finished = ts.FinishedAt.UTC()
	}
	switch {
	case al.ClientStatus == "pending":
		v.Status = "pending"
	case al.ClientStatus == "running":
		v.Status = "running"
	case stopped || al.DesiredStatus == "stop" && al.ClientStatus != "complete" && al.ClientStatus != "failed":
		v.Status = "stopped"
	default:
		v.Status = allocTaskStatus(al, "app")
	}
	if ts != nil {
		for _, e := range ts.Events {
			switch {
			case e.Type == api.TaskTerminated:
				code := e.ExitCode
				v.ExitCode = &code
				if v.Status == "failed" {
					v.Error = e.DisplayMessage
				}
			case e.FailsTask && e.DisplayMessage != "" && v.Error == "":
				v.Error = e.DisplayMessage
			}
		}
	}
	if v.Interactive && v.Status == "succeeded" {
		v.Status = "stopped" // its sleep ran out: the deadline
	}
	return v
}

// appRuns lists the runs of an app, newest first.
func (s *Server) appRuns(appID string) ([]*api.Job, error) {
	stubs, _, err := s.nomad.Jobs().PrefixList(appID + app.Sep + "run-")
	if err != nil {
		return nil, err
	}
	var out []*api.Job
	for _, st := range stubs {
		if st.Meta != nil && (st.Meta["flotila"] != "run" || st.Meta["flotila.app"] != appID) {
			continue
		}
		j, _, err := s.nomad.Jobs().Info(st.ID, store.Stale)
		if err != nil || j.Meta["flotila"] != "run" || j.Meta["flotila.app"] != appID {
			continue
		}
		out = append(out, j)
	}
	slices.SortFunc(out, func(a, b *api.Job) int { return int(ptrVal(b.SubmitTime) - ptrVal(a.SubmitTime)) })
	return out, nil
}

func ptrVal(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// listRuns: GET /api/apps/{name}/runs.
func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	jobs, err := s.appRuns(a.ID)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	out := []runView{}
	for _, j := range jobs {
		out = append(out, s.runState(j))
	}
	writeJSON(w, out)
}

// getRun: GET /api/apps/{name}/runs/{run}.
func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	j, err := s.runJob(a.ID, r.PathValue("run"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no such run"))
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, s.runState(j))
}

// startRun: POST /api/apps/{name}/runs {"command": [...], "interactive",
// "timeout_seconds"}.
func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	var in struct {
		Command     []string `json:"command"`
		Interactive bool     `json:"interactive"`
		Timeout     int      `json:"timeout_seconds"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := validRunCommand(in.Command); err != nil {
		httpErr(w, 422, err)
		return
	}
	timeout := runDefaultTimeout
	if in.Timeout != 0 {
		timeout = time.Duration(in.Timeout) * time.Second
		if timeout < time.Minute || timeout > runMaxTimeout {
			httpErr(w, 422, fmt.Errorf("timeout_seconds: 60 to %d", int(runMaxTimeout.Seconds())))
			return
		}
	}
	if a.Image == "" {
		httpErr(w, 409, errors.New("the app has no image yet (its first build has not finished)"))
		return
	}
	jobs, err := s.appRuns(a.ID)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	active := 0
	for _, j := range jobs {
		if st := s.runState(j).Status; st == "pending" || st == "running" {
			active++
		}
	}
	if active >= MaxActiveRuns {
		httpErr(w, 409, fmt.Errorf("%d runs of this app are active; wait or stop one", active))
		return
	}
	if err := s.resolveEnv(a); err != nil {
		httpErr(w, 422, err)
		return
	}
	run := render.Run{ID: newRunID(), Command: in.Command, Interactive: in.Interactive, User: who(r).Name,
		Deadline: time.Now().Add(timeout)}
	id := app.RunJobID(a.ID, run.ID)
	// A job reads only its own variables: copies of the env, of the link
	// passwords (the first service's; every service has the same) and of
	// the pull credentials.
	if err := s.setShellEntrypoint(a, run.Command); err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.store.PutVar("default", store.EnvPath(id), a.RunEnv()); err != nil {
		httpErr(w, 500, err)
		return
	}
	var links map[string]string
	if len(a.Links()) > 0 && len(a.Services) > 0 {
		if links, err = s.store.GetVar("default", render.LinkPath(a.ID, a.Services[0].Name)); err != nil {
			s.removeRunVars(id)
			httpErr(w, 500, err)
			return
		}
	}
	auth, err := s.projectPullItems(a.Project, a.Image, s.modeOnce())
	if err == nil {
		err = s.setLinkPorts(a)
	}
	if err == nil {
		err = s.store.PutVar("default", render.LinkPath(id, render.RunGroup), appAddrItems(a, links))
	}
	if err == nil {
		err = s.store.PutVar("default", render.PullAuthPath(id, render.RunGroup), auth)
	}
	if err != nil {
		s.removeRunVars(id)
		httpErr(w, 500, err)
		return
	}
	s.setImageArchs(a)
	if _, _, err := s.nomad.Jobs().Register(render.RunJob(a, run), nil); err != nil {
		s.removeRunVars(id)
		httpErr(w, 502, err)
		return
	}
	slog.Info("run started", "app", a.ID, "run", run.ID, "user", run.User, "interactive", run.Interactive)
	j, err := s.runJob(a.ID, run.ID)
	if err != nil {
		writeJSON(w, runView{ID: run.ID, Job: id, Command: run.Command, Interactive: run.Interactive, User: run.User,
			Image: a.Image, Status: "pending", Created: time.Now().UTC(), Deadline: run.Deadline.UTC()})
		return
	}
	writeJSON(w, s.runState(j))
}

func validRunCommand(c []string) error {
	if len(c) == 0 || strings.TrimSpace(c[0]) == "" {
		return errors.New("command: at least the program")
	}
	if len(c) > 100 {
		return errors.New("command: at most 100 arguments")
	}
	n := 0
	for _, a := range c {
		n += len(a)
	}
	if n > 16<<10 {
		return errors.New("command: at most 16 KiB")
	}
	return nil
}

// stopRun: DELETE /api/apps/{name}/runs/{run}: stops the run and removes it.
func (s *Server) stopRun(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	j, err := s.runJob(a.ID, r.PathValue("run"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no such run"))
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	if err := s.removeRun(*j.ID); err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// removeRun stops a run and removes its variables, then its job: while the
// job is there, a removal that failed halfway is repeated (reconcileRuns), so
// no env stays behind.
func (s *Server) removeRun(id string) error {
	if _, _, err := s.nomad.Jobs().Deregister(id, false, nil); err != nil && !isNotFound(err) {
		return err
	}
	if err := s.removeRunVars(id); err != nil {
		return err
	}
	return s.purgeJob(id, nil)
}

func (s *Server) removeRunVars(id string) error {
	for _, p := range []string{store.EnvPath(id), render.LinkPath(id, render.RunGroup), render.PullAuthPath(id, render.RunGroup)} {
		if err := s.store.PutVar("default", p, nil); err != nil {
			return err
		}
	}
	return nil
}

// removeRuns removes every run of an app (the app is deleted).
func (s *Server) removeRuns(appID string) error {
	jobs, err := s.appRuns(appID)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if err := s.removeRun(*j.ID); err != nil {
			return err
		}
	}
	return nil
}

// reconcileRuns stops runs past their deadline and removes finished ones
// runKeep after they ended. Every replica may do it: both are idempotent.
func (s *Server) reconcileRuns() {
	if s.writable() != nil {
		return
	}
	// Meta is in the list only when asked for.
	stubs, _, err := s.nomad.Jobs().ListOptions(&api.JobListOptions{Fields: &api.JobListFields{Meta: true}},
		&api.QueryOptions{Filter: `Meta.flotila == "run"`})
	if err != nil {
		slog.Warn("runs: list jobs", "err", err)
		return
	}
	now := time.Now()
	for _, st := range stubs {
		if st.Meta["flotila"] != "run" {
			continue
		}
		deadline, err := time.Parse(time.RFC3339, st.Meta["flotila.deadline"])
		if err != nil {
			continue
		}
		if st.Status != "dead" {
			if now.After(deadline) && !st.Stop {
				slog.Info("run past its deadline: stopping", "job", st.ID)
				s.nomad.Jobs().Deregister(st.ID, false, nil)
			}
			continue
		}
		ended := time.Unix(0, st.SubmitTime)
		if allocs, _, err := s.nomad.Jobs().Allocations(st.ID, true, store.Stale); err == nil {
			for _, al := range allocs {
				if ts := al.TaskStates["app"]; ts != nil && ts.FinishedAt.After(ended) {
					ended = ts.FinishedAt
				}
				if t := time.Unix(0, al.ModifyTime); t.After(ended) {
					ended = t
				}
			}
		}
		if now.Sub(ended) > runKeep {
			if err := s.removeRun(st.ID); err != nil {
				slog.Warn("run cleanup", "job", st.ID, "err", err)
			}
		}
	}
}
