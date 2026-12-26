package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/cronexpr"
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Backup repositories: checks and key rotation.
//
// Each configured repository (render.Repos: the cluster's "primary" in
// nomad/jobs of the system namespace, the second one "copy" in
// flotila/backup-copy) gets a periodic job render.RepoCheckJob running
// restic check with --read-data-subset, weekly by default. The loop
// records finished runs in flotila/backup-checks/<repo> (the settings
// live there too); the newest one failed raises backup_check_failed and
// fails the backups health check.
//
// A key rotation (POST .../rotate-key) is a record in
// flotila/backup-keys/<repo> moved on by one replica (lease) step by
// step, each step safe to run again after a crash:
//
//	adding    a one-shot job adds a key for the new password (skipped when
//	          the new password opens the repository already) and prints
//	          both passwords' keys; a failure ends the rotation (failed),
//	          nothing else has changed and POST retries it
//	storing   the new password is written where the jobs read it:
//	          nomad/jobs (every job templates it) or flotila/backup-copy and
//	          the COPY_* keys of the jobs that copy (their jobs registered
//	          again); retried until it succeeds
//	draining  tasks of restic jobs that started before the switch end or
//	          restart (their templates changed); at most repoDrainMax
//	removing  a one-shot job removes the old key with the new password
//	          (skipped when it is gone); retried until it succeeds
//	done      the passwords are dropped from the record
//
// Until removing, both passwords open the repository, so a backup that
// read the old one in any step still works.

const (
	repoCheckSyncEvery = 5 * time.Minute
	repoDrainMax       = 6 * time.Hour
	repoStepTimeout    = 30 * time.Minute // a key job that never finishes is started again
	repoRetryAfter     = 2 * time.Minute  // a failed storing/removing is tried again
)

// repoChecksSynced: when this replica last synced the check jobs.
var repoChecksSynced struct {
	sync.Mutex
	at time.Time
}

// repoConfig is a repository's address and password (repository "":
// not configured).
type repoConfig struct{ repository, password string }

func (s *Server) repoConfig(repo string) (repoConfig, error) {
	switch repo {
	case render.RepoPrimary:
		v, err := s.store.GetVar(render.SystemNamespace, "nomad/jobs")
		return repoConfig{v["RESTIC_REPOSITORY"], v["RESTIC_PASSWORD"]}, err
	case render.RepoCopy:
		v, err := s.store.GetVar("default", backupCopyPath)
		return repoConfig{v["repository"], v["password"]}, err
	}
	return repoConfig{}, fmt.Errorf("unknown repository %q", repo)
}

// checkSettings resolves the stored settings: enabled, schedule, percent.
func checkSettings(c store.RepoCheckSettings) (bool, string, int) {
	sched, pct := c.Schedule, render.DefaultRepoCheckPercent
	if sched == "" {
		sched = render.DefaultRepoCheckSchedule
	}
	if c.ReadDataPercent != nil {
		pct = *c.ReadDataPercent
	}
	return !c.Disabled, sched, pct
}

// syncRepoCheck registers the check job of a configured repository with
// checks on, or removes it.
func (s *Server) syncRepoCheck(repo string) error {
	cfg, err := s.repoConfig(repo)
	if err != nil {
		return err
	}
	rec, err := s.store.GetRepoCheck(repo)
	if err != nil {
		return err
	}
	id := render.RepoCheckJobID(repo)
	on, sched, pct := checkSettings(rec.Settings)
	if cfg.repository == "" || !on {
		if err := s.purgeJob(id, sysW); err != nil {
			return err
		}
		if repo == render.RepoCopy {
			return s.store.PutVar(render.SystemNamespace, store.EnvPath(id), nil)
		}
		return nil
	}
	if repo == render.RepoCopy {
		keys, err := s.copyKeys()
		if err != nil {
			return err
		}
		if cur, err := s.store.GetVar(render.SystemNamespace, store.EnvPath(id)); err != nil {
			return err
		} else if !maps.Equal(cur, keys) {
			if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(id), keys); err != nil {
				return err
			}
		}
	}
	job := render.Stamp(render.RepoCheckJob(repo, sched, pct))
	live, _, err := s.nomad.Jobs().Info(id, sysQ)
	if err == nil && (live.Stop == nil || !*live.Stop) && live.Meta[render.SpecMeta] == job.Meta[render.SpecMeta] {
		return nil
	} else if err != nil && !isNotFound(err) {
		return err
	}
	_, _, err = s.nomad.Jobs().Register(job, sysW)
	return err
}

// syncRepoChecks syncs both repositories' check jobs.
func (s *Server) syncRepoChecks() error {
	var errs []error
	for _, repo := range render.Repos {
		if err := s.syncRepoCheck(repo); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", repo, err))
		}
	}
	return errors.Join(errs...)
}

// BackupRepos is the loop of repository checks and key rotations.
func (s *Server) BackupRepos(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.loopRun("backup-repos", s.backupReposOnce)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) backupReposOnce() {
	if s.writable() != nil {
		return
	}
	repoChecksSynced.Lock()
	due := time.Since(repoChecksSynced.at) >= repoCheckSyncEvery
	if due {
		repoChecksSynced.at = time.Now()
	}
	repoChecksSynced.Unlock()
	if due {
		if err := s.syncRepoChecks(); err != nil {
			slog.Warn("backup repositories: check jobs", "err", err)
		}
	}
	s.reconcileRepoChecks()
	s.repoTestNow()
	now := time.Now()
	if held, err := s.store.TakeBackupReposLease(replicaID, now, now.Add(time.Minute)); err != nil || !held {
		return
	}
	for _, repo := range render.Repos {
		if err := s.advanceRotation(repo); err != nil {
			slog.Warn("backup repositories: key rotation", "repo", repo, "err", err)
		}
	}
}

// reconcileRepoChecks records finished check runs. Replicas racing lose
// the check-and-set and try again on the next tick.
func (s *Server) reconcileRepoChecks() {
	jobs, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: "flotila-repocheck-", AllowStale: true})
	if err != nil {
		return
	}
	for _, repo := range render.Repos {
		parent := render.RepoCheckJobID(repo)
		var kids []*api.JobListStub
		for _, j := range jobs {
			if j.ParentID == parent && j.Status == "dead" {
				kids = append(kids, j)
			}
		}
		if len(kids) == 0 {
			continue
		}
		rec, err := s.store.GetRepoCheck(repo)
		if err != nil {
			continue
		}
		changed := false
		for _, j := range kids {
			if rec.Has(j.ID) {
				continue
			}
			if run, ok := s.repoCheckRun(j); ok {
				rec.Add(run)
				changed = true
			}
		}
		if changed {
			if err := s.store.PutRepoCheck(rec); err != nil {
				slog.Debug("backup repositories: record a check", "repo", repo, "err", err)
			}
		}
	}
}

// repoCheckRun reads a finished check's outcome from its allocation.
func (s *Server) repoCheckRun(j *api.JobListStub) (store.RepoCheckRun, bool) {
	run := store.RepoCheckRun{Job: j.ID, Status: "failed", Started: time.Unix(0, j.SubmitTime).UTC()}
	if job, _, err := s.nomad.Jobs().Info(j.ID, sysQ); err == nil {
		fmt.Sscan(job.Meta["flotila.read_data_percent"], &run.Percent)
	}
	allocs, _, err := s.nomad.Jobs().Allocations(j.ID, true, sysQ)
	if err != nil {
		return run, false
	}
	if len(allocs) == 0 {
		run.Finished, run.Error = run.Started, "the check was not placed on any node"
		return run, true
	}
	al := allocs[0]
	for _, a := range allocs[1:] {
		if a.ModifyTime > al.ModifyTime {
			al = a
		}
	}
	run.Finished = time.Unix(0, al.ModifyTime).UTC()
	if al.ClientStatus == "complete" && !failed(al) {
		run.Status = "succeeded"
		return run, true
	}
	run.Error = s.taskError(al, "restic", "the check did not finish")
	return run, true
}

// taskError is the end of a failed task's output, or its last event.
func (s *Server) taskError(al *api.AllocationListStub, task, fallback string) string {
	var msg string
	for _, typ := range []string{"stdout", "stderr"} {
		if out, _ := s.allocLogs(al, task, typ); strings.TrimSpace(out) != "" {
			msg += out + "\n"
		}
	}
	if msg = lastLines(msg, 6); msg != "" {
		return lastChars(msg, 1500)
	}
	if ts := al.TaskStates[task]; ts != nil {
		for _, e := range slices.Backward(ts.Events) {
			if e.DisplayMessage != "" {
				return task + ": " + e.DisplayMessage
			}
		}
	}
	return fallback
}

// ---------- key rotation ----------

// oneShotResult is the finished allocation of the job version carrying
// flotila.req=req (nil while it runs); gone: no such job or version.
func (s *Server) oneShotResult(jobID, req string) (al *api.AllocationListStub, gone bool, err error) {
	job, _, err := s.nomad.Jobs().Info(jobID, sysQ)
	if isNotFound(err) {
		return nil, true, nil
	} else if err != nil {
		return nil, false, err
	}
	if job.Meta["flotila.req"] != req {
		return nil, true, nil
	}
	allocs, _, err := s.nomad.Jobs().Allocations(jobID, true, sysQ)
	if err != nil {
		return nil, false, err
	}
	for _, a := range allocs {
		if a.JobVersion == *job.Version && (a.ClientStatus == "complete" || a.ClientStatus == "failed" || a.ClientStatus == "lost") {
			return a, false, nil
		}
	}
	return nil, false, nil
}

// resticKey is an entry of restic key list --json.
type resticKey struct {
	Current bool   `json:"current"`
	ID      string `json:"id"`
}

// currentKeys reads the key IDs the key job printed: the current key of
// the "old" and of the "new" list.
func currentKeys(out string) (old, cur string) {
	for _, l := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(l), render.RepoLine)
		if !ok {
			continue
		}
		which, js, _ := strings.Cut(rest, " ")
		var keys []resticKey
		if json.Unmarshal([]byte(strings.TrimSpace(js)), &keys) != nil {
			continue
		}
		for _, k := range keys {
			if k.Current {
				switch which {
				case "old":
					old = k.ID
				case "new":
					cur = k.ID
				}
			}
		}
	}
	return old, cur
}

// keyRotationVars are the key job's variable for a step.
func (s *Server) keyRotationVars(k *store.KeyRotation, step string) (map[string]string, error) {
	vars := map[string]string{"NEW_PASSWORD": k.NewPassword}
	if step == "add" {
		vars["OLD_PASSWORD"] = k.OldPassword
	} else {
		vars["OLD_KEY"] = k.OldKey
	}
	if k.Repo == render.RepoCopy {
		return s.withCopyKeys(vars)
	}
	return vars, nil
}

// runKeyStep starts or follows the key job of a step; done reports the
// finished allocation (nil while it runs or after it was started).
func (s *Server) runKeyStep(k *store.KeyRotation, step string, now time.Time) (*api.AllocationListStub, error) {
	id := render.RepoKeyJobID(k.Repo)
	if k.Req != "" {
		al, gone, err := s.oneShotResult(id, k.Req)
		if err != nil {
			return nil, err
		}
		if al != nil {
			return al, nil
		}
		if !gone && now.Sub(k.Update) < repoStepTimeout {
			return nil, nil // running
		}
		k.Req = "" // lost (purged, or never placed): start it again
	}
	vars, err := s.keyRotationVars(k, step)
	if err != nil {
		return nil, err
	}
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(id), vars); err != nil {
		return nil, err
	}
	req := newBuildID()
	if _, _, err := s.nomad.Jobs().Register(render.RepoKeyJob(k.Repo, step, req), sysW); err != nil {
		return nil, err
	}
	k.Req, k.Update = req, now
	return nil, s.store.PutKeyRotation(k)
}

// rotationMu: the loop and a request's kick on one replica (which share
// the lease) take steps one at a time.
var rotationMu sync.Mutex

// advanceRotation moves a repository's rotation on by the steps it can
// take now.
func (s *Server) advanceRotation(repo string) error {
	rotationMu.Lock()
	defer rotationMu.Unlock()
	for range 4 {
		k, err := s.store.GetKeyRotation(repo)
		if err != nil || !k.Active() {
			return err
		}
		moved, err := s.keyRotationStep(k, time.Now().UTC())
		if err != nil || !moved {
			return err
		}
	}
	return nil
}

// keyRotationStep takes one step; moved: the status changed (try the next).
func (s *Server) keyRotationStep(k *store.KeyRotation, now time.Time) (bool, error) {
	id := render.RepoKeyJobID(k.Repo)
	switch k.Status {
	case "adding":
		al, err := s.runKeyStep(k, "add", now)
		if err != nil || al == nil {
			return false, err
		}
		out, _ := s.allocLogs(al, "restic", "stdout")
		old, cur := currentKeys(out)
		switch {
		case al.ClientStatus != "complete" || failed(al):
			k.Error = "adding the new key: " + s.taskError(al, "restic", "the key job did not finish")
		case old == "" || cur == "":
			k.Error = "adding the new key: the job did not print both passwords' keys"
		case old == cur:
			k.Error = "the new password opens the same key as the old one"
		}
		k.Req, k.Update = "", now
		if k.Error != "" {
			k.Status, k.Finished = "failed", now
			if err := s.store.PutKeyRotation(k); err != nil {
				return false, err
			}
			s.emit(store.Event{Time: now, Type: "backup_key_rotation_failed", Name: k.Repo, User: k.By, Detail: k.Error})
			return false, nil
		}
		k.OldKey, k.NewKey, k.Status = old, cur, "storing"
		return true, s.store.PutKeyRotation(k)
	case "storing":
		if k.Attempts > 0 && now.Sub(k.Update) < repoRetryAfter {
			return false, nil
		}
		if err := s.storeRepoPassword(k.Repo, k.NewPassword); err != nil {
			k.Attempts++
			k.Error, k.Update = "storing the new password: "+err.Error(), now
			return false, s.store.PutKeyRotation(k)
		}
		k.Status, k.Switched, k.Update, k.Error, k.Attempts = "draining", now, now, "", 0
		return true, s.store.PutKeyRotation(k)
	case "draining":
		waiting, err := s.oldPasswordTasks(k.Switched)
		if err != nil {
			return false, err
		}
		if len(waiting) > 0 && now.Sub(k.Switched) < repoDrainMax {
			if !slices.Equal(waiting, k.Waiting) {
				k.Waiting, k.Update = waiting, now
				return false, s.store.PutKeyRotation(k)
			}
			return false, nil
		}
		k.Status, k.Waiting, k.Req, k.Update = "removing", nil, "", now
		return true, s.store.PutKeyRotation(k)
	case "removing":
		if k.Attempts > 0 && k.Req == "" && now.Sub(k.Update) < repoRetryAfter {
			return false, nil
		}
		al, err := s.runKeyStep(k, "remove", now)
		if err != nil || al == nil {
			return false, err
		}
		k.Req, k.Update = "", now
		if al.ClientStatus != "complete" || failed(al) {
			k.Attempts++
			k.Error = "removing the old key: " + s.taskError(al, "restic", "the key job did not finish")
			return false, s.store.PutKeyRotation(k)
		}
		k.Status, k.Finished, k.Error, k.Attempts = "done", now, "", 0
		k.NewPassword, k.OldPassword = "", ""
		if err := s.store.PutKeyRotation(k); err != nil {
			return false, err
		}
		_ = s.store.PutVar(render.SystemNamespace, store.EnvPath(id), nil)
		s.emit(store.Event{Time: now, Type: "backup_key_rotated", Name: k.Repo, User: k.By,
			Detail: fmt.Sprintf("key %s replaced by %s", k.OldKey, k.NewKey)})
		return false, nil
	}
	return false, fmt.Errorf("unknown status %q", k.Status)
}

// storeRepoPassword writes a repository's new password where its jobs
// read it. The primary's is in nomad/jobs, which every job's template
// reads (running tasks restart with it); the copy's in flotila/backup-copy
// and the COPY_* keys of every job that copies, registered again.
func (s *Server) storeRepoPassword(repo, pw string) error {
	if repo == render.RepoPrimary {
		return s.store.SetVarItems(render.SystemNamespace, "nomad/jobs", map[string]string{"RESTIC_PASSWORD": pw}, false)
	}
	if err := s.store.SetVarItems("default", backupCopyPath, map[string]string{"password": pw}, false); err != nil {
		return err
	}
	dbs, err := s.copyingDBs()
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range dbs {
		if d, err := s.store.GetDB(id); err == nil && !s.dbArchived(d) { // an archive stopped its jobs
			if err := s.syncDBBackup(d); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", id, err))
			}
		}
	}
	if err := s.syncRepoCheck(render.RepoCopy); err != nil {
		errs = append(errs, fmt.Errorf("check: %w", err))
	}
	return errors.Join(errs...)
}

// resticJob: a job whose tasks may hold a repository's password from
// before a switch. Batch jobs of the system namespace (backups, drills,
// restores, listings, checks; others only delay the removal), the WAL
// streams, point-in-time restores in the default namespace, and the Raft
// snapshot runs in the ops namespace.
func resticJob(ns, jobID, jobType string) bool {
	switch {
	case strings.HasPrefix(jobID, "flotila-repokey-"):
		return false
	case ns == render.OpsNamespace:
		return jobType == "batch" && strings.HasPrefix(jobID, render.SnapshotJob)
	case ns == render.SystemNamespace:
		return jobType == "batch" || strings.HasPrefix(jobID, "flotila-wal-")
	default:
		return strings.HasPrefix(jobID, "flotila-pitr-")
	}
}

// oldPasswordTasks lists the jobs with a running task started (or last
// restarted) before the switch.
func (s *Server) oldPasswordTasks(switched time.Time) ([]string, error) {
	var out []string
	for _, ns := range []string{render.SystemNamespace, "default", render.OpsNamespace} {
		allocs, _, err := s.nomad.Allocations().List(&api.QueryOptions{Namespace: ns, AllowStale: true, Params: map[string]string{"task_states": "true"}})
		if ns == render.OpsNamespace && err != nil {
			continue // a cluster without it yet (or an older ACL policy)
		} else if err != nil {
			return nil, err
		}
		for _, a := range allocs {
			if a.ClientStatus != "running" || !resticJob(ns, a.JobID, a.JobType) {
				continue
			}
			for _, ts := range a.TaskStates {
				if ts == nil || ts.State != "running" {
					continue
				}
				if later(ts.StartedAt, ts.LastRestart).Before(switched) && !slices.Contains(out, a.JobID) {
					out = append(out, a.JobID)
				}
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// ---------- API ----------

type repoCheckView struct {
	Enabled         bool                 `json:"enabled"`
	Schedule        string               `json:"schedule"`
	ReadDataPercent int                  `json:"read_data_percent"`
	Job             string               `json:"job"`
	Registered      bool                 `json:"registered"`
	Running         bool                 `json:"running"`
	Next            *time.Time           `json:"next,omitempty"`
	Runs            []store.RepoCheckRun `json:"runs"`
}

// keyRotationView is a rotation without its passwords.
type keyRotationView struct {
	ID       string     `json:"id"`
	Status   string     `json:"status"`
	By       string     `json:"by,omitempty"`
	Started  time.Time  `json:"started"`
	Updated  time.Time  `json:"updated"`
	Switched *time.Time `json:"switched,omitempty"`
	Finished *time.Time `json:"finished,omitempty"`
	OldKey   string     `json:"old_key,omitempty"`
	NewKey   string     `json:"new_key,omitempty"`
	Error    string     `json:"error,omitempty"`
	Attempts int        `json:"attempts,omitempty"`
	Waiting  []string   `json:"waiting,omitempty"`
	// Retry: a failed rotation POST starts again with the same password.
	Retry bool `json:"retry,omitempty"`
}

func keyRotationViewOf(k *store.KeyRotation) *keyRotationView {
	if k == nil {
		return nil
	}
	v := &keyRotationView{ID: k.ID, Status: k.Status, By: k.By, Started: k.Start, Updated: k.Update, OldKey: k.OldKey, NewKey: k.NewKey,
		Error: k.Error, Attempts: k.Attempts, Waiting: k.Waiting, Retry: k.Status == "failed" && k.NewPassword != ""}
	if !k.Switched.IsZero() {
		v.Switched = &k.Switched
	}
	if !k.Finished.IsZero() {
		v.Finished = &k.Finished
	}
	return v
}

type repoView struct {
	ID         string           `json:"id"`
	Configured bool             `json:"configured"`
	Repository string           `json:"repository,omitempty"`
	Check      repoCheckView    `json:"check"`
	Rotation   *keyRotationView `json:"rotation,omitempty"`
}

func (s *Server) repoViewOf(repo string, now time.Time) (repoView, error) {
	cfg, err := s.repoConfig(repo)
	if err != nil {
		return repoView{}, err
	}
	rec, err := s.store.GetRepoCheck(repo)
	if err != nil {
		return repoView{}, err
	}
	on, sched, pct := checkSettings(rec.Settings)
	v := repoView{ID: repo, Configured: cfg.repository != "", Repository: redactRepo(cfg.repository),
		Check: repoCheckView{Enabled: on, Schedule: sched, ReadDataPercent: pct, Job: render.RepoCheckJobID(repo), Runs: rec.Runs}}
	if v.Configured {
		if live, _, err := s.nomad.Jobs().Info(v.Check.Job, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true}); err == nil && (live.Stop == nil || !*live.Stop) {
			v.Check.Registered = true
			if e, err := cronexpr.Parse(sched); err == nil {
				if n := e.Next(now); !n.IsZero() {
					v.Check.Next = &n
				}
			}
		}
		kids, _, _ := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: v.Check.Job + "/", AllowStale: true})
		for _, j := range kids {
			if j.ParentID == v.Check.Job && j.Status != "dead" {
				v.Check.Running = true
			}
		}
	}
	k, err := s.store.GetKeyRotation(repo)
	if err != nil {
		return repoView{}, err
	}
	v.Rotation = keyRotationViewOf(k)
	return v, nil
}

// getBackupRepos: GET /api/backups/repositories.
func (s *Server) getBackupRepos(w http.ResponseWriter, r *http.Request) {
	out := []repoView{}
	now := time.Now().UTC()
	for _, repo := range render.Repos {
		v, err := s.repoViewOf(repo, now)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

// repoParam reads {repo}.
func repoParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	repo := r.PathValue("repo")
	if !slices.Contains(render.Repos, repo) {
		httpErr(w, 404, fmt.Errorf("no repository %q (primary, copy)", repo))
		return "", false
	}
	return repo, true
}

type repoCheckReq struct {
	Enabled         *bool   `json:"enabled"`
	Schedule        *string `json:"schedule"`
	ReadDataPercent *int    `json:"read_data_percent"`
}

// validCheckSchedule: a cron expression that runs at most hourly.
func validCheckSchedule(sched string) error {
	e, err := cronexpr.Parse(sched)
	if err != nil {
		return fmt.Errorf("schedule: %v", err)
	}
	a := e.Next(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC))
	if a.IsZero() {
		return errors.New("schedule: never runs")
	}
	for range 24 {
		b := e.Next(a)
		if !b.IsZero() && b.Sub(a) < time.Hour {
			return errors.New("schedule: at most once an hour (a check reads the repository's data)")
		}
		a = b
	}
	return nil
}

// putRepoCheck: PUT /api/backups/repositories/{repo}/check.
func (s *Server) putRepoCheck(w http.ResponseWriter, r *http.Request) {
	repo, ok := repoParam(w, r)
	if !ok {
		return
	}
	var req repoCheckReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	var errs []string
	if req.Schedule != nil {
		*req.Schedule = strings.TrimSpace(*req.Schedule)
		if *req.Schedule != "" {
			if err := validCheckSchedule(*req.Schedule); err != nil {
				errs = append(errs, err.Error())
			}
		}
	}
	if req.ReadDataPercent != nil && (*req.ReadDataPercent < 0 || *req.ReadDataPercent > 100) {
		errs = append(errs, "read_data_percent: 0 (the structure only) to 100 (every pack file)")
	}
	if len(errs) > 0 {
		httpErr(w, 422, errors.New(strings.Join(errs, "; ")))
		return
	}
	for range 5 {
		rec, err := s.store.GetRepoCheck(repo)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if req.Enabled != nil {
			rec.Settings.Disabled = !*req.Enabled
		}
		if req.Schedule != nil {
			rec.Settings.Schedule = cond(*req.Schedule == render.DefaultRepoCheckSchedule, "", *req.Schedule)
		}
		if req.ReadDataPercent != nil {
			rec.Settings.ReadDataPercent = req.ReadDataPercent
			if *req.ReadDataPercent == render.DefaultRepoCheckPercent {
				rec.Settings.ReadDataPercent = nil
			}
		}
		err = s.store.PutRepoCheck(rec)
		if errors.As(err, new(api.ErrCASConflict)) {
			continue
		}
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if err := s.syncRepoCheck(repo); err != nil {
			httpErr(w, 502, err)
			return
		}
		v, err := s.repoViewOf(repo, time.Now().UTC())
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		writeJSON(w, v)
		return
	}
	httpErr(w, 409, errors.New("the settings changed meanwhile; try again"))
}

// runRepoCheck: POST /api/backups/repositories/{repo}/check runs a check
// now.
func (s *Server) runRepoCheck(w http.ResponseWriter, r *http.Request) {
	repo, ok := repoParam(w, r)
	if !ok {
		return
	}
	cfg, err := s.repoConfig(repo)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if cfg.repository == "" {
		httpErr(w, 409, fmt.Errorf("the %s repository is not configured", repo))
		return
	}
	if err := s.syncRepoCheck(repo); err != nil {
		httpErr(w, 502, err)
		return
	}
	eval, _, err := s.nomad.Jobs().PeriodicForce(render.RepoCheckJobID(repo), sysW)
	if isNotFound(err) {
		httpErr(w, 409, errors.New("checks of this repository are off: turn them on first"))
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(202)
	writeJSON(w, map[string]string{"eval_id": eval})
}

type rotateReq struct {
	Password string `json:"password"`
}

// rotateRepoKey: POST /api/backups/repositories/{repo}/rotate-key starts
// a key rotation (or retries a failed one with its password). The new
// password is answered once.
func (s *Server) rotateRepoKey(w http.ResponseWriter, r *http.Request) {
	repo, ok := repoParam(w, r)
	if !ok {
		return
	}
	var req rotateReq
	if r.ContentLength != 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			httpErr(w, 400, err)
			return
		}
	}
	if req.Password != "" && (len(req.Password) < 16 || len(req.Password) > 256 || strings.ContainsAny(req.Password, "\r\n\x00")) {
		httpErr(w, 422, errors.New("password: 16 to 256 characters on one line (empty: a generated one)"))
		return
	}
	cfg, err := s.repoConfig(repo)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if cfg.repository == "" || cfg.password == "" {
		httpErr(w, 409, fmt.Errorf("the %s repository is not configured", repo))
		return
	}
	cur, err := s.store.GetKeyRotation(repo)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if cur.Active() {
		httpErr(w, 409, fmt.Errorf("a key rotation of this repository is in progress (%s since %s)", cur.Status, cur.Start.Format(time.RFC3339)))
		return
	}
	now := time.Now().UTC()
	k := &store.KeyRotation{Repo: repo, ID: newBuildID(), Status: "adding", By: who(r).Name, Start: now, Update: now,
		NewPassword: cmpOr(req.Password, store.NewPassword()+store.NewPassword()), OldPassword: cfg.password}
	if cur != nil {
		k.Index = cur.Index
		if cur.Status == "failed" && cur.NewPassword != "" && cur.OldPassword == cfg.password {
			// The failed one may have added its key: retry it with the
			// same password rather than leave a key nobody knows.
			if req.Password != "" && req.Password != cur.NewPassword {
				httpErr(w, 409, errors.New("a failed rotation waits to be retried with its own password: retry without a password"))
				return
			}
			k.ID, k.NewPassword = cur.ID, cur.NewPassword
		}
	}
	if k.NewPassword == cfg.password {
		httpErr(w, 422, errors.New("password: the repository's current password"))
		return
	}
	// The steps write these variables: fail now, not halfway, when the
	// control plane's ACL policy does not allow it.
	if repo == render.RepoPrimary {
		if err := s.store.SetVarItems(render.SystemNamespace, "nomad/jobs", nil, true); err != nil {
			httpErr(w, 502, fmt.Errorf("cannot write nomad/jobs in %s (apply deploy/acl/flotila-cp.hcl again): %w", render.SystemNamespace, err))
			return
		}
	}
	vars, err := s.keyRotationVars(k, "add")
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.RepoKeyJobID(repo)), vars); err != nil {
		httpErr(w, 502, fmt.Errorf("cannot write the key job's variable (apply deploy/acl/flotila-cp.hcl again): %w", err))
		return
	}
	if err := s.store.PutKeyRotation(k); errors.As(err, new(api.ErrCASConflict)) {
		httpErr(w, 409, errors.New("another key rotation started meanwhile"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	s.emit(store.Event{Time: now, Type: "backup_key_rotation_started", Name: repo, User: k.By})
	go func() {
		if held, err := s.store.TakeBackupReposLease(replicaID, time.Now(), time.Now().Add(time.Minute)); err == nil && held {
			if err := s.advanceRotation(repo); err != nil {
				slog.Warn("backup repositories: key rotation", "repo", repo, "err", err)
			}
		}
	}()
	w.WriteHeader(202)
	writeJSON(w, map[string]any{"rotation": keyRotationViewOf(k), "password": k.NewPassword})
}

// copyRotating refuses changes of the second repository while its key
// rotates.
func (s *Server) copyRotating() error {
	k, err := s.store.GetKeyRotation(render.RepoCopy)
	if err != nil {
		return err
	}
	if k.Active() {
		return errors.New("the second repository's key is being rotated: wait until it is done")
	}
	return nil
}

// ---------- alerts and health ----------

// repoCheckFailures: configured repositories whose newest check failed,
// with that run.
func (s *Server) repoCheckFailures() (map[string]store.RepoCheckRun, error) {
	out := map[string]store.RepoCheckRun{}
	for _, repo := range render.Repos {
		cfg, err := s.repoConfig(repo)
		if err != nil {
			return nil, err
		}
		if cfg.repository == "" {
			continue
		}
		rec, err := s.store.GetRepoCheck(repo)
		if err != nil {
			return nil, err
		}
		if on, _, _ := checkSettings(rec.Settings); on && len(rec.Runs) > 0 && rec.Runs[0].Status == "failed" {
			out[repo] = rec.Runs[0]
		}
	}
	return out, nil
}

// repoCheckObservations: backup_check_failed per repository whose newest
// check failed (resolved by a check that succeeds).
func (s *Server) repoCheckObservations() ([]observation, error) {
	fails, err := s.repoCheckFailures()
	if err != nil {
		return nil, err
	}
	var out []observation
	for _, repo := range render.Repos {
		run, ok := fails[repo]
		if !ok {
			continue
		}
		d := fmt.Sprintf("the check of the %s backup repository failed on %s: %s", repo, run.Finished.Format("2006-01-02 15:04 MST"), errSummary(run.Error))
		out = append(out, observation{kind: "backup_check_failed", target: repo, name: "backup repository " + repo, detail: func(float64) string { return d }})
	}
	return out, nil
}

// errSummary is the last non-empty line of a message (restic's error).
func errSummary(msg string) string {
	lines := strings.Split(strings.TrimSpace(msg), "\n")
	for _, l := range slices.Backward(lines) {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return "no output"
}
