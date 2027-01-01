package server

// Imports of external databases (app/dbimport.go): POST
// /api/addons/{id}/import with an external URL starts the import job
// (render.ImportJob) that dumps the source with the database's own client
// tools and loads the dump like a restore. The URL's password goes only
// into the job's own variable (nomad/jobs/flotila-import-<db>), which is
// removed when the import ends; the run in flotila/db-imports/<db> keeps
// the URL without it, and what the job printed is read back with the
// passwords replaced. A run: backing_up (the database's own backup first,
// when it has a schedule), waiting (the database healthy, no restore
// running), importing, then succeeded, failed or cancelled. Each step
// holds the run's lease, so one replica advances it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	importLease = 2 * time.Minute
	importWait  = 20 * time.Minute // for the backup, the database
	importLimit = 4 * time.Hour    // for the whole import
	importLog   = 60               // lines of output kept with a run
)

var (
	errImportRunning = errors.New("an import into this database is running")
	errImportBusy    = errors.New("another replica advances the import")
)

type importReq struct {
	URL string `json:"url"`
	// SkipBackup: no backup of the database before the import.
	SkipBackup bool `json:"skip_backup"`
	// Database: fill this one inside the add-on; "": its main one.
	Database string `json:"database"`
}

// importView is GET /api/addons/{name}/import.
type importView struct {
	Supported bool              `json:"supported"`
	Kind      string            `json:"kind"`
	Backups   bool              `json:"backups"` // the database has a backup schedule
	Running   *store.ImportRun  `json:"running,omitempty"`
	Runs      []store.ImportRun `json:"runs"`
}

// getImport: GET /api/addons/{name}/import, the import in progress (with
// its output so far) and the finished ones.
func (s *Server) getImport(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	v := importView{Supported: slices.Contains(app.ImportKinds, d.Kind), Kind: d.Kind, Backups: d.Backup != nil, Runs: []store.ImportRun{}}
	m, err := s.store.GetImports(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v.Running = m.Running
	v.Runs = append(v.Runs, m.Runs...)
	if v.Running != nil && v.Running.Status == "importing" {
		if _, al := s.importJob(d.ID, v.Running.ID); al != nil {
			run := *v.Running
			run.Log = s.importLogs(d.ID, al)
			v.Running = &run
		}
	}
	writeJSON(w, v)
}

// postImport: POST /api/addons/{name}/import starts an import; the loop
// advances it (202).
func (s *Server) postImport(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	var body importReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); err != nil {
		httpErr(w, 400, errors.New(`body must be {"url": "<the external database's URL>", "skip_backup": false}`))
		return
	}
	if !slices.Contains(app.ImportKinds, d.Kind) {
		httpErr(w, 422, fmt.Errorf("import is for %s databases, not %s", strings.Join(app.ImportKinds, ", "), d.Kind))
		return
	}
	src, err := app.ParseImportURL(d.Kind, body.URL)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	database := ""
	if body.Database != "" && body.Database != d.Name {
		if database, err = innerName(d, body.Database); err != nil {
			httpErr(w, 422, err)
			return
		}
		al, err := s.primaryAlloc(d)
		if err != nil {
			httpErr(w, 409, err)
			return
		}
		if s.askedDatabase(w, r, d, al, database) == nil {
			return
		}
	}
	// The import job runs on a node: a literal loopback, link-local or
	// metadata address or a cluster port is refused here (names resolve
	// there; netguard, docs/guide/hardening.md#outbound-requests).
	for _, h := range strings.Split(src.Hosts, ",") {
		if !strings.Contains(strings.TrimPrefix(h, "["), ":") || strings.HasSuffix(h, "]") {
			h = net.JoinHostPort(strings.Trim(h, "[]"), strconv.Itoa(src.Port))
		}
		if err := checkHostPort(netguard.Private, h); err != nil {
			httpErr(w, 422, fmt.Errorf("url: %w", err))
			return
		}
	}
	if d.Restoring() || d.Upgrading() {
		httpErr(w, 409, errors.New("the database is still being filled; wait for it"))
		return
	}
	if cur, _ := s.restoreState(d.ID); cur != nil && (cur.Status == "running" || cur.Status == "queued" && time.Since(cur.submitted) < 5*time.Minute) {
		httpErr(w, 409, fmt.Errorf("a restore of the database (%s) is running; wait for it", cur.ID))
		return
	}
	if rf, err := s.store.GetRefresh(d.ID); err == nil && rf.Running != nil {
		httpErr(w, 409, errors.New("a refresh of the database is running; wait for it"))
		return
	}
	pw, err := s.store.DBPassword(d.ID)
	if err != nil || pw == "" {
		httpErr(w, 500, fmt.Errorf("no password stored for %s", d.ID))
		return
	}
	now := time.Now().UTC()
	run := &store.ImportRun{ID: maintID(), Source: src.Redacted(), Database: database, By: who(r).Name, Status: "waiting", Started: now}
	_, err = s.store.UpdateImports(d.ID, func(m *store.DBImports) error {
		if m.Running != nil {
			return errImportRunning
		}
		r := *run
		m.Running = &r
		return nil
	})
	switch {
	case errors.Is(err, errImportRunning):
		httpErr(w, 409, err)
		return
	case err != nil:
		httpErr(w, 500, err)
		return
	}
	fail := func(code int, err error) {
		s.finishImport(d.ID, run.ID, "failed", err.Error())
		httpErr(w, code, err)
	}
	// The source's credentials: only in the job's own variable.
	env := src.Env(d.Kind)
	env["PASSWORD"] = pw
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.ImportJobID(d.ID)), env); err != nil {
		fail(500, fmt.Errorf("storing the import's credentials: %w", err))
		return
	}
	if d.Backup != nil && !body.SkipBackup {
		if _, _, err := s.nomad.Jobs().PeriodicForce(render.BackupJobID(d.ID), sysW); err != nil {
			fail(502, fmt.Errorf("pre-import backup: %w", err))
			return
		}
		run.Status, run.Backup = "backing_up", render.BackupJobID(d.ID)
		if _, err := s.store.UpdateImports(d.ID, func(m *store.DBImports) error {
			if m.Running == nil || m.Running.ID != run.ID {
				return store.ErrNoChange
			}
			m.Running.Status, m.Running.Backup = run.Status, run.Backup
			return nil
		}); err != nil {
			fail(500, err)
			return
		}
	}
	slog.Info("db import queued", "db", d.ID, "source", run.Source, "by", run.By)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]any{"addon": d.ID, "running": run})
}

// cancelImport: DELETE /api/addons/{name}/import stops the running import.
// A load already under way may have changed part of the data (postgres
// loads in one transaction, which the stop rolls back).
func (s *Server) cancelImport(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	m, err := s.store.GetImports(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if m.Running == nil {
		httpErr(w, 409, errors.New("no import of this database is running"))
		return
	}
	if err := s.purgeJob(render.ImportJobID(d.ID), sysW); err != nil {
		httpErr(w, 502, err)
		return
	}
	run := s.finishImport(d.ID, m.Running.ID, "cancelled", "cancelled by "+who(r).Name)
	writeJSON(w, map[string]any{"addon": d.ID, "run": run})
}

// finishImport ends the running import id (if it still runs) and removes
// the job's credentials; the finished run is returned.
func (s *Server) finishImport(db, id, status, reason string) *store.ImportRun {
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(render.ImportJobID(db)), nil); err != nil {
		slog.Warn("import: credentials not removed", "db", db, "err", err)
	}
	var out *store.ImportRun
	_, err := s.store.UpdateImports(db, func(m *store.DBImports) error {
		if m.Running == nil || m.Running.ID != id {
			return store.ErrNoChange
		}
		m.Finish(time.Now().UTC(), status, reason)
		r := m.Runs[0]
		out = &r
		return nil
	})
	if err != nil {
		slog.Warn("import: state not written", "db", db, "err", err)
	}
	if out != nil {
		slog.Info("db import: "+status, "db", db, "source", out.Source, "reason", reason)
	}
	return out
}

// importJob reads the import job of run id: "" (not there), running,
// succeeded or failed, and its allocation.
func (s *Server) importJob(db, id string) (string, *api.AllocationListStub) {
	jobID := render.ImportJobID(db)
	job, _, err := s.nomad.Jobs().Info(jobID, sysQ)
	if err != nil || job.Version == nil || job.Meta["flotila.import"] != id {
		return "", nil
	}
	allocs, _, _ := s.nomad.Jobs().Allocations(jobID, true, sysQ)
	for _, a := range allocs {
		if a.JobVersion != *job.Version {
			continue
		}
		switch {
		case a.ClientStatus == "pending" || a.ClientStatus == "running":
			return "running", a
		case a.ClientStatus == "complete" && !failed(a):
			return "succeeded", a
		default:
			return "failed", a
		}
	}
	return "running", nil
}

// importSecrets are the passwords in the job's variable ("" when it is
// gone: then no output may be shown).
func (s *Server) importSecrets(db string) []string {
	v, err := s.store.GetVar(render.SystemNamespace, store.EnvPath(render.ImportJobID(db)))
	if err != nil || v == nil {
		return nil
	}
	return []string{v["SRC_PASSWORD"], v["PASSWORD"]}
}

// importLogs is the job's output so far, the passwords replaced; nothing
// without the job's variable (the passwords to replace are unknown).
func (s *Server) importLogs(db string, al *api.AllocationListStub) string {
	secrets := s.importSecrets(db)
	if secrets == nil {
		return ""
	}
	var b strings.Builder
	for _, t := range []string{"fetch", "restore"} {
		b.WriteString(s.taskLogs(al, t))
	}
	return lastLines(app.RedactSecrets(b.String(), secrets...), importLog)
}

// DBImports advances the imports until ctx ends.
func (s *Server) DBImports(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("db-import", func() { s.importOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) importOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	recs, err := s.store.ListImports()
	if err != nil {
		slog.Warn("import: list records", "err", err)
		return
	}
	for _, m := range recs {
		if m.Running == nil {
			continue
		}
		d, err := s.store.GetDB(m.DB)
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.dropImport(m.DB) // deleted (stopDB drops it; a crash may not)
			continue
		case err != nil:
			continue
		}
		s.importAdvance(d, now)
	}
}

// importAdvance takes the running import's lease and advances it one step.
func (s *Server) importAdvance(d *app.Database, now time.Time) {
	m, err := s.store.UpdateImports(d.ID, func(m *store.DBImports) error {
		r := m.Running
		if r == nil {
			return store.ErrNoChange
		}
		if r.Owner != replicaID && now.Before(r.LeaseUntil) {
			return errImportBusy
		}
		r.Owner, r.LeaseUntil = replicaID, now.Add(importLease)
		return nil
	})
	if err != nil || m.Running == nil {
		return
	}
	run := *m.Running
	status, reason := s.importStep(d, &run, now)
	if status != "" {
		if status == "failed" {
			s.purgeJob(render.ImportJobID(d.ID), sysW)
		}
		// The outcome's details (tables, log) first, then the end.
		s.saveImport(d.ID, run)
		s.finishImport(d.ID, run.ID, status, reason)
		return
	}
	run.LeaseUntil = time.Time{}
	s.saveImport(d.ID, run)
}

// saveImport writes the running import as run is now.
func (s *Server) saveImport(db string, run store.ImportRun) {
	_, err := s.store.UpdateImports(db, func(m *store.DBImports) error {
		if m.Running == nil || m.Running.ID != run.ID {
			return store.ErrNoChange // cancelled meanwhile
		}
		m.Running = &run
		return nil
	})
	if err != nil {
		slog.Warn("import: state not written", "db", db, "err", err)
	}
}

// importStep advances one run; safe to repeat. A finished run returns its
// status (succeeded or failed) and reason.
func (s *Server) importStep(d *app.Database, run *store.ImportRun, now time.Time) (string, string) {
	if now.After(run.Started.Add(importLimit)) {
		return "failed", "not done within " + importLimit.String()
	}
	late := now.After(run.Started.Add(importWait))
	switch run.Status {
	case "backing_up":
		done, err := s.forcedDone([]string{run.Backup}, run.Started)
		if err != nil {
			return "failed", "pre-import backup: " + err.Error()
		}
		if !done {
			if late {
				return "failed", "the pre-import backup did not finish within " + importWait.String()
			}
			run.Reason = "waiting for the pre-import backup"
			return "", ""
		}
		run.Status, run.Reason = "waiting", ""
		fallthrough
	case "waiting":
		if s.importSecrets(d.ID) == nil {
			return "failed", "the import's credentials are gone; start it again"
		}
		if cur, _ := s.restoreState(d.ID); cur != nil && (cur.Status == "running" || cur.Status == "queued" && now.Sub(cur.submitted) < 5*time.Minute) {
			run.Reason = "waiting for the restore " + cur.ID + " in progress"
			return "", ""
		}
		if !s.dbHealthy(d.ID) {
			if late {
				return "failed", "the database was not healthy within " + importWait.String()
			}
			run.Reason = "waiting for the database to be healthy"
			return "", ""
		}
		job, err := render.ImportJob(d, run.ID, run.Database)
		if err != nil {
			return "failed", err.Error()
		}
		if _, _, err := s.nomad.Jobs().Register(job, sysW); err != nil {
			run.Reason = "starting the import job: " + firstLine(err.Error())
			if late {
				return "failed", run.Reason
			}
			return "", ""
		}
		run.Status, run.Reason = "importing", ""
		s.resetBackupStats(d.ID, "import")
		slog.Info("db import: importing", "db", d.ID, "source", run.Source)
		return "", ""
	case "importing":
		status, al := s.importJob(d.ID, run.ID)
		switch status {
		case "":
			return "failed", "the import job is gone"
		case "running":
			return "", ""
		}
		if err := s.noteRestore(d.ID, ""); err != nil { // the loaded tables need the users' rights
			slog.Warn("import: database users", "db", d.ID, "err", err)
		}
		var out, errOut, failedTask string
		secrets := s.importSecrets(d.ID)
		if al != nil {
			for _, t := range []string{"fetch", "restore"} {
				if ts := al.TaskStates[t]; ts != nil && ts.Failed && failedTask == "" {
					failedTask = t
				}
			}
			out, _ = s.allocLogs(al, "restore", "stdout")
			if failedTask != "" {
				errOut, _ = s.allocLogs(al, failedTask, "stderr")
			}
			if secrets != nil {
				run.Log = s.importLogs(d.ID, al)
			}
		}
		run.Tables = parseUpgradeTables(out)
		run.Mismatched = 0
		for _, t := range run.Tables {
			if t.Source != t.Target {
				run.Mismatched++
			}
		}
		if status == "failed" {
			msg := ""
			if secrets != nil {
				msg = strings.TrimSpace(lastLines(app.RedactSecrets(errOut, secrets...), 3))
			}
			switch {
			case msg == "" && failedTask == "fetch":
				msg = "dumping the source failed"
			case msg == "":
				msg = "loading the dump failed"
			case failedTask == "fetch":
				msg = "dumping the source failed: " + msg
			default:
				msg = "loading the dump failed: " + msg
			}
			return "failed", msg
		}
		reason := ""
		if run.Mismatched > 0 {
			reason = fmt.Sprintf("%d of %d tables have other row counts than the source had (did the source change during the dump?)", run.Mismatched, len(run.Tables))
		}
		return "succeeded", reason
	}
	return "failed", "unknown state " + run.Status
}

// dropImport removes a database's import: its job, credentials and record.
func (s *Server) dropImport(db string) {
	s.purgeJob(render.ImportJobID(db), sysW)
	s.store.PutVar(render.SystemNamespace, store.EnvPath(render.ImportJobID(db)), nil)
	if err := s.store.DeleteImports(db); err != nil {
		slog.Warn("import: delete record", "db", db, "err", err)
	}
}

// importEvents are the imports that finished since from (db_imported,
// db_import_failed).
func (s *Server) importEvents(from time.Time, project map[string]string) []event {
	recs, err := s.store.ListImports()
	if err != nil {
		return nil
	}
	var out []event
	for _, m := range recs {
		for _, run := range m.Runs {
			if run.Finished.Before(from) {
				continue
			}
			out = append(out, importEvent(m.DB, project[m.DB], run))
		}
	}
	return out
}

func importEvent(db, project string, run store.ImportRun) event {
	e := event{Key: "import/" + db + "/" + run.ID, Event: "db_imported", Name: db, Project: project, Time: run.Finished}
	if run.Status == "succeeded" {
		e.Detail = "imported from " + run.Source + " by " + run.By
		if len(run.Tables) > 0 {
			e.Detail += fmt.Sprintf("; %d tables", len(run.Tables))
		}
		if run.Mismatched > 0 {
			e.Detail += fmt.Sprintf(", %d with other row counts than the source", run.Mismatched)
		}
		return e
	}
	e.Event = "db_import_failed"
	if run.Status == "cancelled" {
		e.Detail = "the import from " + run.Source + " was " + run.Reason
		return e
	}
	e.Detail = "the import from " + run.Source + " (started by " + run.By + ") failed: " + run.Reason
	return e
}
