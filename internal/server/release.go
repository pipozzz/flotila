package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// An app's release command runs once for each new image before the image
// is deployed (render.ReleaseJob). deployApp starts it instead of
// registering the app job when the image has not been released yet; the
// reconciler (every replica, idempotent) deploys once the release of the
// current image succeeded, and records the image in app.Released. A failed
// release leaves the running version alone and is reported (release_failed)
// until a new image or a retry.

// releaseView is the state of an app's latest release run.
type releaseView struct {
	Command  []string  `json:"command"`
	Image    string    `json:"image,omitempty"`   // the image being (or last) released
	Released string    `json:"released"`          // the image the command last succeeded for
	Status   string    `json:"status"`            // none | running | succeeded | failed
	Pending  bool      `json:"pending"`           // the current image waits for its release
	Attempt  int       `json:"attempt,omitempty"` // 1, then +1 per retry
	Alloc    string    `json:"alloc,omitempty"`   // for GET …/logs?release=true&alloc=
	Started  time.Time `json:"started,omitzero"`
	Finished time.Time `json:"finished,omitzero"`
	Error    string    `json:"error,omitempty"`
	// Waiting are the linked databases the release waits for (no healthy
	// instance yet): a release started before a new database registers
	// would get empty links and fail.
	Waiting []string `json:"waiting,omitempty"`
}

// startRelease registers the release job for a's image: the same spec
// (a no-op) while that image's release exists, a new attempt on retry.
// While a linked database has no healthy instance (created together with
// the app) it registers nothing: the reconciler starts the release once
// the databases are up.
func (s *Server) startRelease(a *app.App, retry bool) error {
	if w := s.linksWaiting(a); len(w) > 0 {
		slog.Info("release waits for databases", "app", a.ID, "image", a.Image, "databases", w)
		return nil
	}
	if err := s.setShellEntrypoint(a); err != nil {
		return err
	}
	id := app.ReleaseJobID(a.ID)
	attempt := 1
	if cur, _, err := s.nomad.Jobs().Info(id, nil); err == nil && cur.Meta["flotila.image"] == a.Image {
		n, _ := strconv.Atoi(cur.Meta["flotila.attempt"])
		attempt = max(n, 1)
		if retry {
			attempt++
		}
	} else if err != nil && !isNotFound(err) {
		return err
	}
	// A job reads only its own variables: copies of the env and of the
	// link passwords (the first service's; every service has the same).
	if err := s.store.PutVar("default", store.EnvPath(id), a.RunEnv()); err != nil {
		return err
	}
	var links map[string]string
	if len(a.Links()) > 0 && len(a.Services) > 0 {
		var err error
		if links, err = s.store.GetVar("default", render.LinkPath(a.ID, a.Services[0].Name)); err != nil {
			return err
		}
	}
	if err := s.store.PutVar("default", render.LinkPath(id, render.ReleaseGroup), appAddrItems(a, links)); err != nil {
		return err
	}
	if err := s.setLinkPorts(a); err != nil {
		return err
	}
	s.setImageArchs(a)
	if _, _, err := s.nomad.Jobs().Register(render.ReleaseJob(a, strconv.Itoa(attempt)), nil); err != nil {
		return err
	}
	slog.Info("release started", "app", a.ID, "image", a.Image, "attempt", attempt)
	return nil
}

// release reads the state of a's latest release run.
func (s *Server) release(a *app.App) (*releaseView, error) {
	v := &releaseView{Command: a.Release, Released: a.Released, Status: "none", Pending: a.NeedsRelease()}
	if v.Command == nil {
		v.Command = []string{}
	}
	id := app.ReleaseJobID(a.ID)
	job, _, err := s.nomad.Jobs().Info(id, store.Stale)
	if err != nil && !isNotFound(err) {
		return nil, err
	}
	if job == nil || job.Meta["flotila.image"] != a.Image {
		if v.Pending {
			v.Waiting = s.linksWaiting(a)
		}
		if job == nil {
			return v, nil
		}
	}
	v.Image = job.Meta["flotila.image"]
	v.Attempt, _ = strconv.Atoi(job.Meta["flotila.attempt"])
	allocs, _, err := s.nomad.Jobs().Allocations(id, true, store.Stale)
	if err != nil {
		return nil, err
	}
	var latest *api.AllocationListStub
	for _, al := range allocs {
		if job.Version != nil && al.JobVersion == *job.Version && (latest == nil || al.CreateTime > latest.CreateTime) {
			latest = al
		}
	}
	if latest == nil {
		v.Status = "running" // registered, not placed yet
		return v, nil
	}
	v.Status, v.Alloc = allocTaskStatus(latest, "app"), latest.ID
	v.Started = time.Unix(0, latest.CreateTime).UTC()
	if ts := latest.TaskStates["app"]; ts != nil {
		if !ts.FinishedAt.IsZero() {
			v.Finished = ts.FinishedAt.UTC()
		}
		if v.Status == "failed" {
			// The command's exit ("Exit Code: 4"), else why the task failed
			// (an image that cannot be pulled, ...).
			for _, e := range ts.Events {
				if e.Type == api.TaskTerminated {
					v.Error = e.DisplayMessage
				} else if e.FailsTask && e.DisplayMessage != "" && v.Error == "" {
					v.Error = e.DisplayMessage
				}
			}
		}
	}
	return v, nil
}

// reconcileReleases deploys apps whose release for the current image
// succeeded. Replicas doing it at once store and register the same.
func (s *Server) reconcileReleases() {
	if s.writable() != nil {
		return
	}
	names, err := s.store.List()
	if err != nil {
		return
	}
	for _, n := range names {
		a, err := s.store.Get(n)
		if err != nil || !a.NeedsRelease() {
			continue
		}
		v, err := s.release(a)
		if err != nil {
			continue
		}
		if v.Image != a.Image && len(v.Waiting) == 0 {
			// Not started yet (it waited for a database): deployApp
			// resolves the env and starts it.
			if _, err := s.deployApp(a); err != nil {
				slog.Warn("release: start", "app", n, "err", err)
			}
			continue
		}
		if v.Image != a.Image || v.Status != "succeeded" {
			continue
		}
		a.Released = a.Image
		if err := s.store.Put(a); err != nil {
			slog.Warn("release: store", "app", n, "err", err)
			continue
		}
		if _, err := s.deployApp(a); err != nil {
			slog.Warn("release: deploy", "app", n, "err", err)
			continue
		}
		slog.Info("released and deployed", "app", n, "image", a.Image)
	}
}

// linksWaiting lists the app's linked databases whose service has no
// healthy instance yet (the pool group for a pooled link).
func (s *Server) linksWaiting(a *app.App) []string {
	var out []string
	for _, l := range a.Links() {
		group := ""
		if l.Pooled {
			group = render.PoolGroup
		}
		if !slices.Contains(out, l.DB) && !s.dbReady(l.DB, group) {
			out = append(out, l.DB)
		}
	}
	return out
}

// dbReady: a running allocation of the database's job (of the group, if
// given) passed its health check. A job that does not exist is not waited
// for: the release reports what it finds.
func (s *Server) dbReady(id, group string) bool {
	allocs, _, err := s.nomad.Jobs().Allocations(id, false, nil)
	if err != nil {
		return isNotFound(err)
	}
	for _, al := range allocs {
		if (group == "" || al.TaskGroup == group) && al.ClientStatus == api.AllocClientStatusRunning &&
			al.DesiredStatus == api.AllocDesiredStatusRun && al.DeploymentStatus != nil &&
			al.DeploymentStatus.Healthy != nil && *al.DeploymentStatus.Healthy {
			return true
		}
	}
	if len(allocs) == 0 {
		if _, _, err := s.nomad.Jobs().Info(id, nil); isNotFound(err) {
			return true
		}
	}
	return false
}

// removeRelease deletes an app's release job and its variables.
func (s *Server) removeRelease(appID string) error {
	id := app.ReleaseJobID(appID)
	if err := s.purgeJob(id, nil); err != nil {
		return err
	}
	for _, p := range []string{store.EnvPath(id), render.LinkPath(id, render.ReleaseGroup), render.PullAuthPath(id, render.ReleaseGroup)} {
		if err := s.store.PutVar("default", p, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) getRelease(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	v, err := s.release(a)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, v)
}

// retryRelease runs the failed release of the current image again (after
// fixing its env or a database).
func (s *Server) retryRelease(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if len(a.Release) == 0 || a.Image == "" {
		httpErr(w, 409, errors.New("the app has no release command or no image yet"))
		return
	}
	if !a.NeedsRelease() {
		httpErr(w, 409, errors.New("the current image is released; deploy a new one"))
		return
	}
	if v, err := s.release(a); err == nil && v.Image == a.Image && v.Status == "running" {
		httpErr(w, 409, errors.New("the release is running"))
		return
	}
	if wt := s.linksWaiting(a); len(wt) > 0 {
		httpErr(w, 409, fmt.Errorf("the release waits for its databases to be up: %s", strings.Join(wt, ", ")))
		return
	}
	if err := s.startRelease(a, true); err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]string{"app": a.ID, "release": "running"})
}
