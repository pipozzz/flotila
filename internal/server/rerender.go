package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Re-rendering platform jobs: the backup, drill and WAL jobs flotila
// renders from database and app records, and CrowdSec's jobs from its
// setting, keep the spec of the release that last saved them. Each one is registered with render.SpecMeta, a hash of
// its spec; once per control-plane version one replica (lease) renders
// every such job again from its record and re-registers those whose hash
// differs. Jobs that do not exist are left alone (nothing is created), a
// periodic job with a run in progress is skipped and tried again later.
// The run is recorded in flotila/rerender, reported as jobs_rerendered and
// in the health check; POST /api/system/rerender runs it now.

const (
	rerenderLease = 10 * time.Minute
	rerenderRetry = 30 * time.Minute // after a run that skipped or failed something
)

// platformJob is one job rendered from a record.
type platformJob struct {
	id    string // the job's ID (system namespace)
	owner string // the database or app
	job   *api.Job
	sync  func() error // writes its variable and registers it, as a save does
}

// dbPlatformJobs: the jobs of a database's record.
func (s *Server) dbPlatformJobs(d *app.Database) []platformJob {
	var out []platformJob
	if d.Backup == nil {
		return nil
	}
	if !app.Kinds[d.Kind].NoBackup {
		out = append(out, platformJob{render.BackupJobID(d.ID), d.ID, render.DBBackupJob(d), func() error { return s.syncDBBackupJob(d) }})
	}
	if d.PITR() {
		out = append(out, platformJob{render.WALJobID(d.ID), d.ID, render.WALJob(d), func() error { return s.syncWAL(d) }})
	}
	if d.Backup.Drill != nil {
		out = append(out, platformJob{render.DrillJobID(d.ID), d.ID, render.DrillJob(d), func() error { return s.syncDrill(d) }})
	}
	return out
}

// appPlatformJobs: the backup job of an app with backups.
func (s *Server) appPlatformJobs(a *app.App) ([]platformJob, error) {
	if a.Backup == nil {
		return nil, nil
	}
	var job *api.Job
	if a.Backup.Kind == app.BackupVolumes {
		locs, err := s.volumeLocs(a)
		if err != nil {
			return nil, err
		}
		job = render.VolumeBackupJob(a, locs)
	} else {
		job = render.BackupJob(a)
	}
	out := []platformJob{{render.BackupJobID(a.ID), a.ID, job, func() error { return s.syncBackup(a) }}}
	if a.Backup.Kind == app.BackupVolumes && a.Backup.Drill != nil {
		out = append(out, platformJob{render.VolumeDrillJobID(a.ID), a.ID, render.VolumeDrillJob(a), func() error { return s.syncVolumeDrill(a) }})
	}
	return out, nil
}

// platformJobs renders every platform job of the stored records. A record
// that cannot be read or rendered is reported in failed.
func (s *Server) platformJobs() (jobs []platformJob, failed []string, err error) {
	dbs, err := s.store.ListDBs()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range dbs {
		d, err := s.store.GetDB(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", id, err))
			continue
		}
		jobs = append(jobs, s.dbPlatformJobs(d)...)
	}
	apps, err := s.store.List()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range apps {
		a, err := s.store.Get(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", id, err))
			continue
		}
		js, err := s.appPlatformJobs(a)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", render.BackupJobID(id), err))
			continue
		}
		jobs = append(jobs, js...)
	}
	// CrowdSec's jobs while it is on (only the setting registers them
	// otherwise, so an upgrade would keep the old release's spec).
	switch c, err := s.store.GetCrowdSec(); {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		failed = append(failed, fmt.Sprintf("crowdsec: %v", err))
	case c.Enabled:
		for _, j := range crowdsecJobs(c) {
			jobs = append(jobs, platformJob{*j.ID, "crowdsec", j, func() error {
				_, _, err := s.nomad.Jobs().Register(j, sysNS)
				if err == nil {
					s.noteJob(render.SystemNamespace, *j.ID, "platform", "crowdsec")
				}
				return err
			}})
		}
	}
	return jobs, failed, nil
}

// rerender outcome of one job.
const (
	rrCurrent = "current"
	rrUpdated = "updated"
	rrSkipped = "skipped"
	rrAbsent  = "absent"
)

// rerenderJob re-registers pj when the job in Nomad was rendered
// otherwise. busySkip: leave a periodic job with a run in progress alone.
func (s *Server) rerenderJob(pj platformJob, busySkip bool) (string, error) {
	q := &api.QueryOptions{Namespace: render.SystemNamespace}
	live, _, err := s.nomad.Jobs().Info(pj.id, q)
	if isNotFound(err) {
		return rrAbsent, nil
	} else if err != nil {
		return "", err
	}
	if live.Stop != nil && *live.Stop {
		return rrAbsent, nil
	}
	if live.Meta[render.SpecMeta] == render.SpecHash(pj.job) {
		return rrCurrent, nil
	}
	if busySkip && live.IsPeriodic() {
		kids, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: render.SystemNamespace, Prefix: pj.id + "/"})
		if err != nil {
			return "", err
		}
		if slices.ContainsFunc(kids, func(k *api.JobListStub) bool {
			return k.ParentID == pj.id && (k.Status == "running" || k.Status == "pending")
		}) {
			return rrSkipped, nil
		}
	}
	if err := pj.sync(); err != nil {
		return "", err
	}
	return rrUpdated, nil
}

// raisePlatformPriority gives components installed by an older release
// this one's priority, so that a database never takes their room. Nomad
// changes it in place: nothing restarts.
func (s *Server) raisePlatformPriority() error {
	var errs []error
	for _, c := range components {
		if c.Installer != "" { // out of the control plane's reach
			continue
		}
		q := &api.QueryOptions{Namespace: c.Namespace}
		j, _, err := s.nomad.Jobs().Info(c.Job, q)
		if isNotFound(err) {
			continue
		} else if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.Job, err))
			continue
		}
		if j.Stop != nil && *j.Stop || j.Priority == nil || *j.Priority != render.PriorityApp {
			continue
		}
		j.Priority = new(render.PriorityPlatform)
		opts := &api.RegisterOptions{EnforceIndex: true, ModifyIndex: *j.JobModifyIndex, PreserveCounts: true}
		if sub, _, err := s.nomad.Jobs().Submission(c.Job, int(*j.Version), q); err == nil {
			opts.Submission = sub // keeps the source the Components page reads
		}
		if _, _, err := s.nomad.Jobs().RegisterOpts(j, opts, &api.WriteOptions{Namespace: c.Namespace}); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", c.Job, err))
		}
	}
	return errors.Join(errs...)
}

// Rerender runs on every replica; the one holding the lease re-renders
// after an upgrade.
func (s *Server) Rerender(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("rerender", func() {
				s.rerenderOnce(time.Now().UTC(), false, "")
				s.stopStraySocketAllocs() // socketgroups.go
			})
		}
	}
}

var errRerenderBusy = errors.New("another replica is re-rendering the platform jobs")

// rerenderDue: the last run was for another version, or skipped or
// failed something a while ago.
func rerenderDue(last *store.RerenderRun, now time.Time) bool {
	if last.Version != Version {
		return true
	}
	retry := len(last.Skipped) > 0 || len(last.Failed) > 0 || last.Error != ""
	return retry && now.Sub(last.Last) >= rerenderRetry
}

// aliasFingerprint hashes the IDs of the nodes with the flotila-alias
// plugin ("" for none): bootstrap.sh adding it to a node changes how that
// node's volume backups are rendered (render/volumealias.go). ok is false
// when the nodes could not be read.
func (s *Server) aliasFingerprint() (string, bool) {
	stubs, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		return "", false
	}
	var ids []string
	for _, n := range stubs {
		if s.nodeHasAlias(n.ID) {
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return "", true
	}
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, ",")))
	return hex.EncodeToString(sum[:8]), true
}

// rerenderOnce re-renders every platform job when due, or now when
// forced (by: the admin who asked).
func (s *Server) rerenderOnce(now time.Time, force bool, by string) (*store.RerenderRun, error) {
	if err := s.writable(); err != nil {
		return nil, err
	}
	last, err := s.store.RerenderRun()
	if err != nil {
		return nil, err
	}
	aliases, aliasesOK := s.aliasFingerprint()
	due := func(last *store.RerenderRun) bool {
		return rerenderDue(last, now) || aliasesOK && aliases != last.Aliases
	}
	if !force && !due(last) {
		return last, nil
	}
	if held, err := s.store.TakeRerenderLease(replicaID, now, now.Add(rerenderLease)); err != nil {
		return last, err
	} else if !held {
		return last, errRerenderBusy
	}
	defer func() { s.store.ReleaseRerenderLease(replicaID, time.Now().UTC()) }()
	if !force { // another replica may have just finished
		if last, err = s.store.RerenderRun(); err != nil || !due(last) {
			return last, err
		}
	}
	if !aliasesOK {
		aliases = last.Aliases
	}
	run := &store.RerenderRun{Version: Version, Last: now, By: by, Updated: []string{}, Skipped: []string{}, Failed: []string{}, Aliases: aliases}
	jobs, failed, err := s.platformJobs()
	if err != nil {
		run.Error = err.Error()
	}
	run.Failed = append(run.Failed, failed...)
	if err := s.raisePlatformPriority(); err != nil {
		run.Failed = append(run.Failed, "priority: "+err.Error())
	}
	for _, pj := range jobs {
		if time.Since(now) > rerenderLease-time.Minute {
			run.Skipped = append(run.Skipped, pj.id) // out of lease: the next run goes on
			continue
		}
		run.Jobs++
		switch res, err := s.rerenderJob(pj, true); {
		case err != nil:
			run.Failed = append(run.Failed, fmt.Sprintf("%s: %v", pj.id, err))
		case res == rrUpdated:
			run.Updated = append(run.Updated, pj.id)
		case res == rrSkipped:
			run.Skipped = append(run.Skipped, pj.id)
		case res == rrCurrent:
			run.Current++
		}
	}
	if err := s.store.PutRerenderRun(run); err != nil {
		return run, err
	}
	if len(run.Updated) > 0 || len(run.Failed) > 0 {
		slog.Info("rerender: platform jobs", "version", Version, "updated", len(run.Updated), "skipped", len(run.Skipped), "failed", len(run.Failed))
		s.emit(store.Event{Time: now, Type: "jobs_rerendered", Name: Version, User: by, Detail: rerenderDetail(run)})
	}
	return run, nil
}

// rerenderDetail summarizes a run for the event log.
func rerenderDetail(r *store.RerenderRun) string {
	d := fmt.Sprintf("version %s: %d of %d platform jobs re-registered", r.Version, len(r.Updated), r.Jobs)
	if len(r.Updated) > 0 {
		d += " (" + strings.Join(firstN(r.Updated, 10), ", ") + ")"
	}
	if len(r.Skipped) > 0 {
		d += fmt.Sprintf(", %d skipped while running", len(r.Skipped))
	}
	if len(r.Failed) > 0 {
		d += fmt.Sprintf(", %d failed: %s", len(r.Failed), strings.Join(firstN(r.Failed, 3), "; "))
	}
	return d
}

func firstN(s []string, n int) []string {
	if len(s) <= n {
		return s
	}
	return append(slices.Clone(s[:n]), fmt.Sprintf("%d more", len(s)-n))
}

// rerenderOwner re-registers the backup job of one database or app when
// its spec is not this release's (a pin needs the --keep-tag of its
// forget). Only the periodic parent changes: a run in progress keeps its
// spec, so nothing is skipped. Best effort: logged.
func (s *Server) rerenderOwner(name string) {
	var jobs []platformJob
	if d, err := s.store.GetDB(name); err == nil {
		jobs = s.dbPlatformJobs(d)
	} else if a, err := s.store.Get(name); err == nil {
		if jobs, err = s.appPlatformJobs(a); err != nil {
			slog.Warn("rerender: platform jobs", "of", name, "err", err)
			return
		}
	}
	for _, pj := range jobs {
		if pj.id != render.BackupJobID(name) {
			continue // a WAL stream would restart for nothing
		}
		if res, err := s.rerenderJob(pj, false); err != nil {
			slog.Warn("rerender: platform job", "job", pj.id, "err", err)
		} else if res == rrUpdated {
			slog.Info("rerender: platform job re-registered", "job", pj.id)
		}
	}
}

type rerenderView struct {
	Version string             `json:"version"` // this control plane's
	Done    bool               `json:"done"`    // the last run was for this version and complete
	LastRun *store.RerenderRun `json:"last_run"`
}

func rerenderViewOf(r *store.RerenderRun) rerenderView {
	return rerenderView{Version: Version, LastRun: r,
		Done: r.Version == Version && len(r.Skipped) == 0 && len(r.Failed) == 0 && r.Error == ""}
}

// GET /api/system/rerender (admin): the last run.
func (s *Server) getRerender(w http.ResponseWriter, r *http.Request) {
	run, err := s.store.RerenderRun()
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, rerenderViewOf(run))
}

// POST /api/system/rerender (admin): re-render every platform job now.
func (s *Server) runRerender(w http.ResponseWriter, r *http.Request) {
	run, err := s.rerenderOnce(time.Now().UTC(), true, who(r).Name)
	if errors.Is(err, errRerenderBusy) {
		httpErr(w, 409, err)
		return
	}
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, rerenderViewOf(run))
}

// anyApp: the cluster has an app (true when the list cannot be read).
func (s *Server) anyApp() bool {
	apps, err := s.store.List()
	return err != nil || len(apps) > 0
}

// checkRerender: the platform jobs were re-rendered for this version.
func (s *Server) checkRerender() healthCheck {
	c := healthCheck{ID: "rerender", Category: "platform", Title: "Platform jobs", Status: "ok", Docs: "/guide/upgrading#platform-jobs"}
	r, err := s.store.RerenderRun()
	if err != nil {
		return unknownCheck(c.ID, c.Category, c.Title, err)
	}
	switch {
	case r.Version == "" && !s.anyDB() && !s.anyApp():
		// A fresh cluster: nothing to re-render until a database or app exists.
		c.Finding = "no platform jobs yet"
	case r.Version != Version:
		c.Status = "warn"
		c.Finding = fmt.Sprintf("the backup, drill and WAL jobs are not re-rendered for version %s yet", Version)
		c.Hint = "the control plane does it within minutes after an upgrade; Re-render now on the Components page runs it at once"
	case r.Error != "" || len(r.Failed) > 0:
		c.Status = "warn"
		c.Finding = fmt.Sprintf("%d platform jobs could not be re-rendered", len(r.Failed))
		if r.Error != "" {
			c.Finding += ": " + r.Error
		}
		c.Items = firstN(r.Failed, 20)
		c.Hint = "saving the database or app registers its jobs again and shows the error; the loop retries every 30 minutes"
	case len(r.Skipped) > 0:
		c.Finding = fmt.Sprintf("%d jobs were running and are re-rendered on the next try", len(r.Skipped))
		c.Items = firstN(r.Skipped, 20)
	default:
		c.Finding = fmt.Sprintf("%d platform jobs as version %s renders them (%d re-registered %s)", r.Jobs, Version, len(r.Updated), r.Last.Format(time.DateTime)+" UTC")
	}
	return c
}
