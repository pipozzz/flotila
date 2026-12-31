package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// replicaID names this process in rollout leases.
var replicaID = func() string {
	h, _ := os.Hostname()
	b := make([]byte, 3)
	rand.Read(b)
	return h + "-" + hex.EncodeToString(b)
}()

const (
	rolloutLease       = 30 * time.Second
	rolloutStepTimeout = 30 * time.Minute // backup or deployment of one app
)

type rolloutBody struct {
	Selector   store.Selector `json:"selector"`
	Patch      map[string]any `json:"patch"`
	BatchSize  int            `json:"batch_size"`
	FirstBatch int            `json:"first_batch"`
	Wait       *int           `json:"wait_seconds"`
	Backup     bool           `json:"backup"`
	DryRun     bool           `json:"dry_run"`
	// Reason marks a redeploy the platform starts (a changed env group or
	// referenced value): no labels and an empty patch are fine then.
	Reason string `json:"-"`
	// overrideFreeze: ?override_freeze=true (kept only for an admin of
	// every target's project).
	overrideFreeze bool
}

type targetPreview struct {
	ID    string `json:"id"`
	Batch int    `json:"batch"`
	Error string `json:"error,omitempty"` // the patch would not validate for this app
}

// createRollout selects apps, checks the patch against each and, unless
// dry_run, starts a rollout.
func (s *Server) createRollout(w http.ResponseWriter, r *http.Request) {
	var b rolloutBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	b.overrideFreeze = r.URL.Query().Get("override_freeze") == "true"
	ro, preview, code, err := s.newRollout(who(r), b)
	switch {
	case err != nil && preview != nil:
		w.WriteHeader(code)
		writeJSON(w, map[string]any{"error": err.Error(), "targets": preview})
	case err != nil:
		httpErr(w, code, err)
	case ro == nil:
		writeJSON(w, map[string]any{"targets": preview})
	default:
		writeJSON(w, rolloutView(ro))
	}
}

// newRollout checks a rollout and, unless b.DryRun, starts it as id. With
// a dry run it returns only the preview.
func (s *Server) newRollout(id identity, b rolloutBody) (*store.Rollout, []targetPreview, int, error) {
	if b.Reason == "" && len(b.Selector.Labels) == 0 {
		return nil, nil, 422, errors.New("selector.labels: at least one label (a rollout never targets every app)")
	}
	if err := app.ValidLabels(b.Selector.Labels); err != nil {
		return nil, nil, 422, err
	}
	if b.Reason == "" && len(b.Patch) == 0 {
		return nil, nil, 422, errors.New("patch is empty")
	}
	for _, k := range []string{"id", "name", "project", "environment", "backup"} {
		if _, ok := b.Patch[k]; ok {
			return nil, nil, 422, fmt.Errorf("patch: %s cannot be changed by a rollout", k)
		}
	}
	if b.BatchSize == 0 {
		b.BatchSize = 1
	}
	if b.FirstBatch == 0 {
		b.FirstBatch = 1
	}
	wait := 60
	if b.Wait != nil {
		wait = *b.Wait
	}
	if b.BatchSize < 1 || b.BatchSize > 50 || b.FirstBatch < 1 || b.FirstBatch > 50 || wait < 0 || wait > 86400 {
		return nil, nil, 422, errors.New("batch_size and first_batch: 1-50, wait_seconds: 0-86400")
	}

	// Targets: apps with every label, in the user's projects; non-production
	// environments first, so staging breaks before production does.
	ids, err := s.store.List()
	if err != nil {
		return nil, nil, 500, err
	}
	var apps []*app.App
	for _, aid := range ids {
		a, err := s.store.Get(aid)
		if err != nil || !a.Matches(b.Selector.Labels) || !id.sees(a.Project) ||
			(b.Selector.Project != "" && a.Project != b.Selector.Project) ||
			(b.Selector.Environment != "" && a.Environment != b.Selector.Environment) ||
			(len(b.Selector.Apps) > 0 && !slices.Contains(b.Selector.Apps, a.ID)) {
			continue
		}
		apps = append(apps, a)
	}
	if len(apps) == 0 {
		return nil, nil, 422, errors.New("no app matches the selector")
	}
	sort.SliceStable(apps, func(i, j int) bool {
		pi, pj := apps[i].Environment == "production", apps[j].Environment == "production"
		if pi != pj {
			return !pi
		}
		return apps[i].ID < apps[j].ID
	})
	busy, err := s.appsInRollouts()
	if err != nil {
		return nil, nil, 500, err
	}
	preview := []targetPreview{}
	invalid := 0
	for i, a := range apps {
		batch := 0
		if i >= b.FirstBatch {
			batch = 1 + (i-b.FirstBatch)/b.BatchSize
		}
		tp := targetPreview{ID: a.ID, Batch: batch}
		if rid, ok := busy[a.ID]; ok {
			tp.Error = "in rollout " + rid
		} else if err := checkPatch(a, b.Patch); err != nil {
			tp.Error = err.Error()
		}
		if tp.Error != "" {
			invalid++
		}
		preview = append(preview, tp)
	}
	if b.DryRun {
		return nil, preview, 200, nil
	}
	if invalid > 0 {
		return nil, preview, 422, fmt.Errorf("%d of %d apps cannot take the patch", invalid, len(preview))
	}
	if b.Patch == nil {
		b.Patch = map[string]any{}
	}
	patch, _ := json.Marshal(b.Patch)
	rb := make([]byte, 3)
	rand.Read(rb)
	ro := &store.Rollout{
		ID: time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(rb), Created: time.Now().UTC(),
		CreatedBy: id.Name, Projects: id.projectsAllowing(auth.Deployer), Status: "running", Selector: b.Selector, Patch: patch,
		BatchSize: b.BatchSize, First: b.FirstBatch, Wait: wait, Backup: b.Backup, Reason: b.Reason,
	}
	ro.OverrideFreeze = b.overrideFreeze
	for _, t := range preview {
		ro.Targets = append(ro.Targets, store.Target{ID: t.ID, Batch: t.Batch, Status: "pending"})
	}
	for _, a := range apps {
		if !id.roleIn(a.Project).Allows(auth.Admin) {
			ro.OverrideFreeze = false
		}
	}
	if err := s.store.PutRollout(ro); err != nil {
		return nil, nil, 500, err
	}
	slog.Info("rollout started", "rollout", ro.ID, "by", id.Name, "apps", len(ro.Targets))
	go s.rolloutsOnce()
	return ro, preview, 200, nil
}

// checkPatch validates the app the patch would produce.
func checkPatch(a *app.App, patch map[string]any) error {
	// A rollout changes existing services only: a misspelt name would
	// otherwise add (or fail to remove) a service in every app.
	if svcs, ok := patch["services"].(map[string]any); ok {
		for name := range svcs {
			if a.Service(name) == nil {
				return fmt.Errorf("the app has no service %q", name)
			}
		}
	}
	body, err := mergedApp(a, patch)
	if err != nil {
		return err
	}
	var n app.App
	if err := json.Unmarshal(body, &n); err != nil {
		return err
	}
	for _, sv := range n.Services {
		if sv.Count < 0 {
			return fmt.Errorf("service %s: count must be 0-100", sv.Name)
		}
	}
	n.Normalize()
	n.Defaults()
	return n.Validate()
}

// appsInRollouts maps apps to the unfinished rollout they are in.
func (s *Server) appsInRollouts() (map[string]string, error) {
	ros, err := s.store.ListRollouts()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, ro := range ros {
		if ro.Done() {
			continue
		}
		for _, t := range ro.Targets {
			out[t.ID] = ro.ID
		}
	}
	return out, nil
}

// rolloutView hides what the API must not return: env values in the patch
// and the saved previous values.
func rolloutView(ro *store.Rollout) *store.Rollout {
	v := *ro
	var p map[string]any
	if json.Unmarshal(ro.Patch, &p) == nil {
		if env, ok := p["env"].(map[string]any); ok {
			for k, val := range env {
				if val != nil {
					env[k] = "***"
				}
			}
		}
		v.Patch, _ = json.Marshal(p)
	}
	v.Targets = slices.Clone(ro.Targets)
	for i := range v.Targets {
		v.Targets[i].Previous = nil
	}
	v.Owner, v.LeaseUntil = "", time.Time{}
	return &v
}

// seesRollout: a project-limited user sees rollouts of their projects only.
func seesRollout(id identity, ro *store.Rollout) bool {
	if id.everywhere() {
		return true
	}
	for _, t := range ro.Targets {
		if p, _, _ := strings.Cut(t.ID, app.Sep); !strings.Contains(t.ID, app.Sep) || !id.sees(p) {
			return false
		}
	}
	return true
}

func (s *Server) listRollouts(w http.ResponseWriter, r *http.Request) {
	ros, err := s.store.ListRollouts()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []*store.Rollout{}
	for _, ro := range ros {
		if seesRollout(who(r), ro) {
			out = append(out, rolloutView(ro))
		}
	}
	writeJSON(w, out)
}

func (s *Server) getRollout(w http.ResponseWriter, r *http.Request) {
	ro, err := s.store.GetRollout(r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && !seesRollout(who(r), ro)) {
		httpErr(w, 404, store.ErrNotFound)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, rolloutView(ro))
}

// controlRollout pauses, resumes or aborts. Retries the check-and-set
// write when the executor wrote in between.
func (s *Server) controlRollout(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	from, to := map[string][]string{"pause": {"running"}, "resume": {"paused"}, "abort": {"running", "paused"}}[action],
		map[string]string{"pause": "paused", "resume": "running", "abort": "aborted"}[action]
	if to == "" {
		httpErr(w, 404, fmt.Errorf("unknown action %q", action))
		return
	}
	for range 10 {
		ro, err := s.store.GetRollout(r.PathValue("id"))
		if errors.Is(err, store.ErrNotFound) || (err == nil && !seesRollout(who(r), ro)) {
			httpErr(w, 404, store.ErrNotFound)
			return
		} else if err != nil {
			httpErr(w, 500, err)
			return
		}
		if !slices.Contains(from, ro.Status) {
			httpErr(w, 409, fmt.Errorf("rollout is %s", ro.Status))
			return
		}
		ro.Status = to
		ro.Message = fmt.Sprintf("%s by %s", map[string]string{"pause": "paused", "resume": "resumed", "abort": "aborted"}[action], who(r).Name)
		if err := s.store.PutRollout(ro); err == nil {
			slog.Info("rollout "+action, "rollout", ro.ID, "by", who(r).Name)
			if to == "running" {
				go s.rolloutsOnce()
			}
			writeJSON(w, rolloutView(ro))
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	httpErr(w, 409, errors.New("rollout keeps changing; try again"))
}

// Rollouts runs on every replica; a lease in the rollout record lets one
// replica at a time act on a rollout.
func (s *Server) Rollouts(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("rollouts", func() { s.rolloutsOnce() })
		}
	}
}

func (s *Server) rolloutsOnce() {
	if s.writable() != nil {
		return
	}
	ros, err := s.store.ListRollouts()
	if err != nil {
		slog.Warn("rollouts: list", "err", err)
		return
	}
	now := time.Now().UTC()
	for _, ro := range ros {
		if ro.Done() && now.Sub(ro.Updated) > 30*24*time.Hour {
			s.store.DeleteRollout(ro.ID) // history: 30 days
			continue
		}
		if ro.Status != "running" || (ro.Owner != replicaID && now.Before(ro.LeaseUntil)) {
			continue
		}
		ro.Owner, ro.LeaseUntil = replicaID, now.Add(rolloutLease)
		if err := s.store.PutRollout(ro); err != nil {
			continue // another replica took it, or a user changed it
		}
		s.stepRollout(ro)
		ro.LeaseUntil = time.Time{}
		if err := s.store.PutRollout(ro); err != nil {
			slog.Info("rollouts: state not written (changed meanwhile); the step is repeated", "rollout", ro.ID, "err", err)
		}
	}
}

// stepRollout advances the current batch as far as it can without waiting.
// Every action is safe to repeat: a step whose state write is lost runs again.
func (s *Server) stepRollout(ro *store.Rollout) {
	now := time.Now().UTC()
	batch := -1
	for _, t := range ro.Targets {
		if t.Status == "pending" || t.Status == "backing_up" || t.Status == "deploying" {
			if batch == -1 || t.Batch < batch {
				batch = t.Batch
			}
		}
	}
	if batch == -1 {
		ro.Status, ro.Message = "succeeded", fmt.Sprintf("%d apps", len(ro.Targets))
		slog.Info("rollout succeeded", "rollout", ro.ID)
		return
	}
	started := false
	for _, t := range ro.Targets {
		if t.Batch == batch && t.Status != "pending" {
			started = true
		}
	}
	if !started && now.Before(ro.NextBatchAt) {
		return // waiting between batches
	}
	if !started {
		for _, t := range ro.Targets {
			if p, _, _ := splitID(t.ID); t.Batch == batch && s.lockedFor(p) != "" {
				ro.Message = "batch " + s.lockedFor(p) // starts when it is lifted
				return
			}
		}
		if msg := s.rolloutFrozen(ro, batch); msg != "" {
			ro.Message = msg // starts when the deploy freeze ends
			return
		}
	}
	var patch map[string]any
	json.Unmarshal(ro.Patch, &patch)
	r := s.rolloutRequest(ro)
	for i := range ro.Targets {
		t := &ro.Targets[i]
		if t.Batch != batch {
			continue
		}
		switch t.Status {
		case "pending":
			t.Started = now
			if ro.Backup {
				parents, err := s.forceBackups(t.ID)
				if err != nil {
					s.failTarget(r, ro, t, "backup: "+err.Error())
					return
				}
				if len(parents) > 0 {
					t.Status, t.Backups = "backing_up", parents
					continue
				}
			}
			s.applyTarget(r, ro, t, patch)
		case "backing_up":
			done, err := s.backupsDone(t)
			switch {
			case err != nil:
				s.failTarget(r, ro, t, err.Error())
				return
			case done:
				s.applyTarget(r, ro, t, patch)
			case now.Sub(t.Started) > rolloutStepTimeout:
				s.failTarget(r, ro, t, "backup did not finish in time")
				return
			}
		case "releasing":
			a, err := s.store.Get(t.ID)
			if err != nil {
				slog.Warn("rollout: app", "app", t.ID, "err", err)
				break
			}
			v, err := s.release(a)
			switch {
			case err != nil:
				slog.Warn("rollout: release", "app", t.ID, "err", err)
			case !a.NeedsRelease():
				if after := s.jobVersion(t.ID); after > t.Version {
					t.Status, t.Version = "deploying", after
				}
			case v.Image == a.Image && v.Status == "failed":
				s.failTarget(r, ro, t, "release failed: "+v.Error)
				return
			case now.Sub(t.Started) > rolloutStepTimeout:
				s.failTarget(r, ro, t, "release did not finish in time")
				return
			}
		case "deploying":
			// The deployment of exactly our version: a failed one is followed by
			// Nomad's auto-revert, which deploys a newer version of the old spec.
			deps, _, err := s.nomad.Jobs().Deployments(t.ID, false, nil)
			var ours, newest *api.Deployment
			for _, d := range deps {
				if d.JobVersion == t.Version {
					ours = d
				}
				if newest == nil || d.JobVersion > newest.JobVersion {
					newest = d
				}
			}
			switch {
			case err != nil:
				slog.Warn("rollout: deployments", "app", t.ID, "err", err)
			case ours != nil && ours.Status == "successful":
				// An app that verifies its deploys is healthy once its
				// checks passed; a failed verification already rolled
				// the app back (or only notifies), so the rollout stops
				// without putting values back itself.
				switch v := s.verifyState(t.ID, t.Version); v.Status {
				case "waiting", "verifying":
					break
				case "failed", "rolled_back":
					t.Previous = nil
					s.failTarget(r, ro, t, "verification "+v.Status+": "+v.Reason)
					return
				default:
					t.Status, t.Finished = "healthy", now
				}
			case ours != nil && (ours.Status == "failed" || ours.Status == "cancelled"):
				s.failTarget(r, ro, t, "deployment "+ours.Status+": "+deployEnd(ours.StatusDescription))
				return
			case ours == nil && newest != nil && newest.JobVersion > t.Version && newest.Status == "successful":
				// Someone deployed the app again meanwhile; this change is in it.
				t.Status, t.Finished, t.Error = "healthy", now, fmt.Sprintf("superseded by version %d", newest.JobVersion)
			case now.Sub(t.Started) > rolloutStepTimeout:
				s.failTarget(r, ro, t, "deployment did not finish in time")
				return
			}
		}
		if t.Status == "failed" {
			return
		}
	}
	for _, t := range ro.Targets {
		if t.Batch == batch && t.Status != "healthy" && t.Status != "unchanged" {
			return
		}
	}
	ro.NextBatchAt = now.Add(time.Duration(ro.Wait) * time.Second)
	ro.Message = fmt.Sprintf("batch %d done", batch+1)
}

// rolloutRequest carries the identity changes are made as: the creator's
// project scope, named after the rollout in the audit log.
func (s *Server) rolloutRequest(ro *store.Rollout) *http.Request {
	id := worker("rollout:"+ro.ID+" ("+ro.CreatedBy+")", "rollout", ro.Projects)
	return httptest.NewRequest(http.MethodGet, "/", nil).WithContext(context.WithValue(context.Background(), idKey{}, id))
}

func (s *Server) applyTarget(r *http.Request, ro *store.Rollout, t *store.Target, patch map[string]any) {
	a, err := s.store.Get(t.ID)
	if err != nil {
		s.failTarget(r, ro, t, "app: "+err.Error())
		return
	}
	before := s.jobVersion(t.ID)
	if t.Previous == nil {
		if t.Previous, err = previousValues(a, patch); err != nil {
			s.failTarget(r, ro, t, err.Error())
			return
		}
	}
	if s.projectArchived(a.Project) { // read-only (archive.go)
		s.failTarget(r, ro, t, errArchived.Error())
		return
	}
	body, err := mergedApp(a, patch)
	if err != nil {
		s.failTarget(r, ro, t, err.Error())
		return
	}
	var full map[string]any
	json.Unmarshal(body, &full)
	if e := s.internal(r, http.MethodPut, s.putApp, "/api/apps/", t.ID, "", full); e != "" {
		s.failTarget(r, ro, t, e)
		return
	}
	after := s.jobVersion(t.ID)
	if a, err := s.store.Get(t.ID); err == nil && a.NeedsRelease() {
		// The new image runs its release command first; the reconciler
		// deploys it after (or the target fails with the release).
		t.Status, t.Version = "releasing", before
		return
	}
	if after == before {
		t.Status, t.Finished = "unchanged", time.Now().UTC()
		return
	}
	t.Status, t.Version = "deploying", after
	slog.Info("rollout: app changed", "rollout", ro.ID, "app", t.ID, "version", after)
}

func (s *Server) jobVersion(id string) uint64 {
	if j, _, err := s.nomad.Jobs().Info(id, nil); err == nil && j.Version != nil {
		return *j.Version
	}
	return 0
}

// failTarget stops the rollout and puts back the app's previous values
// (Nomad has already reverted a failed deployment's instances; this keeps
// the stored config in line with them).
func (s *Server) failTarget(r *http.Request, ro *store.Rollout, t *store.Target, msg string) {
	t.Status, t.Error, t.Finished = "failed", msg, time.Now().UTC()
	ro.Status, ro.Message = "failed", t.ID+": "+msg
	slog.Warn("rollout failed", "rollout", ro.ID, "app", t.ID, "err", msg)
	if t.Previous == nil {
		return
	}
	var prev map[string]any
	if json.Unmarshal(t.Previous, &prev) != nil {
		return
	}
	a, err := s.store.Get(t.ID)
	if err != nil {
		return
	}
	if s.projectArchived(a.Project) {
		t.Error += "; the previous config was not put back: " + errArchived.Error()
		return
	}
	body, err := mergedApp(a, prev)
	if err != nil {
		return
	}
	var full map[string]any
	json.Unmarshal(body, &full)
	if e := s.internal(r, http.MethodPut, s.putApp, "/api/apps/", t.ID, "", full); e != "" {
		t.Error += "; putting the previous config back failed: " + e
	} else {
		t.Error += " (previous config put back)"
	}
}

// forceBackups starts the backups of the app's linked databases and of the
// app itself; every linked database must have a backup schedule.
func (s *Server) forceBackups(id string) ([]string, error) {
	a, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	var parents []string
	for _, l := range a.Databases {
		d, err := s.store.GetDB(l.DB)
		if err != nil {
			return nil, err
		}
		if d.Backup == nil {
			return nil, fmt.Errorf("database %s has no backup schedule", d.Name)
		}
		parents = append(parents, render.BackupJobID(d.ID))
	}
	if a.Backup != nil {
		parents = append(parents, render.BackupJobID(a.ID))
	}
	for _, p := range parents {
		if _, _, err := s.nomad.Jobs().PeriodicForce(p, &api.WriteOptions{Namespace: render.SystemNamespace}); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	return parents, nil
}

// backupsDone reports whether the backups forced for t all completed.
func (s *Server) backupsDone(t *store.Target) (bool, error) {
	return s.forcedDone(t.Backups, t.Started)
}

// forcedDone reports whether the runs of the periodic backup jobs forced
// at started all completed (an error: one failed).
func (s *Server) forcedDone(parents []string, started time.Time) (bool, error) {
	for _, p := range parents {
		jobs, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: p + "/periodic-"})
		if err != nil {
			return false, err
		}
		var last *api.JobListStub
		for _, j := range jobs {
			if time.Unix(0, j.SubmitTime).After(started.Add(-5*time.Second)) && (last == nil || j.SubmitTime > last.SubmitTime) {
				last = j
			}
		}
		if last == nil || last.Status != "dead" || last.JobSummary == nil {
			return false, nil
		}
		ok, failed := 0, 0
		for _, tg := range last.JobSummary.Summary {
			ok += tg.Complete
			failed += tg.Failed + tg.Lost
		}
		if failed > 0 || ok == 0 {
			return false, fmt.Errorf("backup %s failed; nothing was changed", last.ID)
		}
	}
	return true, nil
}
