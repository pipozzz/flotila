package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Backup anomalies (#825): Nomad garbage-collects the runs of a backup job
// after a few hours, and a run that succeeds tells nothing about what it
// saved. A loop under a lease records each finished run of a database's or
// app's backup job (children of its periodic job) into
// flotila/backup-stats/<id>: status, duration and the size, added bytes
// and file count restic printed after render.BackupStatsMark. The
// backup_anomaly alert judges the newest runs (app.JudgeBackups): a
// backup much smaller or slower than the median of the ones before it,
// or failing several times in a row.

// BackupStatsRecord runs the recording loop every interval.
func (s *Server) BackupStatsRecord(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("backup-stats", func() { s.backupStatsOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) backupStatsOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeBackupStatsLease(replicaID, now, now.Add(3*time.Minute)); err != nil || !held {
		return
	}
	jobs, err := s.jobsWithMeta("flotila-backup-", &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	if err != nil {
		slog.Warn("backup stats: jobs", "err", err)
		return
	}
	kids := map[string][]*api.JobListStub{}
	for _, j := range jobs {
		if j.ParentID == "" || j.Meta["flotila"] != "backup" || j.Meta["flotila.app"] == "" || j.Status != "dead" {
			continue
		}
		if j.ParentID != render.BackupJobID(j.Meta["flotila.app"]) {
			continue // a one-shot job with the same meta (a pin's)
		}
		id := j.Meta["flotila.app"]
		kids[id] = append(kids[id], j)
	}
	for id, ks := range kids {
		if err := s.recordBackupRuns(id, ks, now); err != nil {
			slog.Warn("backup stats: record", "id", id, "err", err)
		}
	}
}

// recordBackupRuns adds the finished runs not recorded yet. It writes only
// when there is something new.
func (s *Server) recordBackupRuns(id string, kids []*api.JobListStub, now time.Time) error {
	st, err := s.store.BackupStatsOf(id)
	if err != nil {
		return err
	}
	var add []app.BackupRun
	for _, k := range kids {
		if st.Find(k.ID) != nil {
			continue
		}
		// A full record has dropped its oldest runs: Nomad's older children
		// are not read (and written) again on every pass.
		if len(st.Runs) >= store.MaxBackupStats && !time.Unix(0, k.SubmitTime).After(st.Runs[0].At) {
			continue
		}
		run, ok := s.backupRun(k, now)
		if ok {
			add = append(add, run)
		}
	}
	if len(add) == 0 {
		return nil
	}
	return s.store.UpdateBackupStats(id, func(b *store.BackupStats) bool {
		changed := false
		for _, r := range add {
			if b.Find(r.Job) == nil {
				b.Put(r)
				changed = changed || b.Find(r.Job) != nil // not trimmed away at once
			}
		}
		return changed
	})
}

// backupRun reads one finished run: false when it is not ready to record
// (a success whose summary line may not be in its log yet).
func (s *Server) backupRun(k *api.JobListStub, now time.Time) (app.BackupRun, bool) {
	run := app.BackupRun{Job: k.ID, At: time.Unix(0, k.SubmitTime).UTC(), Status: "failed"}
	allocs, _, err := s.nomad.Jobs().Allocations(k.ID, false, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	if err != nil {
		return run, false
	}
	if len(allocs) == 0 {
		return run, false // nothing ran (stopped, or collected): not a failure
	}
	var from, to time.Time
	ok := true
	for _, al := range allocs {
		if al.ClientStatus != "complete" || failed(al) {
			ok = false
		}
		for _, ts := range al.TaskStates {
			if ts == nil {
				continue
			}
			if !ts.StartedAt.IsZero() && (from.IsZero() || ts.StartedAt.Before(from)) {
				from = ts.StartedAt
			}
			to = later(to, ts.FinishedAt)
		}
	}
	if !from.IsZero() {
		run.At = from.UTC()
		if to.After(from) {
			run.Seconds = to.Sub(from).Seconds()
		}
	}
	if !ok {
		return run, true
	}
	run.Status = "succeeded"
	groups, found := 0, 0
	for _, stub := range allocs {
		al, _, err := s.nomad.Allocations().Info(stub.ID, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
		if err != nil {
			return run, false
		}
		task := "restic"
		if _, has := al.TaskStates[task]; !has {
			continue
		}
		groups++
		sum, ok := parseBackupStats(s.runLogTail(al, task, 4000, 512<<10))
		if !ok {
			continue
		}
		found++
		run.Size += sum.Size
		run.Added += sum.Added
		run.Files += sum.Files
	}
	// Every group's summary or none: a volume backup with one service's
	// size missing would look like a shrink.
	run.Stats = groups > 0 && found == groups
	if !run.Stats {
		if !to.IsZero() && now.Sub(to) < 2*time.Minute {
			return run, false // the logs may not have the lines yet
		}
		run.Size, run.Added, run.Files = 0, 0, 0
	}
	return run, true
}

// backupSummary is what restic's --json summary says about a snapshot.
type backupSummary struct {
	Size  int64
	Added int64
	Files int64
}

// parseBackupStats finds the first line after render.BackupStatsMark in a
// backup's output (the primary repository's backup; a copy prints none).
func parseBackupStats(log string) (backupSummary, bool) {
	for line := range strings.SplitSeq(log, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), strings.TrimSpace(render.BackupStatsMark))
		if !ok {
			continue
		}
		var v struct {
			Type  string `json:"message_type"`
			Size  int64  `json:"total_bytes_processed"`
			Added int64  `json:"data_added"`
			Files int64  `json:"total_files_processed"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(rest)), &v) != nil || v.Type != "summary" {
			continue
		}
		return backupSummary{Size: v.Size, Added: v.Added, Files: v.Files}, true
	}
	return backupSummary{}, false
}

// resetBackupStats records that a restore, refresh or import changed a
// database's or app's data: runs before are no baseline.
func (s *Server) resetBackupStats(id, reason string) {
	if err := s.store.ResetBackupStats(id, reason, time.Now().UTC()); err != nil {
		slog.Warn("backup stats: reset", "id", id, "err", err)
	}
}

// backupThresholds are the thresholds in force for an owner: the
// project's backups.anomaly with the database's backup.anomaly over it.
func (s *Server) backupThresholds(project string, own *app.BackupAnomaly) app.BackupAnomaly {
	var pa *app.BackupAnomaly
	if p, err := s.store.GetProject(project); err == nil {
		pa = p.Anomaly()
	}
	return app.EffectiveAnomaly(pa, own)
}

// backupStatsView: GET /api/{dbs,apps}/{name}/backups/stats.
type backupStatsView struct {
	Runs        []app.BackupRun     `json:"runs"`
	Thresholds  app.BackupAnomaly   `json:"thresholds"`
	Findings    []app.BackupFinding `json:"findings"`
	Reset       time.Time           `json:"reset,omitzero"`
	ResetReason string              `json:"reset_reason,omitempty"`
}

func (s *Server) backupStatsFor(id, project string, own *app.BackupAnomaly) (backupStatsView, error) {
	st, err := s.store.BackupStatsOf(id)
	if err != nil {
		return backupStatsView{}, err
	}
	th := s.backupThresholds(project, own)
	v := backupStatsView{Runs: st.Runs, Thresholds: th, Findings: app.JudgeBackups(st.Runs, th, st.Reset), Reset: st.Reset, ResetReason: st.ResetReason}
	if v.Runs == nil {
		v.Runs = []app.BackupRun{}
	}
	if v.Findings == nil {
		v.Findings = []app.BackupFinding{}
	}
	return v, nil
}

// getDBBackupStats: GET /api/addons/{name}/backups/stats.
func (s *Server) getDBBackupStats(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	var own *app.BackupAnomaly
	if d.Backup != nil {
		own = d.Backup.Anomaly
	}
	v, err := s.backupStatsFor(d.ID, d.Project, own)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// getAppBackupStats: GET /api/apps/{name}/backups/stats.
func (s *Server) getAppBackupStats(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	v, err := s.backupStatsFor(a.ID, a.Project, nil)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// backupOwner is a database or app with scheduled backups.
type backupOwner struct {
	id, label, project, env, name string
	own                           *app.BackupAnomaly
}

// backupOwners lists the databases and apps with a backup schedule
// (databases a project's archive stopped left out: nothing runs).
func (s *Server) backupOwners() ([]backupOwner, error) {
	var out []backupOwner
	dbs, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	for _, n := range dbs {
		d, err := s.store.GetDB(n)
		if err != nil || d.Backup == nil || d.Backup.Schedule == "" || s.dbArchived(d) {
			continue
		}
		out = append(out, backupOwner{id: d.ID, label: d.ID, project: d.Project, env: d.Environment, name: d.Name, own: d.Backup.Anomaly})
	}
	apps, err := s.store.List()
	if err != nil {
		return nil, err
	}
	for _, n := range apps {
		a, err := s.store.Get(n)
		if err != nil || a.Backup == nil || a.Backup.Schedule == "" {
			continue
		}
		out = append(out, backupOwner{id: a.ID, label: "app " + a.ID, project: a.Project, env: a.Environment, name: a.Name})
	}
	return out, nil
}

// backupAnomalies judges every owner with recorded runs.
func (s *Server) backupAnomalies() (map[string][]app.BackupFinding, []backupOwner, error) {
	owners, err := s.backupOwners()
	if err != nil {
		return nil, nil, err
	}
	ids, err := s.store.BackupStatsIDs()
	if err != nil {
		return nil, nil, err
	}
	has := map[string]bool{}
	for _, id := range ids {
		has[id] = true
	}
	out := map[string][]app.BackupFinding{}
	for _, o := range owners {
		if !has[o.id] {
			continue
		}
		st, err := s.store.BackupStatsOf(o.id)
		if err != nil {
			return nil, nil, err
		}
		if f := app.JudgeBackups(st.Runs, s.backupThresholds(o.project, o.own), st.Reset); len(f) > 0 {
			out[o.id] = f
		}
	}
	return out, owners, nil
}

// backupAnomalyObservations: one backup_anomaly per owner and kind of
// finding (shrink, slow, failing).
func (s *Server) backupAnomalyObservations() ([]observation, error) {
	found, owners, err := s.backupAnomalies()
	if err != nil {
		return nil, err
	}
	temp := s.temporaryEnvs() // previews and ephemeral copies, as the health check
	var out []observation
	for _, o := range owners {
		if app.IsPreviewEnv(o.env) || temp[o.project+"/"+o.env] {
			continue
		}
		for _, f := range found[o.id] {
			d := fmt.Sprintf("backup of %s: %s", o.label, f.Message)
			out = append(out, observation{kind: "backup_anomaly", target: o.id + "/" + f.Kind, name: o.id,
				project: o.project, env: o.env, ws: o.name, detail: func(float64) string { return d }})
		}
	}
	return out, nil
}
