package server

// Database refresh (app/dbrefresh.go): a database's "refresh" names
// another database of the project; on its schedule, or on demand (POST
// /api/addons/{id}/refresh), a loop restores the source's latest backup into
// it with the normal restore job, the way preview data fills a preview
// (previewdata.go). The run lives in flotila/db-refresh/<db>: waiting
// (the source's newest backup, the database healthy, the linked apps
// paused with stop_apps), restoring, masking (the source's rules, with
// mask), then succeeded or failed; the apps it paused are resumed either
// way. Each step holds the run's lease, so one replica advances it. A
// database in a protected environment is never a target: its data is
// what the protection is for.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	refreshLease = 3 * time.Minute  // a step (the snapshot listing waits up to 90 s)
	refreshWait  = 20 * time.Minute // for the database to be healthy, the backups to be listed
	refreshLimit = 3 * time.Hour    // for the whole refresh
)

var (
	errRefreshRunning = errors.New("a refresh of this database is running")
	errRefreshBusy    = errors.New("another replica advances the refresh")
)

// refreshBy is who a refresh's pauses are recorded as (App.Paused.By).
func refreshBy(db string) string { return "refresh:" + db }

// refreshProtected refuses a database of a protected environment.
func (s *Server) refreshProtected(d *app.Database) error {
	p, err := s.store.GetProject(d.Project)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	} else if err != nil {
		return err
	}
	if p.ProtectionOf(d.Environment) != nil {
		return fmt.Errorf("refresh: environment %s of project %s is protected; a refresh would replace its data", d.Environment, d.Project)
	}
	return nil
}

// checkRefresh is putDB's check of a database's refresh: who may set it,
// the target's environment and the source. code is the HTTP status.
func (s *Server) checkRefresh(r *http.Request, d, old *app.Database) (int, error) {
	rf := d.Refresh
	if rf == nil {
		return 0, nil
	}
	// It copies another environment's data here: the project's admin
	// sets or changes it (a deployer's save that keeps it passes).
	if (old == nil || !reflect.DeepEqual(old.Refresh, rf)) && !who(r).roleIn(d.Project).Allows(auth.Admin) {
		return 403, errors.New("refresh: setting or changing a refresh needs the project's admin (it copies another database's data into this one)")
	}
	if err := s.refreshProtected(d); err != nil {
		return 422, err
	}
	src, err := s.store.GetDB(rf.From)
	if errors.Is(err, store.ErrNotFound) {
		return 422, fmt.Errorf("refresh.from: no database %s", rf.From)
	} else if err != nil {
		return 500, err
	}
	if err := refreshSourceErr(d, src); err != nil {
		return 422, err
	}
	if src.Backup == nil {
		return 422, fmt.Errorf("refresh.from: %s has no backup schedule; a refresh restores its latest backup", src.ID)
	}
	return 0, nil
}

// refreshSourceErr: the source fits the target (checked on save and
// again when a refresh starts).
func refreshSourceErr(d, src *app.Database) error {
	switch {
	case src.Project != d.Project:
		return fmt.Errorf("refresh.from: %s is not in project %s", src.ID, d.Project)
	case src.Kind != d.Kind:
		return fmt.Errorf("refresh.from: %s is %s, this database %s", src.ID, src.Kind, d.Kind)
	case d.Refresh != nil && d.Refresh.Mask && len(src.Masking) == 0:
		return fmt.Errorf("refresh.mask: %s has no masking rules", src.ID)
	}
	return nil
}

// newRefreshRun is a run of d's refresh, started by by.
func newRefreshRun(d *app.Database, by string, now time.Time) *store.RefreshRun {
	return &store.RefreshRun{ID: maintID(), Source: d.Refresh.From, By: by, Mask: d.Refresh.Mask, StopApps: d.Refresh.StopApps,
		Status: "waiting", Started: now}
}

// refreshView is GET /api/addons/{name}/refresh.
type refreshView struct {
	Refresh   *app.DBRefresh     `json:"refresh"`
	Next      time.Time          `json:"next,omitzero"`
	Protected bool               `json:"protected,omitempty"`
	Running   *store.RefreshRun  `json:"running,omitempty"`
	Runs      []store.RefreshRun `json:"runs"`
}

// getRefresh: GET /api/addons/{name}/refresh, the setting, the next
// scheduled run and the runs.
func (s *Server) getRefresh(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	v := refreshView{Refresh: d.Refresh, Next: d.Refresh.Next(time.Now()), Runs: []store.RefreshRun{}}
	v.Protected = s.refreshProtected(d) != nil
	if m, err := s.store.GetRefresh(d.ID); err == nil {
		v.Running = m.Running
		v.Runs = append(v.Runs, m.Runs...)
	}
	writeJSON(w, v)
}

// postRefresh: POST /api/addons/{name}/refresh starts a refresh now; the
// loop advances it (202).
func (s *Server) postRefresh(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	io.Copy(io.Discard, io.LimitReader(r.Body, 1<<12)) // no fields
	if d.Refresh == nil {
		httpErr(w, 422, errors.New("the database has no refresh (set refresh.from in its settings)"))
		return
	}
	if err := s.refreshProtected(d); err != nil {
		httpErr(w, 422, err)
		return
	}
	now := time.Now().UTC()
	var run *store.RefreshRun
	_, err := s.store.UpdateRefresh(d.ID, func(m *store.DBRefresh) error {
		if m.Running != nil {
			return errRefreshRunning
		}
		run = newRefreshRun(d, who(r).Name, now)
		m.Running = run
		return nil
	})
	switch {
	case errors.Is(err, errRefreshRunning):
		httpErr(w, 409, err)
		return
	case err != nil:
		httpErr(w, 500, err)
		return
	}
	slog.Info("db refresh queued", "db", d.ID, "from", run.Source, "by", run.By)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]any{"addon": d.ID, "running": run})
}

// DBRefresh runs the schedules and advances the refreshes until ctx ends.
func (s *Server) DBRefresh(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("db-refresh", func() { s.refreshOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) refreshOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	names, err := s.store.ListDBs()
	if err != nil {
		slog.Warn("refresh: list databases", "err", err)
		return
	}
	for _, n := range names {
		if d, err := s.store.GetDB(n); err == nil && d.Refresh.ScheduleOf() != "" && d.Move == nil && !s.projectArchived(d.Project) {
			s.refreshSchedule(d, now)
		}
	}
	recs, err := s.store.ListRefresh()
	if err != nil {
		slog.Warn("refresh: list records", "err", err)
		return
	}
	for _, m := range recs {
		d, err := s.store.GetDB(m.DB)
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.dropRefresh(m.DB) // deleted (deleteDB drops it; a crash may not)
			continue
		case err != nil:
			continue
		}
		if sched := d.Refresh.ScheduleOf(); sched == "" && m.Schedule != "" {
			s.store.UpdateRefresh(d.ID, func(m *store.DBRefresh) error {
				if m.Schedule == "" {
					return store.ErrNoChange
				}
				m.Schedule, m.LastScheduled = "", time.Time{}
				return nil
			})
		}
		if m.Running != nil && !s.dbArchived(d) {
			s.refreshAdvance(d, now)
		}
	}
}

// refreshSchedule starts d's scheduled refresh when one is due.
func (s *Server) refreshSchedule(d *app.Database, now time.Time) {
	sched := d.Refresh.ScheduleOf()
	_, err := s.store.UpdateRefresh(d.ID, func(m *store.DBRefresh) error {
		if sched != m.Schedule {
			// A new or changed schedule starts now: its first run is the
			// next time it names, not one it would have run in the past.
			m.Schedule, m.LastScheduled = sched, now
			return nil
		}
		due := d.Refresh.Due(m.LastScheduled, now)
		if due.IsZero() || m.Running != nil {
			return store.ErrNoChange // a running one: the time waits for it
		}
		m.LastScheduled, m.Running = due, newRefreshRun(d, "schedule", now)
		return nil
	})
	if err != nil {
		slog.Warn("refresh: schedule", "db", d.ID, "err", err)
	}
}

// refreshAdvance takes the running refresh's lease, advances it one step
// and writes what changed.
func (s *Server) refreshAdvance(d *app.Database, now time.Time) {
	m, err := s.store.UpdateRefresh(d.ID, func(m *store.DBRefresh) error {
		r := m.Running
		if r == nil {
			return store.ErrNoChange
		}
		if r.Owner != replicaID && now.Before(r.LeaseUntil) {
			return errRefreshBusy
		}
		r.Owner, r.LeaseUntil = replicaID, now.Add(refreshLease)
		return nil
	})
	if err != nil || m.Running == nil {
		return
	}
	run := *m.Running
	// save writes the run as it is now (lease extended by the step).
	save := func(fin bool) error {
		_, err := s.store.UpdateRefresh(d.ID, func(m *store.DBRefresh) error {
			if m.Running == nil || m.Running.ID != run.ID {
				return store.ErrNoChange // removed meanwhile
			}
			r := run
			m.Running = &r
			if fin {
				m.Finish(r.Finished, r.Status, r.Reason)
			}
			return nil
		})
		return err
	}
	fin := s.refreshStep(d, &run, save, now)
	if !fin {
		run.LeaseUntil = time.Time{}
	}
	if err := save(fin); err != nil {
		slog.Warn("refresh: state not written", "db", d.ID, "err", err)
	}
}

// refreshStep advances one run; safe to repeat. It reports whether the
// run finished (run.Status succeeded or failed).
func (s *Server) refreshStep(d *app.Database, run *store.RefreshRun, save func(bool) error, now time.Time) bool {
	finish := func(status, reason string) bool {
		if msg := s.resumeRefreshApps(d.ID, run.Paused); msg != "" {
			if status == "succeeded" {
				status = "failed"
			}
			reason = strings.TrimPrefix(reason+"; "+msg, "; ")
		}
		run.Status, run.Reason, run.Finished = status, reason, now
		slog.Info("db refresh: "+status, "db", d.ID, "from", run.Source, "reason", reason)
		return true
	}
	if now.After(run.Started.Add(refreshLimit)) {
		return finish("failed", "not done within "+refreshLimit.String())
	}
	late := now.After(run.Started.Add(refreshWait))
	switch run.Status {
	case "waiting":
		return s.refreshStart(d, run, save, late, now, finish)
	case "restoring":
		v, _ := s.restoreState(d.ID)
		switch {
		case v == nil:
			return false
		case v.ID != run.RestoreID:
			return finish("failed", "another restore of the database replaced the refresh's restore "+run.RestoreID)
		case v.Status != "succeeded" && v.Status != "failed":
			return false
		}
		run.Restored = v.Status
		if !run.Mask {
			if v.Status == "failed" {
				return finish("failed", "the restore failed (the database's Backups tab has its log)")
			}
			return finish("succeeded", "")
		}
		// The source's rules run after a failed restore too: whatever it
		// wrote is real data.
		run.Status = "masking"
		fallthrough
	case "masking":
		return s.refreshMask(d, run, save, finish)
	}
	return finish("failed", "unknown state "+run.Status)
}

// refreshStart checks the source and the target, pauses the linked apps
// (stop_apps) and starts the restore of the source's newest backup.
func (s *Server) refreshStart(d *app.Database, run *store.RefreshRun, save func(bool) error, late bool, now time.Time, finish func(string, string) bool) bool {
	if err := s.refreshProtected(d); err != nil {
		return finish("failed", err.Error())
	}
	src, err := s.store.GetDB(run.Source)
	if errors.Is(err, store.ErrNotFound) {
		return finish("failed", "the source database "+run.Source+" does not exist")
	} else if err != nil {
		return false
	}
	probe := *d
	probe.Refresh = &app.DBRefresh{From: run.Source, Mask: run.Mask}
	if err := refreshSourceErr(&probe, src); err != nil {
		return finish("failed", err.Error())
	}
	if cur, _ := s.restoreState(d.ID); cur != nil && (cur.Status == "running" || cur.Status == "queued" && now.Sub(cur.submitted) < 5*time.Minute) {
		run.Reason = "waiting for the restore " + cur.ID + " in progress"
		return false
	}
	if !s.dbHealthy(d.ID) {
		if late {
			return finish("failed", "the database was not healthy within "+refreshWait.String())
		}
		run.Reason = "waiting for the database to be healthy"
		return false
	}
	snaps, _, err := s.listSnapshots(run.Source)
	if err != nil {
		if strings.Contains(err.Error(), "specify repository location") {
			return finish("failed", "no backup repository is configured, so there is no backup of "+run.Source)
		}
		run.Reason = "listing backups: " + firstLine(err.Error())
		if late {
			return finish("failed", run.Reason)
		}
		return false
	}
	if len(snaps) == 0 {
		return finish("failed", "no backup of "+run.Source+" yet")
	}
	newest := snaps[0]
	run.Snapshot, run.SnapshotTime = newest.ShortID, newest.Time.UTC()
	if run.StopApps {
		paused, err := s.pauseRefreshApps(d.ID, now)
		run.Paused = append(run.Paused, paused...)
		if err != nil {
			return finish("failed", "pausing the linked apps: "+err.Error())
		}
		// Recorded before the restore starts: a crash after it still
		// resumes them.
		if len(paused) > 0 {
			run.LeaseUntil = time.Now().UTC().Add(refreshLease)
			if err := save(false); err != nil {
				slog.Warn("refresh: paused apps not recorded", "db", d.ID, "err", err)
			}
		}
	}
	pw, err := s.store.DBPassword(d.ID)
	if err != nil {
		return false
	}
	id, _, err := s.beginRestore(d.ID, newest.ID, map[string]string{"PASSWORD": pw},
		func(id string) *api.Job { return render.RestoreJob(d, id, newest.ID, run.Mask, false) })
	if err != nil {
		run.Reason = "starting the restore: " + firstLine(err.Error())
		if late {
			return finish("failed", run.Reason)
		}
		return false
	}
	run.Status, run.Reason, run.RestoreID = "restoring", "", id
	s.resetBackupStats(d.ID, "refresh")
	return false
}

// refreshMask runs the source's masking rules on the database; the lease
// covers the longest masking.
func (s *Server) refreshMask(d *app.Database, run *store.RefreshRun, save func(bool) error, finish func(string, string) bool) bool {
	run.LeaseUntil = time.Now().UTC().Add(maskLease)
	if err := save(false); err != nil {
		return false
	}
	src, err := s.store.GetDB(run.Source)
	if err != nil {
		return finish("failed", "masking: the source "+run.Source+" is gone, so its rules are unknown; the copy is NOT masked")
	}
	ctx, cancel := context.WithTimeout(context.Background(), maskTimeout)
	defer cancel()
	if err := s.applyMasking(ctx, d, src.Masking); err != nil {
		return finish("failed", "masking failed: "+firstLine(err.Error()))
	}
	run.Masked = len(src.Masking)
	if run.Restored == "failed" {
		return finish("failed", "the restore failed (the database's Backups tab has its log)")
	}
	return finish("succeeded", "")
}

// pauseRefreshApps pauses the apps linked to db that run; the ones it
// paused are returned (also on an error).
func (s *Server) pauseRefreshApps(db string, now time.Time) ([]string, error) {
	apps, err := s.linkedApps(db)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range apps {
		_, err := s.pause(id, refreshBy(db), false, now)
		switch {
		case errors.Is(err, errPaused):
			continue // paused by someone else: stays so
		case err != nil:
			return out, fmt.Errorf("%s: %w", id, err)
		}
		out = append(out, id)
	}
	return out, nil
}

// resumeRefreshApps resumes the apps a refresh paused that are still
// paused by it; what failed, as a sentence ("" if nothing).
func (s *Server) resumeRefreshApps(db string, ids []string) string {
	var bad []string
	for _, id := range ids {
		a, err := s.store.Get(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			bad = append(bad, id+": "+err.Error())
			continue
		}
		if a.Paused == nil || a.Paused.By != refreshBy(db) {
			continue // resumed, or paused again by someone
		}
		if _, err := s.resume(id, refreshBy(db), time.Now().UTC()); err != nil && !errors.Is(err, errNotPaused) {
			bad = append(bad, id+": "+err.Error())
		}
	}
	if len(bad) == 0 {
		return ""
	}
	return "resuming the apps failed (resume them on their pages): " + strings.Join(bad, "; ")
}

// dropRefresh removes a database's refresh record, resuming the apps a
// running refresh paused.
func (s *Server) dropRefresh(db string) {
	if m, err := s.store.GetRefresh(db); err == nil && m.Running != nil {
		if msg := s.resumeRefreshApps(db, m.Running.Paused); msg != "" {
			slog.Warn("refresh: "+msg, "db", db)
		}
	}
	if err := s.store.DeleteRefresh(db); err != nil {
		slog.Warn("refresh: delete record", "db", db, "err", err)
	}
}

// refreshEvents are the refreshes that finished since from
// (db_refreshed, db_refresh_failed).
func (s *Server) refreshEvents(from time.Time, project map[string]string) []event {
	recs, err := s.store.ListRefresh()
	if err != nil {
		return nil
	}
	var out []event
	for _, m := range recs {
		for _, run := range m.Runs {
			if run.Finished.Before(from) {
				continue
			}
			out = append(out, refreshEvent(m.DB, project[m.DB], run))
		}
	}
	return out
}

func refreshEvent(db, project string, run store.RefreshRun) event {
	e := event{Key: "refresh/" + db + "/" + run.ID, Event: "db_refreshed", Name: db, Project: project, Time: run.Finished}
	by := ""
	if run.By != "schedule" {
		by = " (started by " + run.By + ")"
	}
	if run.Status == "succeeded" {
		e.Detail = "refreshed from " + run.Source
		if run.Snapshot != "" {
			e.Detail += "'s backup " + run.Snapshot + " of " + run.SnapshotTime.Format(time.RFC3339)
		}
		if run.Masked > 0 {
			e.Detail += fmt.Sprintf("; %d masking rules ran", run.Masked)
		}
		e.Detail += by
		return e
	}
	e.Event, e.Detail = "db_refresh_failed", "the refresh from "+run.Source+" failed"+by+": "+run.Reason
	if len(run.Paused) > 0 && !strings.Contains(run.Reason, "resuming") {
		e.Detail += "; the paused apps were resumed (" + strings.Join(run.Paused, ", ") + ")"
	}
	return e
}
