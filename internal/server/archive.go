package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Archiving a project (app/archive.go). POST /api/projects/{p}/archive
// (the project's admin, re-authenticated) parks a whole project:
//
//   - the record goes first (Project.Archived), so the project turns
//     read-only at once: writes through need() and gate() about it answer
//     423 with code archived, except the unarchive and deletes by its
//     admins (archiveGate); every replica sees it within archiveTTL;
//   - every running app is paused with Pause.Origin "archive" and its
//     cron entries suspended (pause.go); an app already paused keeps its
//     pause and gets its running cron entries suspended (Archive.Cron);
//   - each database with scheduled backups gets a final backup (the
//     periodic job forced); the archive loop stops it when that run ends
//     (a failed run is recorded and the database stops anyway: the
//     earlier backups stay). Without backups it stops at once. Stopping
//     takes the database's job and its backup, WAL and drill jobs off the
//     cluster; the record, password, volumes and backups stay. With
//     keep_backups a database with scheduled backups keeps running with
//     them (a stopped one cannot be backed up);
//   - previews (pull requests, branches), release pipelines, GitOps
//     applies, image watches, rollout batches and pushed builds wait
//     (lockedFor), environment schedules skip the project, scheduled
//     deploys are refused by the gate; idle reports, digests, budgets,
//     stale secret reminders and uptime checks leave it out; the costs
//     count what still runs (volumes, kept databases).
//
// POST .../unarchive starts the stopped databases first (their jobs and
// backup jobs as saved), then resumes the apps the archive paused (only
// those: a pause made by hand or by a schedule stays) with their counts,
// and the cron entries it suspended. project_archived and
// project_unarchived come from the record (archiveEvents).

const (
	archiveTTL        = 5 * time.Second
	archiveBackupWait = 3 * time.Hour // a final backup still running after this: stopped anyway
)

var archiveMu sync.Mutex // archives, unarchives and the loop on this replica

var errArchived = errors.New("the project is archived")

type archiveCache struct {
	mu sync.Mutex
	m  map[string]archiveEntry
}

type archiveEntry struct {
	at time.Time
	ar *app.Archive
}

// projectArchive is the project's archive (nil: not archived), cached
// archiveTTL per replica. Unread: the last value read, else not archived.
func (s *Server) projectArchive(project string) *app.Archive {
	if s.store == nil || project == "" {
		return nil // a server without state (unit tests)
	}
	c := &s.arch
	c.mu.Lock()
	if e, ok := c.m[project]; ok && time.Since(e.at) < archiveTTL {
		c.mu.Unlock()
		return e.ar
	}
	c.mu.Unlock()
	p, err := s.store.GetProject(project)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		slog.Warn("archive: project not read", "project", project, "err", err)
		return c.m[project].ar
	}
	var ar *app.Archive
	if err == nil {
		ar = p.Archived
	}
	s.setArchiveCacheLocked(project, ar)
	return ar
}

func (s *Server) setArchiveCache(project string, ar *app.Archive) {
	s.arch.mu.Lock()
	defer s.arch.mu.Unlock()
	s.setArchiveCacheLocked(project, ar)
}

func (s *Server) setArchiveCacheLocked(project string, ar *app.Archive) {
	if s.arch.m == nil {
		s.arch.m = map[string]archiveEntry{}
	}
	s.arch.m[project] = archiveEntry{at: time.Now(), ar: ar}
}

// projectArchived reports whether the project is archived (cached).
func (s *Server) projectArchived(project string) bool { return s.projectArchive(project) != nil }

// dbArchived reports whether archiving its project stopped the database
// (its backup, maintenance, health and update loops leave it alone).
func (s *Server) dbArchived(d *app.Database) bool {
	return s.projectArchive(d.Project).DBStopped(d.ID)
}

// archiveOpenRoutes: writes about an archived project that stay open.
var archiveOpenRoutes = map[string]bool{
	"POST /api/projects/{project}/archive":   true, // answers 409 itself
	"POST /api/projects/{project}/unarchive": true,
}

// archiveGate answers 423 and returns false when the request writes to an
// archived project (need() and gate() call it next to the lockdown's).
// Deletes stay open to the project's admins.
// Sessions into apps and databases (terminals, file copies, proxies,
// temporary credentials) are for the project's admins only.
func (s *Server) archiveGate(w http.ResponseWriter, r *http.Request, id identity, project string, known bool) bool {
	session := lockdownSessionRoutes[r.Pattern]
	if !known || project == "" || archiveOpenRoutes[r.Pattern] ||
		!session && (r.Method == http.MethodGet || readOnlyAllowed(r)) {
		return true
	}
	ar := s.projectArchive(project)
	if ar == nil {
		return true
	}
	if (session || r.Method == http.MethodDelete) && id.roleIn(project).Allows(auth.Admin) {
		return true
	}
	if session {
		writeJSONCode(w, http.StatusLocked, map[string]any{"code": "archived", "project": project, "since": ar.At,
			"error": fmt.Sprintf("project %s is archived: terminals, file copies, proxies and temporary database credentials are for its admins only", project)})
		return false
	}
	writeJSONCode(w, http.StatusLocked, map[string]any{"code": "archived", "project": project, "since": ar.At,
		"error": fmt.Sprintf("project %s is archived since %s: it is read-only until an admin unarchives it (POST /api/projects/%s/unarchive)", project, ar.At.UTC().Format(time.RFC3339), project)})
	return false
}

// archivedMsg is the message for background work in an archived project
// ("" = not archived; lockedFor).
func (s *Server) archivedMsg(project string) string {
	if !s.projectArchived(project) {
		return ""
	}
	return "paused: project " + project + " is archived (unarchive it to go on)"
}

// ---------- API ----------

type archiveRequest struct {
	Reason      string `json:"reason"`
	KeepBackups bool   `json:"keep_backups"`
}

// archivePreviewApp is an app in the archive's summary of what stops.
type archivePreviewApp struct {
	ID          string `json:"id"`
	Environment string `json:"environment"`
	Paused      bool   `json:"paused"` // paused already (stays paused)
	Instances   int    `json:"instances"`
	Cron        int    `json:"cron"` // running cron entries the archive suspends
}

// archivePreviewDB is a database in the summary.
type archivePreviewDB struct {
	ID          string `json:"id"`
	Environment string `json:"environment"`
	Kind        string `json:"kind"`
	Backups     bool   `json:"backups"` // scheduled backups: a final backup before it stops
}

type archivePreview struct {
	Apps          []archivePreviewApp `json:"apps"`
	Databases     []archivePreviewDB  `json:"addons"`
	Previews      bool                `json:"previews,omitempty"`
	Pipeline      bool                `json:"pipeline,omitempty"`
	GitOps        bool                `json:"gitops,omitempty"`
	EnvSchedules  int                 `json:"env_schedules,omitempty"`
	Digest        bool                `json:"digest,omitempty"`
	Blocked       []string            `json:"blocked,omitempty"` // what refuses an archive now
	CronSuspended int                 `json:"cron_suspended"`
}

type archiveView struct {
	Project    string          `json:"project"`
	Archived   *app.Archive    `json:"archived"`
	Unarchived *app.Unarchive  `json:"unarchived,omitempty"`
	Preview    *archivePreview `json:"preview,omitempty"` // not archived: what an archive stops
}

// projectDBs loads the databases of a project.
func (s *Server) projectDBs(project string) ([]*app.Database, error) {
	ids, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	var out []*app.Database
	for _, d := range s.store.GetDBs(ids) {
		if d != nil && d.Project == project {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// dbBusy names a run on a database that an archive would cut off in the
// middle (stopping its job or pausing its apps), "" when there is none.
func (s *Server) dbBusy(d *app.Database) string {
	switch {
	case d.Restoring():
		return "a restore is running"
	case d.Upgrading():
		return "an upgrade is running"
	case d.Move != nil:
		return "a move to other nodes is not finished"
	}
	if m, err := s.store.GetDBUpdate(d.ID); err == nil && m != nil && m.Running != nil {
		return "a minor version update is running"
	}
	if m, err := s.store.GetRefresh(d.ID); err == nil && m != nil && m.Running != nil {
		return "a refresh is running"
	}
	if m, err := s.store.GetImports(d.ID); err == nil && m != nil && m.Running != nil {
		return "an import is running"
	}
	if m, err := s.store.GetRotation(d.ID); err == nil && m != nil && m.Status != "" && m.Status != "idle" {
		return "a password rotation is in progress"
	}
	if v, _ := s.restoreState(d.ID); v != nil && (v.Status == "queued" || v.Status == "running") {
		return "a restore job is running"
	}
	return ""
}

// archivePreviewOf is what archiving p stops now.
func (s *Server) archivePreviewOf(p *app.Project) (*archivePreview, error) {
	apps, err := s.projectApps(p.Name)
	if err != nil {
		return nil, err
	}
	dbs, err := s.projectDBs(p.Name)
	if err != nil {
		return nil, err
	}
	pv := &archivePreview{Apps: []archivePreviewApp{}, Databases: []archivePreviewDB{}, Previews: p.Previews != nil,
		Pipeline: p.Pipeline != nil && !p.Pipeline.Paused, Digest: p.Digest != nil}
	sort.Slice(apps, func(i, j int) bool { return apps[i].ID < apps[j].ID })
	for _, a := range apps {
		v := archivePreviewApp{ID: a.ID, Environment: a.Environment, Paused: a.IsPaused()}
		if !a.IsPaused() {
			for i := range a.Services {
				v.Instances += desiredCount(a, &a.Services[i], nil)
			}
		}
		for _, c := range a.Cron {
			if !c.Suspended {
				v.Cron++
			}
		}
		pv.CronSuspended += v.Cron
		pv.Apps = append(pv.Apps, v)
	}
	for _, d := range dbs {
		pv.Databases = append(pv.Databases, archivePreviewDB{ID: d.ID, Environment: d.Environment, Kind: d.Kind, Backups: d.Backup != nil})
		if busy := s.dbBusy(d); busy != "" {
			pv.Blocked = append(pv.Blocked, fmt.Sprintf("database %s: %s; wait for it", d.ID, busy))
		}
	}
	if g, err := s.store.GetGitOps(p.Name); err == nil && g != nil {
		pv.GitOps = true
	}
	if recs, err := s.store.ListEnvSchedules(p.Name); err == nil {
		pv.EnvSchedules = len(recs)
	}
	return pv, nil
}

// getArchive: GET /api/projects/{project}/archive: the archive in force
// with each database's state, or a summary of what an archive stops.
func (s *Server) getArchive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	v := archiveView{Project: p.Name, Archived: p.Archived, Unarchived: p.Unarchived}
	if p.Archived == nil {
		pv, err := s.archivePreviewOf(p)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		v.Preview = pv
	}
	writeJSON(w, v)
}

// archiveProject: POST /api/projects/{project}/archive {reason, keep_backups}.
func (s *Server) archiveProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	var req archiveRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if err := app.ValidArchiveReason(req.Reason); err != nil {
		httpErr(w, 422, err)
		return
	}
	if p.IsArchived() {
		httpErr(w, 409, errArchived)
		return
	}
	ar, code, err := s.archive(p.Name, who(r).Name, req, time.Now().UTC())
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSONCode(w, http.StatusAccepted, archiveView{Project: p.Name, Archived: ar})
}

// archive archives a project (see the top of the file).
func (s *Server) archive(project, by string, req archiveRequest, now time.Time) (*app.Archive, int, error) {
	archiveMu.Lock()
	defer archiveMu.Unlock()
	dbs, err := s.projectDBs(project)
	if err != nil {
		return nil, 500, err
	}
	for _, d := range dbs {
		if busy := s.dbBusy(d); busy != "" {
			return nil, 409, fmt.Errorf("database %s: %s; archive the project when it is done", d.ID, busy)
		}
	}
	apps, err := s.projectApps(project)
	if err != nil {
		return nil, 500, err
	}
	ar := &app.Archive{At: now, By: by, Reason: req.Reason, KeepBackups: req.KeepBackups, Phase: app.ArchivePhaseArchiving}
	// The record first: from here on the project is read-only.
	if _, err := s.store.UpdateProject(project, func(p *app.Project) error {
		if p.Archived != nil {
			return errArchived
		}
		first := *ar
		p.Archived, p.Unarchived = &first, nil
		return nil
	}); errors.Is(err, errArchived) {
		return nil, 409, err
	} else if err != nil {
		return nil, 500, err
	}
	s.setArchiveCache(project, ar)

	sort.Slice(apps, func(i, j int) bool { return apps[i].ID < apps[j].ID })
	for _, a := range apps {
		if !a.IsPaused() {
			if _, err := s.pauseAs(a.ID, by, app.PauseOriginArchive, true, now); err != nil && !errors.Is(err, errPaused) {
				ar.Errors = append(ar.Errors, fmt.Sprintf("app %s: pause: %v", a.ID, err))
				continue
			} else if err == nil {
				ar.Apps = append(ar.Apps, a.ID)
				continue
			}
		}
		// Paused already: its running cron entries only.
		names, err := s.suspendCronOf(a.ID)
		if err != nil {
			ar.Errors = append(ar.Errors, fmt.Sprintf("app %s: cron: %v", a.ID, err))
		}
		if len(names) > 0 {
			if ar.Cron == nil {
				ar.Cron = map[string][]string{}
			}
			ar.Cron[a.ID] = names
		}
	}
	for _, d := range dbs {
		ad := app.ArchivedDB{ID: d.ID, Since: now}
		switch {
		case d.Backup != nil && req.KeepBackups:
			ad.Status = app.ArchiveDBRunning
		case d.Backup != nil:
			if _, _, err := s.nomad.Jobs().PeriodicForce(render.BackupJobID(d.ID), sysW); err != nil {
				ad.Error = "final backup not started: " + err.Error()
			} else {
				ad.Status = app.ArchiveDBBackingUp
				break
			}
			fallthrough
		default:
			ad.Status = app.ArchiveDBStopped
			if err := s.stopArchivedDB(d.ID); err != nil {
				ar.Errors = append(ar.Errors, fmt.Sprintf("database %s: stop: %v", d.ID, err))
			}
		}
		ar.Databases = append(ar.Databases, ad)
	}
	ar.Phase = ""
	if _, err := s.store.UpdateProject(project, func(p *app.Project) error {
		if p.Archived == nil || !p.Archived.At.Equal(ar.At) {
			return store.ErrNoChange // unarchived meanwhile
		}
		p.Archived = ar
		return nil
	}); err != nil && !errors.Is(err, store.ErrNoChange) {
		return nil, 500, fmt.Errorf("archived, but its record was not updated: %w", err)
	}
	s.setArchiveCache(project, ar)
	slog.Info("project archived", "project", project, "by", by, "apps", len(ar.Apps), "databases", len(ar.Databases), "errors", len(ar.Errors))
	return ar, 0, nil
}

// unarchiveProject: POST /api/projects/{project}/unarchive.
func (s *Server) unarchiveProject(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	if !p.IsArchived() {
		httpErr(w, 409, errors.New("the project is not archived"))
		return
	}
	u, code, err := s.unarchive(p.Name, who(r).Name, time.Now().UTC())
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, archiveView{Project: p.Name, Unarchived: u})
}

var errArchiving = errors.New("the project is still being archived; unarchive it when that is done")

// unarchive starts what the archive stopped: databases first, then the
// apps it paused and the cron entries it suspended. The record is
// cleared first, check-and-set, so of two unarchives (two replicas) only
// one acts, on exactly the archive it replaced.
func (s *Server) unarchive(project, by string, now time.Time) (*app.Unarchive, int, error) {
	archiveMu.Lock()
	defer archiveMu.Unlock()
	var ar *app.Archive
	u := &app.Unarchive{At: now, By: by}
	p, err := s.store.UpdateProject(project, func(p *app.Project) error {
		switch {
		case p.Archived == nil:
			return store.ErrNoChange
		case p.Archived.InProgress(now):
			return errArchiving
		}
		ar = p.Archived
		u.ArchivedAt, u.ArchivedBy = ar.At, ar.By
		p.Archived, p.Unarchived = nil, u
		return nil
	})
	switch {
	case errors.Is(err, errArchiving):
		return nil, 409, err
	case errors.Is(err, store.ErrNoChange):
		if p != nil && p.Unarchived != nil {
			return p.Unarchived, 0, nil // another unarchive did it
		}
		return nil, 409, errors.New("the project is not archived")
	case errors.Is(err, store.ErrNotFound):
		return nil, 404, err
	case err != nil:
		return nil, 500, err
	}
	s.setArchiveCache(project, nil)

	stopped := map[string]bool{} // the archive's databases it did not stop
	for _, ad := range ar.Databases {
		if ad.Status != app.ArchiveDBStopped {
			stopped[ad.ID] = false // kept running; a final backup's loop starts it
		} else {
			stopped[ad.ID] = true
		}
	}
	dbs, err := s.projectDBs(project)
	if err != nil {
		u.Errors = append(u.Errors, "databases: "+err.Error())
	}
	for _, d := range dbs {
		start, listed := stopped[d.ID]
		if !listed {
			// Not in the record (an archive cut off midway): start it
			// when its job is gone.
			_, _, err := s.nomad.Jobs().Info(d.ID, sysQ)
			start = isNotFound(err)
		}
		if !start {
			continue
		}
		if err := s.startArchivedDB(d); err != nil {
			u.Errors = append(u.Errors, fmt.Sprintf("database %s: start: %v", d.ID, err))
		}
	}
	apps, err := s.projectApps(project)
	if err != nil {
		u.Errors = append(u.Errors, "apps: "+err.Error())
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].ID < apps[j].ID })
	for _, a := range apps {
		// Every pause the archive made (also one its record missed).
		if a.Paused != nil && a.Paused.Origin == app.PauseOriginArchive {
			if _, err := s.resumeAs(a.ID, by, app.PauseOriginArchive, now); err != nil && !errors.Is(err, errNotPaused) && !errors.Is(err, errPausedByHand) {
				u.Errors = append(u.Errors, fmt.Sprintf("app %s: resume: %v", a.ID, err))
			}
		}
	}
	ids := make([]string, 0, len(ar.Cron))
	for id := range ar.Cron {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := s.resumeCronOf(id, ar.Cron[id]); err != nil && !errors.Is(err, store.ErrNotFound) {
			u.Errors = append(u.Errors, fmt.Sprintf("app %s: cron: %v", id, err))
		}
	}
	if len(u.Errors) > 0 {
		if _, err := s.store.UpdateProject(project, func(p *app.Project) error {
			if p.Unarchived == nil || !p.Unarchived.At.Equal(u.At) {
				return store.ErrNoChange
			}
			p.Unarchived = u
			return nil
		}); err != nil && !errors.Is(err, store.ErrNoChange) {
			slog.Warn("unarchive: record errors", "project", project, "err", err)
		}
	}
	slog.Info("project unarchived", "project", project, "by", by, "errors", len(u.Errors))
	return u, 0, nil
}

// suspendCronOf suspends the running cron entries of a paused app and
// returns their names.
func (s *Server) suspendCronOf(id string) ([]string, error) {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	a, err := s.store.Get(id)
	if err != nil {
		return nil, err
	}
	names := a.SuspendCronForPause()
	if len(names) == 0 {
		return nil, nil
	}
	if err := s.store.Put(a); err != nil {
		return nil, err
	}
	return names, s.registerCron(a)
}

// resumeCronOf starts the cron entries the archive suspended in an app.
func (s *Server) resumeCronOf(id string, names []string) error {
	s.wakeMu.Lock()
	defer s.wakeMu.Unlock()
	a, err := s.store.Get(id)
	if err != nil {
		return err
	}
	if !a.ResumeCron(names) {
		return nil
	}
	if a.Paused != nil {
		// A pause that suspends them itself keeps them suspended.
		a.Paused.Cron = slices.DeleteFunc(a.Paused.Cron, func(n string) bool { return slices.Contains(names, n) })
	}
	if err := s.store.Put(a); err != nil {
		return err
	}
	return s.registerCron(a)
}

// stopArchivedDB takes a database's job and its backup, WAL and drill
// jobs off the cluster; the record, password, volumes and backups stay.
func (s *Server) stopArchivedDB(id string) error {
	if err := s.purgeJob(id, nil); err != nil {
		return err
	}
	return s.syncDBBackup(&app.Database{ID: id})
}

// startArchivedDB registers a stopped database again as it was saved.
func (s *Server) startArchivedDB(d *app.Database) error {
	if _, err := s.ensureDBVolumes(d); err != nil {
		return fmt.Errorf("volume: %w", err)
	}
	if err := s.syncDBBackup(d); err != nil {
		return err
	}
	if _, _, err := s.nomad.Jobs().Register(render.DBJob(d), nil); err != nil {
		return err
	}
	s.noteJob(defaultNS, d.ID, "db", d.ID)
	return nil
}

// ---------- the loop: final backups ----------

// ProjectArchives runs on every replica; the one holding the lease stops
// databases whose final backup ended.
func (s *Server) ProjectArchives(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("project-archives", func() { s.archiveOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) archiveOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	ps, err := s.store.ListProjects()
	if err != nil {
		return
	}
	type pending struct{ project, db string }
	var todo []pending
	since := map[pending]time.Time{}
	for _, p := range ps {
		for _, ad := range p.Archived.DBsIn(app.ArchiveDBBackingUp) {
			k := pending{p.Name, ad.ID}
			todo = append(todo, k)
			since[k] = ad.Since
		}
	}
	if len(todo) == 0 {
		return
	}
	if held, err := s.store.TakeArchiveLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !held {
		return
	}
	for _, k := range todo {
		done, err := s.forcedDone([]string{render.BackupJobID(k.db)}, since[k])
		msg := ""
		switch {
		case err != nil:
			msg = "final backup: " + err.Error()
		case done:
		case now.Sub(since[k]) > archiveBackupWait:
			msg = "the final backup did not finish within " + archiveBackupWait.String()
		default:
			continue
		}
		s.finishArchivedDB(k.project, k.db, msg, now)
	}
}

// finishArchivedDB stops a database whose final backup ended.
func (s *Server) finishArchivedDB(project, db, msg string, now time.Time) {
	archiveMu.Lock()
	defer archiveMu.Unlock()
	_, err := s.store.UpdateProject(project, func(p *app.Project) error {
		ad := p.Archived.DB(db)
		if ad == nil || ad.Status != app.ArchiveDBBackingUp {
			return store.ErrNoChange // unarchived meanwhile
		}
		ad.Status, ad.Since, ad.Error = app.ArchiveDBStopped, now, msg
		return nil
	})
	if errors.Is(err, store.ErrNoChange) {
		return
	} else if err != nil {
		slog.Warn("archive: record", "project", project, "db", db, "err", err)
		return
	}
	if err := s.stopArchivedDB(db); err != nil {
		slog.Warn("archive: stop database", "project", project, "db", db, "err", err)
	}
	// An unarchive on another replica between the two: start it again.
	if p, err := s.store.GetProject(project); err == nil && !p.Archived.DBStopped(db) {
		if d, err := s.store.GetDB(db); err == nil {
			if err := s.startArchivedDB(d); err != nil {
				slog.Warn("archive: start database again", "project", project, "db", db, "err", err)
			}
		}
	}
	slog.Info("archive: database stopped", "project", project, "db", db, "note", msg)
}

// ---------- events ----------

// archiveEvents: project_archived and project_unarchived since from.
func (s *Server) archiveEvents(from time.Time) []event {
	ps, err := s.store.ListProjects()
	if err != nil {
		return nil
	}
	var out []event
	for _, p := range ps {
		out = append(out, projectArchiveEvents(p, from)...)
	}
	return out
}

func projectArchiveEvents(p *app.Project, from time.Time) []event {
	var out []event
	archived := func(at time.Time, detail string) {
		if !at.Before(from) {
			out = append(out, event{Key: fmt.Sprintf("archive/%s/%d", p.Name, at.UnixNano()), Event: "project_archived", Name: p.Name, Project: p.Name,
				Detail: detail, Time: at})
		}
	}
	if ar := p.Archived; ar != nil {
		d := fmt.Sprintf("archived%s: %d app(s) paused, %d database(s) stopping; the project is read-only", byWhom(ar.By), len(ar.Apps), len(ar.DBsIn(app.ArchiveDBBackingUp))+len(ar.DBsIn(app.ArchiveDBStopped)))
		if ar.Reason != "" {
			d += " (" + ar.Reason + ")"
		}
		archived(ar.At, d)
	}
	if u := p.Unarchived; u != nil {
		archived(u.ArchivedAt, "archived"+byWhom(u.ArchivedBy)) // ended before the loop saw it
		if !u.At.Before(from) {
			d := "unarchived" + byWhom(u.By) + ": its databases and apps start again"
			if len(u.Errors) > 0 {
				d += fmt.Sprintf("; %d problem(s): %s", len(u.Errors), strings.Join(u.Errors, "; "))
			}
			out = append(out, event{Key: fmt.Sprintf("unarchive/%s/%d", p.Name, u.At.UnixNano()), Event: "project_unarchived", Name: p.Name, Project: p.Name,
				Detail: d, Time: u.At})
		}
	}
	return out
}
