package server

// Minor version updates (app/dbupdates.go): a database's "updates" has a
// loop look in the registry for the newest tag of the database's series
// (the same major: postgres 16.x, mysql 8.4.x, redis 7.x) every
// updateCheckEvery, record it in flotila/db-updates/<db> and notify
// db_update_available once per tag. With minor "apply", an update starts
// when the maintenance window opens (one try per tag: a failed one waits
// for a newer tag or a manual start); POST /api/addons/{id}/update starts
// one now. An update forces the database's backup job and waits for it
// (pre-update backup), moves the replicas to the new tag first (a database
// with replicas: Database.Updating renders their groups with it), then the
// primary, each time waiting for the deployment of exactly the job version
// it registered. A failed deployment (Nomad reverts it) puts the old tag
// back in the record. Each step holds the run's lease, so one replica
// advances it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	updateCheckEvery = 6 * time.Hour    // registry look per database
	updateLease      = 2 * time.Minute  // one step
	updateWait       = 20 * time.Minute // for the database to be healthy
	updateBackupWait = 2 * time.Hour    // for the pre-update backup
	updateStepLimit  = 45 * time.Minute // for a deployment to finish
	updateLimit      = 4 * time.Hour    // for the whole update
	// updateMinLeft: an update does not start in the last minutes of a
	// window.
	updateMinLeft = 10 * time.Minute
)

var (
	errUpdateRunning = errors.New("an update of this database is running")
	errUpdateBusy    = errors.New("another replica advances the update")
)

// dbTagsFor lists the tags of a database image's repository (s.dbTags in
// tests, else the registry with the stored credentials).
func (s *Server) dbTagsFor(ctx context.Context, image string) ([]string, error) {
	if s.dbTags != nil {
		return s.dbTags(ctx, image)
	}
	return s.registryClient().Tags(ctx, image)
}

// updateView is GET /api/addons/{name}/update.
type updateView struct {
	Updates     *app.DBUpdates      `json:"updates"`
	Mode        string              `json:"mode"`
	Version     string              `json:"version"`
	Series      int                 `json:"series"` // leading numbers that stay
	Unsupported string              `json:"unsupported,omitempty"`
	Checked     time.Time           `json:"checked,omitzero"`
	Available   string              `json:"available,omitempty"`
	Found       time.Time           `json:"found,omitzero"`
	Detail      string              `json:"detail,omitempty"`
	Error       bool                `json:"error,omitempty"`
	Window      *app.FreezeState    `json:"window,omitempty"`      // open now
	NextWindow  *app.FreezeState    `json:"next_window,omitempty"` // the next to open
	Protected   bool                `json:"protected,omitempty"`
	Running     *store.UpdateRun    `json:"running,omitempty"`
	Runs        []store.UpdateRun   `json:"runs"`
	Updating    *app.DBMemberUpdate `json:"updating,omitempty"`
}

// getDBUpdate: GET /api/addons/{name}/update[?check=true], the setting, the
// newest tag of the series (looked up now with check) and the updates.
func (s *Server) getDBUpdate(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	now := time.Now().UTC()
	var m *store.DBUpdate
	if r.URL.Query().Get("check") == "true" && s.writable() == nil {
		var err error
		if m, err = s.updateCheck(r.Context(), d, now, true); err != nil {
			httpErr(w, 500, err)
			return
		}
	} else if rec, err := s.store.GetDBUpdate(d.ID); err == nil {
		m = rec
	} else {
		httpErr(w, 500, err)
		return
	}
	v := updateView{Updates: d.Updates, Mode: d.UpdatesMode(), Version: d.Version, Series: app.MinorSeries(d.Kind),
		Unsupported: d.UpdatesUnsupported(), Running: m.Running, Runs: []store.UpdateRun{}, Updating: d.Updating}
	v.Runs = append(v.Runs, m.Runs...)
	if m.Current == d.Version {
		v.Checked, v.Available, v.Found, v.Detail, v.Error = m.Checked, m.Available, m.Found, m.Detail, m.Error
	}
	if d.Updates != nil {
		v.Window, v.NextWindow = d.Updates.Window.At(now)
	}
	v.Protected = s.updateProtected(d)
	writeJSON(w, v)
}

// updateProtected: the database is in a protected environment.
func (s *Server) updateProtected(d *app.Database) bool {
	p, err := s.store.GetProject(d.Project)
	return err == nil && p.ProtectionOf(d.Environment) != nil
}

type updateReq struct {
	// Version: the tag to move to (default: the newest of the series).
	Version string `json:"version"`
}

// postDBUpdate: POST /api/addons/{name}/update {"version"} starts an update
// now; the loop advances it (202).
func (s *Server) postDBUpdate(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	var body updateReq
	if b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<12)); len(strings.TrimSpace(string(b))) > 0 {
		if err := json.Unmarshal(b, &body); err != nil {
			httpErr(w, 400, errors.New(`body must be {"version": "<tag>"} or empty`))
			return
		}
	}
	body.Version = strings.TrimSpace(body.Version)
	if s.updateProtected(d) && !who(r).roleIn(d.Project).Allows(auth.Admin) {
		httpErr(w, 403, fmt.Errorf("environment %s is protected: updating its database needs the project's admin", d.Environment))
		return
	}
	switch {
	case d.Restoring() || d.Upgrading():
		httpErr(w, 409, errors.New("the database is still being filled; wait for it"))
		return
	case d.UpdatesUnsupported() != "":
		httpErr(w, 422, errors.New(d.UpdatesUnsupported()))
		return
	}
	to := body.Version
	if to == "" {
		m, err := s.updateCheck(r.Context(), d, time.Now().UTC(), true)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if m.Error {
			httpErr(w, 502, errors.New("listing the image's tags: "+m.Detail))
			return
		}
		if m.Available == "" {
			msg := "no newer tag of the series than " + d.Version
			if m.Detail != "" {
				msg = m.Detail
			}
			httpErr(w, 409, errors.New(msg))
			return
		}
		to = m.Available
	} else if !app.InSeries(d, to, s.dbUpdateSameTag) {
		httpErr(w, 422, fmt.Errorf("version %q: a newer tag of the same series and form as %s (a new major goes through POST /api/addons/%s/upgrade)", to, d.Version, d.ID))
		return
	} else {
		// A typo would fail only after the image pull: the tag must exist.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		tags, err := s.dbTagsFor(ctx, d.Image())
		cancel()
		if err != nil {
			httpErr(w, 502, fmt.Errorf("listing the image's tags: %s", firstLine(err.Error())))
			return
		}
		if !slices.Contains(tags, to) {
			httpErr(w, 422, fmt.Errorf("version %q: the registry has no such tag of %s", to, app.Kinds[d.Kind].Image))
			return
		}
	}
	now := time.Now().UTC()
	var run *store.UpdateRun
	_, err := s.store.UpdateDBUpdate(d.ID, func(m *store.DBUpdate) error {
		if m.Running != nil {
			return errUpdateRunning
		}
		run = newUpdateRun(d, to, who(r).Name, now)
		m.Running = run
		return nil
	})
	switch {
	case errors.Is(err, errUpdateRunning):
		httpErr(w, 409, err)
		return
	case err != nil:
		httpErr(w, 500, err)
		return
	}
	slog.Info("db update queued", "db", d.ID, "from", run.From, "to", run.To, "by", run.By)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]any{"addon": d.ID, "running": run})
}

func newUpdateRun(d *app.Database, to, by string, now time.Time) *store.UpdateRun {
	return &store.UpdateRun{ID: maintID(), From: d.Version, To: to, By: by, Status: "waiting", Started: now}
}

// updateCheck looks up the newest tag of d's series, unless it was looked
// up for this tag within updateCheckEvery (force: now). The record as
// written is returned.
func (s *Server) updateCheck(ctx context.Context, d *app.Database, now time.Time, force bool) (*store.DBUpdate, error) {
	claimed := false
	m, err := s.store.UpdateDBUpdate(d.ID, func(m *store.DBUpdate) error {
		if !force && m.Current == d.Version && now.Sub(m.Checked) < updateCheckEvery {
			return store.ErrNoChange
		}
		// Claimed: another replica sees it checked and waits.
		m.Checked, claimed = now, true
		return nil
	})
	if err != nil || !claimed {
		return m, err
	}
	var target, why string
	failed := false
	if why = d.UpdatesUnsupported(); why == "" {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		tags, err := s.dbTagsFor(cctx, d.Image())
		cancel()
		if err != nil {
			why, failed = firstLine(err.Error()), true
		} else {
			target, why = app.MinorTarget(d, tags)
		}
	}
	notify := d.UpdatesMode() != app.UpdatesOff
	return s.store.UpdateDBUpdate(d.ID, func(m *store.DBUpdate) error {
		if failed && m.Current == d.Version && m.Available != "" {
			// A registry hiccup keeps what was found.
			m.Detail, m.Error = why, true
			return nil
		}
		if target != m.Available || m.Current != d.Version {
			m.Found = time.Time{}
			if target != "" {
				m.Found = now
			}
		}
		m.Current, m.Available, m.Detail, m.Error = d.Version, target, why, failed
		if target != "" && notify && m.Notified != target {
			m.Notified = target
		}
		return nil
	})
}

// DBUpdates checks the registry, starts the updates the windows allow and
// advances the running ones until ctx ends.
func (s *Server) DBUpdates(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("db-updates", func() { s.updatesOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) updatesOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	names, err := s.store.ListDBs()
	if err != nil {
		slog.Warn("db updates: list databases", "err", err)
		return
	}
	for _, n := range names {
		d, err := s.store.GetDB(n)
		if err != nil || d.UpdatesMode() == app.UpdatesOff || d.Restoring() || d.Upgrading() || d.Move != nil || s.projectArchived(d.Project) {
			continue
		}
		if _, err := s.updateCheck(ctx, d, now, false); err != nil {
			slog.Warn("db updates: check", "db", d.ID, "err", err)
			continue
		}
		if d.UpdatesMode() == app.UpdatesApply {
			s.updateWindowStart(d, now)
		}
	}
	recs, err := s.store.ListDBUpdates()
	if err != nil {
		slog.Warn("db updates: list records", "err", err)
		return
	}
	for _, m := range recs {
		d, err := s.store.GetDB(m.DB)
		switch {
		case errors.Is(err, store.ErrNotFound):
			if err := s.store.DeleteDBUpdate(m.DB); err != nil { // deleteDB drops it; a crash may not
				slog.Warn("db updates: delete record", "db", m.DB, "err", err)
			}
			continue
		case err != nil:
			continue
		}
		if m.Running != nil && !s.dbArchived(d) {
			s.updateAdvance(d, now)
		}
	}
}

// updateWindowStart starts the update to the available tag when d's
// window is open (not again for a tag whose update failed).
func (s *Server) updateWindowStart(d *app.Database, now time.Time) {
	cur, _ := d.Updates.Window.At(now)
	if cur == nil || cur.Until.Sub(now) < updateMinLeft {
		return
	}
	started := false
	_, err := s.store.UpdateDBUpdate(d.ID, func(m *store.DBUpdate) error {
		if m.Running != nil || m.Available == "" || m.Current != d.Version || m.FailedTo(m.Available) || !app.InSeries(d, m.Available, false) {
			return store.ErrNoChange
		}
		m.Running, started = newUpdateRun(d, m.Available, "window", now), true
		return nil
	})
	if err != nil {
		slog.Warn("db updates: start", "db", d.ID, "err", err)
	} else if started {
		slog.Info("db update started in the window", "db", d.ID, "from", d.Version)
	}
}

// updateAdvance takes the running update's lease, advances it one step
// and writes what changed.
func (s *Server) updateAdvance(d *app.Database, now time.Time) {
	m, err := s.store.UpdateDBUpdate(d.ID, func(m *store.DBUpdate) error {
		r := m.Running
		if r == nil {
			return store.ErrNoChange
		}
		if r.Owner != replicaID && now.Before(r.LeaseUntil) {
			return errUpdateBusy
		}
		r.Owner, r.LeaseUntil = replicaID, now.Add(updateLease)
		return nil
	})
	if err != nil || m.Running == nil {
		return
	}
	run := *m.Running
	fin := s.updateStep(d, &run, now)
	if !fin {
		run.LeaseUntil = time.Time{}
	}
	_, err = s.store.UpdateDBUpdate(d.ID, func(m *store.DBUpdate) error {
		if m.Running == nil || m.Running.ID != run.ID {
			return store.ErrNoChange // removed meanwhile
		}
		r := run
		m.Running = &r
		if fin {
			m.Finish(r.Finished, r.Status, r.Reason)
			if r.Status == "succeeded" {
				m.Checked = time.Time{} // the new tag's series is looked up again
			}
		}
		return nil
	})
	if err != nil {
		slog.Warn("db updates: state not written", "db", d.ID, "err", err)
	}
}

// updateStep advances one update; safe to repeat. It reports whether the
// update finished (run.Status succeeded or failed).
func (s *Server) updateStep(d *app.Database, run *store.UpdateRun, now time.Time) bool {
	finish := func(status, reason string) bool {
		run.Status, run.Reason, run.Finished = status, reason, now
		slog.Info("db update: "+status, "db", d.ID, "from", run.From, "to", run.To, "reason", reason)
		return true
	}
	fail := func(reason string) bool {
		if run.Status == "replicas" || run.Status == "updating" {
			if err := s.updateRevert(d.ID, run); err != nil {
				reason += "; putting " + run.From + " back failed: " + err.Error()
			} else {
				run.Reverted = true
				reason += "; the database runs " + run.From + " again"
			}
		}
		return finish("failed", reason)
	}
	if now.After(run.Started.Add(updateLimit)) {
		return fail("not done within " + updateLimit.String())
	}
	switch run.Status {
	case "waiting":
		switch {
		case d.Restoring() || d.Upgrading():
			return finish("failed", "the database is being filled by a restore or an upgrade")
		case d.Version == run.To && run.From != run.To:
			return finish("succeeded", "the database runs "+run.To+" already")
		case d.Version != run.From:
			return finish("failed", "the database's version changed to "+d.Version+" meanwhile")
		}
		if !s.dbHealthy(d.ID) {
			if now.After(run.Started.Add(updateWait)) {
				return finish("failed", "the database was not healthy within "+updateWait.String()+"; nothing was changed")
			}
			run.Reason = "waiting for the database to be healthy"
			return false
		}
		if d.Backup != nil {
			if _, _, err := s.nomad.Jobs().PeriodicForce(render.BackupJobID(d.ID), sysW); err != nil {
				run.Reason = "starting the pre-update backup: " + firstLine(err.Error())
				if now.After(run.Started.Add(updateWait)) {
					return finish("failed", run.Reason+"; nothing was changed")
				}
				return false
			}
			run.Status, run.Backup, run.StepStarted, run.Reason = "backing_up", render.BackupJobID(d.ID), now, ""
			return false
		}
		return s.updateApply(d.ID, run, now, fail)
	case "backing_up":
		done, err := s.forcedDone([]string{run.Backup}, run.StepStarted)
		switch {
		case err != nil:
			return finish("failed", "pre-update backup: "+err.Error())
		case !done && now.After(run.StepStarted.Add(updateBackupWait)):
			return finish("failed", "the pre-update backup did not finish within "+updateBackupWait.String()+"; nothing was changed")
		case !done:
			run.Reason = "waiting for the pre-update backup"
			return false
		}
		return s.updateApply(d.ID, run, now, fail)
	case "replicas", "updating":
		switch st := s.deployState(d.ID, run.JobVersion); st {
		case "successful":
		case "failed":
			what := "the primary"
			if run.Status == "replicas" {
				what = "the replicas"
			} else if !d.HA() {
				what = "the database"
			}
			return fail(fmt.Sprintf("the deployment of %s with %s failed (Nomad reverted it)", what, run.To))
		default:
			if now.After(run.StepStarted.Add(updateStepLimit)) {
				return fail("the deployment did not finish within " + updateStepLimit.String())
			}
			run.Reason = "waiting for the deployment of job version " + fmt.Sprint(run.JobVersion)
			return false
		}
		if run.Status == "replicas" {
			if why := s.mongoNotReady(d); why != "" {
				if now.After(run.StepStarted.Add(updateStepLimit)) {
					return fail(why)
				}
				run.Reason = "waiting: " + why
				return false
			}
			return s.updateApply(d.ID, run, now, fail)
		}
		return finish("succeeded", "")
	}
	return finish("failed", "unknown state "+run.Status)
}

// updateApply registers the next step: the replicas (a database with
// replicas, first), else the primary or the only member.
func (s *Server) updateApply(id string, run *store.UpdateRun, now time.Time, fail func(string) bool) bool {
	d, err := s.store.GetDB(id)
	if err != nil {
		run.Reason = "reading the database: " + err.Error()
		return false
	}
	if next := nextUpdateMembers(d, run); len(next) > 0 {
		d.Updating = &app.DBMemberUpdate{Version: run.To, Members: next}
		run.Status = "replicas"
	} else {
		d.Version, d.Updating = run.To, nil
		run.Status = "updating"
	}
	v, err := s.registerDB(d)
	if err != nil {
		return fail("registering the job: " + firstLine(err.Error()))
	}
	run.JobVersion, run.StepStarted, run.Reason = v, now, ""
	slog.Info("db update: "+run.Status, "db", id, "to", run.To, "job_version", v)
	return false
}

// nextUpdateMembers are the members that run the new tag after the next
// step, none when only the primary is left: all replicas at once, but
// MongoDB's one by one (two of three down leave no primary).
func nextUpdateMembers(d *app.Database, run *store.UpdateRun) []int {
	if !d.HA() || d.Kind != "mongodb" && run.Status == "replicas" {
		return nil
	}
	if d.Kind != "mongodb" {
		return d.ReplicaMembers()
	}
	var done []int
	if run.Status == "replicas" && d.Updating != nil {
		done = d.Updating.Members
	}
	for _, m := range d.ReplicaMembers() {
		if !slices.Contains(done, m) {
			return append(slices.Clone(done), m)
		}
	}
	return nil
}

// updateRevert puts the update's old tag back into the record and the job.
func (s *Server) updateRevert(id string, run *store.UpdateRun) error {
	d, err := s.store.GetDB(id)
	if err != nil {
		return err
	}
	d.Version, d.Updating = run.From, nil
	_, err = s.registerDB(d)
	return err
}

// registerDB stores d and registers its job; the job's version after it.
func (s *Server) registerDB(d *app.Database) (uint64, error) {
	if err := s.store.PutDB(d); err != nil {
		return 0, err
	}
	return s.registerJobOf(d)
}

// registerJobOf registers d's job; the job's version after it.
func (s *Server) registerJobOf(d *app.Database) (uint64, error) {
	if _, _, err := s.nomad.Jobs().Register(render.DBJob(d), nil); err != nil {
		return 0, err
	}
	s.noteJob(defaultNS, d.ID, "db", d.ID)
	job, _, err := s.nomad.Jobs().Info(d.ID, nil)
	if err != nil {
		return 0, err
	}
	if job.Version == nil {
		return 0, errors.New("the job has no version")
	}
	return *job.Version, nil
}

// deployState is how the deployment of exactly the job's version ended:
// successful, failed or running (Nomad's auto-revert makes a newer version
// that may succeed; that is not this one).
func (s *Server) deployState(jobID string, version uint64) string {
	deps, _, err := s.nomad.Jobs().Deployments(jobID, false, nil)
	if err != nil {
		return "running"
	}
	for _, dep := range deps {
		if dep.JobVersion != version {
			continue
		}
		switch dep.Status {
		case api.DeploymentStatusSuccessful:
			return "successful"
		case api.DeploymentStatusFailed, api.DeploymentStatusCancelled:
			return "failed"
		}
		return "running"
	}
	// No deployment of the version (nothing in the groups changed):
	// stable once it ran.
	if job, _, err := s.nomad.Jobs().Info(jobID, nil); err == nil && job.Version != nil && *job.Version == version && job.Stable != nil && *job.Stable {
		return "successful"
	}
	return "running"
}

// dropDBUpdate removes a database's update record.
func (s *Server) dropDBUpdate(db string) {
	if err := s.store.DeleteDBUpdate(db); err != nil {
		slog.Warn("db updates: delete record", "db", db, "err", err)
	}
}

// updateEvents are the newer tags found and the updates that finished
// since from (db_update_available, db_updated, db_update_failed).
func (s *Server) updateEvents(from time.Time, project map[string]string) []event {
	recs, err := s.store.ListDBUpdates()
	if err != nil {
		return nil
	}
	var out []event
	for _, m := range recs {
		if m.Notified != "" && m.Notified == m.Available && !m.Found.Before(from) {
			out = append(out, event{Key: "dbupdate/" + m.DB + "/available/" + m.Notified, Event: "db_update_available", Name: m.DB,
				Project: project[m.DB], Time: m.Found,
				Detail: fmt.Sprintf("%s is available (running %s)", m.Notified, m.Current)})
		}
		for _, run := range m.Runs {
			if run.Finished.Before(from) {
				continue
			}
			out = append(out, updateEvent(m.DB, project[m.DB], run))
		}
	}
	return out
}

func updateEvent(db, project string, run store.UpdateRun) event {
	e := event{Key: "dbupdate/" + db + "/" + run.ID, Event: "db_updated", Name: db, Project: project, Time: run.Finished}
	by := " in the maintenance window"
	if run.By != "window" {
		by = " (started by " + run.By + ")"
	}
	if run.Status == "succeeded" {
		e.Detail = "updated from " + run.From + " to " + run.To + by
		if run.Backup != "" {
			e.Detail += " after a pre-update backup"
		}
		return e
	}
	e.Event, e.Detail = "db_update_failed", "the update from "+run.From+" to "+run.To+" failed"+by+": "+run.Reason
	return e
}
