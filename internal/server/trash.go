package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// The trash: in a project with trash_days (default 7, 0: off), DELETE of
// an app or database stops it (stopApp, stopDB: the job and with it its
// Consul services and edge routes, backup and cron jobs) and moves its
// record to flotila/trash/<project>/<env>/<name> (store/trash.go). What
// it is made of stays: env, files, link variables, the password,
// volumes, backups. Since the live record is gone, every list and loop
// skips it without knowing about the trash. A restore puts the record
// back and saves it through putApp/putDB (after the domain, route and
// edge port checks a new app gets, 409 on a conflict); a purge, by hand
// or by the loop when the entry expires, does what a delete did before
// (removeApp, removeDB).

const (
	trashLease = 10 * time.Minute
	trashRetry = 5 * time.Minute
)

// trashView is an entry as the API shows it.
type trashView struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Project     string    `json:"project"`
	Environment string    `json:"environment"`
	Name        string    `json:"name"`
	DeletedBy   string    `json:"deleted_by,omitempty"`
	Deleted     time.Time `json:"deleted"`
	Expires     time.Time `json:"expires"`
	PurgeData   bool      `json:"purge_data,omitempty"`
	Status      string    `json:"status"` // trashed, restoring, purging, failed
	Error       string    `json:"error,omitempty"`
	// What it was, from the record: an app's image and domains, a
	// database's kind and version.
	Image   string   `json:"image,omitempty"`
	Domains []string `json:"domains,omitempty"`
	DBKind  string   `json:"addon_kind,omitempty"`
	Version string   `json:"version,omitempty"`
}

func viewTrash(e *store.TrashEntry) trashView {
	v := trashView{ID: e.ID, Kind: e.Kind, Project: e.Project, Environment: e.Environment, Name: e.Name,
		DeletedBy: e.DeletedBy, Deleted: e.Deleted, Expires: e.Expires, PurgeData: e.PurgeData, Status: e.Status, Error: e.Error}
	if v.Status == "" {
		v.Status = "trashed"
	}
	switch e.Kind {
	case store.TrashApp:
		if a, err := e.App(); err == nil {
			v.Image, v.Domains = a.Image, a.AppDomains()
		}
	case store.TrashDB:
		if d, err := e.DB(); err == nil {
			v.DBKind, v.Version = d.Kind, d.Version
		}
	}
	return v
}

// trashDays is how long the project keeps deleted things (0: no trash).
func (s *Server) trashDays(project string) int {
	if project == "" {
		return 0
	}
	p, err := s.store.GetProject(project)
	if err != nil {
		return 0
	}
	return p.KeepsTrash()
}

// checkPurge: ?purge=true (skipping the trash) needs an admin of the
// project, unless the platform itself asks (an environment torn down).
func (s *Server) checkPurge(r *http.Request, id string, purge bool) (int, error) {
	if !purge || r.Context().Value(internalCtx{}) == true {
		return 0, nil
	}
	p, _, _ := splitID(id)
	if !who(r).roleIn(p).Allows(auth.Admin) {
		return 403, errors.New("purge=true (skipping the trash) needs an admin of the project")
	}
	return 0, nil
}

// savedApp and savedDB are the record a save changes, from the leader: what
// the save leaves out is kept as it is now, and a server that lags behind
// would bring back the state before the last save. Without a leader any
// server answers (the save itself fails then).
func (s *Server) savedApp(id string) (*app.App, error) {
	a, err := s.store.GetFresh(id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return s.store.Get(id)
	}
	return a, err
}

func (s *Server) savedDB(id string) (*app.Database, error) {
	d, err := s.store.GetDBFresh(id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return s.store.GetDB(id)
	}
	return d, err
}

// trashConflict refuses a new app or database whose ID is in the trash:
// its env, files and password still live under that ID.
func (s *Server) trashConflict(id string) error {
	if e, err := s.store.GetTrash(id); err == nil {
		return fmt.Errorf("%s %s is in the trash (until %s): restore it, or purge it first", kindNoun(e.Kind), e.Name, e.Expires.Format(time.DateOnly))
	}
	return nil
}

// kindNoun is a record's kind in a sentence.
func kindNoun(kind string) string {
	if kind == "addon" {
		return "add-on"
	}
	return kind
}

// newTrashEntry starts the entry of a record being trashed.
func newTrashEntry(r *http.Request, kind, id, project, env, name string, days int, purgeData bool, items map[string]string) *store.TrashEntry {
	now := time.Now().UTC().Truncate(time.Second)
	return &store.TrashEntry{ID: id, Kind: kind, Project: project, Environment: env, Name: name,
		DeletedBy: who(r).Name, Deleted: now, Expires: now.AddDate(0, 0, days), PurgeData: purgeData, Items: items}
}

// putTrashEntry writes the entry (over a stale one of the same ID, left
// by a crash between a restore's steps) and drops the live record.
func (s *Server) putTrashEntry(e *store.TrashEntry) error {
	if old, err := s.store.GetTrash(e.ID); err == nil {
		e.Index = old.Index
	}
	if err := s.store.PutTrash(e); err != nil {
		return err
	}
	if err := s.store.DeleteRecord(e.Kind, e.ID); err != nil {
		return err
	}
	s.emit(store.Event{Time: e.Deleted, Type: "trashed", Project: e.Project, Name: e.ID, User: e.DeletedBy,
		Detail: fmt.Sprintf("%s %s moved to the trash until %s", kindNoun(e.Kind), e.ID, e.Expires.Format(time.RFC3339))})
	return nil
}

// trashApp stops the app and moves its record to the trash.
func (s *Server) trashApp(r *http.Request, a *app.App, days int, purgeData bool) (*store.TrashEntry, []string, int, error) {
	items, err := s.store.RecordItems(store.TrashApp, a.ID)
	if err != nil || items == nil {
		return nil, nil, 500, fmt.Errorf("read the record: %v", err)
	}
	warn, code, err := s.stopApp(a.ID, a)
	if err != nil {
		return nil, nil, code, err
	}
	e := newTrashEntry(r, store.TrashApp, a.ID, a.Project, a.Environment, a.Name, days, purgeData, items)
	if err := s.putTrashEntry(e); err != nil {
		return nil, nil, 500, err
	}
	return e, warn, 0, nil
}

// trashDB stops the database and moves its record to the trash.
func (s *Server) trashDB(r *http.Request, d *app.Database, days int, purgeData bool) (*store.TrashEntry, int, error) {
	items, err := s.store.RecordItems(store.TrashDB, d.ID)
	if err != nil || items == nil {
		return nil, 500, fmt.Errorf("read the record: %v", err)
	}
	if code, err := s.stopDB(d.ID); err != nil {
		return nil, code, err
	}
	e := newTrashEntry(r, store.TrashDB, d.ID, d.Project, d.Environment, d.Name, days, purgeData, items)
	if err := s.putTrashEntry(e); err != nil {
		return nil, 500, err
	}
	return e, 0, nil
}

// purgeTrash removes a trashed app or database for good, the way a
// delete without the trash does; purgeData (or the delete's own
// purge_data) takes the volumes too.
func (s *Server) purgeTrash(r *http.Request, e *store.TrashEntry, purgeData bool) error {
	return s.purgeEntry(who(r).Name, e, purgeData)
}

func (s *Server) purgeEntry(by string, e *store.TrashEntry, purgeData bool) error {
	purgeData = purgeData || e.PurgeData
	// A live record of the same ID (a crash after a restore put it back):
	// it owns everything under the ID; only the entry goes.
	live := false
	switch e.Kind {
	case store.TrashApp:
		_, err := s.store.GetSpec(e.ID)
		live = err == nil
	case store.TrashDB:
		_, err := s.store.GetDB(e.ID)
		live = err == nil
	}
	if !live {
		switch e.Kind {
		case store.TrashApp:
			a, err := e.App()
			if err != nil {
				return err
			}
			if _, _, err := s.removeApp(e.ID, a, purgeData); err != nil {
				return err
			}
		case store.TrashDB:
			if _, err := s.removeDB(e.ID, purgeData); err != nil {
				return err
			}
		}
	}
	if err := s.store.DeleteTrash(e.ID); err != nil {
		return err
	}
	if !live {
		detail := fmt.Sprintf("%s %s purged from the trash", kindNoun(e.Kind), e.ID)
		if purgeData {
			detail += " with its data"
		}
		s.emit(store.Event{Time: time.Now().UTC(), Type: "trash_purged", Project: e.Project, Name: e.ID, User: by, Detail: detail})
	}
	return nil
}

// GET /api/projects/{project}/trash
func (s *Server) listTrash(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	es, err := s.store.ListTrash(p.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []trashView{}
	for _, e := range es {
		if e.Project == p.Name {
			out = append(out, viewTrash(e))
		}
	}
	writeJSON(w, map[string]any{"trash_days": p.KeepsTrash(), "items": out})
}

// trashEntryOf loads the path's entry of the path's project (404 if none).
func (s *Server) trashEntryOf(w http.ResponseWriter, r *http.Request) (*store.TrashEntry, bool) {
	e, err := s.store.GetTrash(r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || err == nil && e.Project != r.PathValue("project") {
		httpErr(w, 404, fmt.Errorf("%s is not in the trash of %s", r.PathValue("id"), r.PathValue("project")))
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	if (e.Status == "purging" || e.Status == "restoring") && time.Now().Before(e.LeaseUntil) {
		httpErr(w, 409, fmt.Errorf("%s is being %s", e.ID, map[string]string{"purging": "purged", "restoring": "restored"}[e.Status]))
		return nil, false
	}
	return e, true
}

// DELETE /api/projects/{project}/trash/{id}[?purge_data=true]
func (s *Server) deleteTrash(w http.ResponseWriter, r *http.Request) {
	e, ok := s.trashEntryOf(w, r)
	if !ok {
		return
	}
	// The lease keeps the loop (and a second click) off it.
	e.Status, e.Owner, e.LeaseUntil = "purging", replicaID, time.Now().UTC().Add(trashLease)
	if err := s.store.PutTrash(e); err != nil {
		httpErr(w, 409, fmt.Errorf("changed meanwhile, try again: %w", err))
		return
	}
	if err := s.purgeTrash(r, e, r.URL.Query().Get("purge_data") == "true"); err != nil {
		e.Status, e.Error, e.Owner, e.LeaseUntil = "failed", err.Error(), "", time.Now().UTC().Add(trashRetry)
		s.store.PutTrash(e)
		httpErr(w, 502, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/projects/{project}/trash/{id}/restore
func (s *Server) restoreTrash(w http.ResponseWriter, r *http.Request) {
	e, ok := s.trashEntryOf(w, r)
	if !ok {
		return
	}
	if p, err := s.store.GetProject(e.Project); err != nil || !slices.Contains(p.Environments, e.Environment) {
		httpErr(w, 409, fmt.Errorf("environment %s of project %s no longer exists", e.Environment, e.Project))
		return
	}
	if _, err := s.store.GetSpec(e.ID); err == nil {
		httpErr(w, 409, fmt.Errorf("an app %s exists", e.ID))
		return
	}
	if _, err := s.store.GetDB(e.ID); err == nil {
		httpErr(w, 409, fmt.Errorf("a database %s exists", e.ID))
		return
	}
	var handler http.HandlerFunc
	var prefix string
	switch e.Kind {
	case store.TrashApp:
		a, err := e.App()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if code, err := s.checkRestoreApp(a); err != nil {
			httpErr(w, code, err)
			return
		}
		handler, prefix = s.putApp, "/api/apps/"
	case store.TrashDB:
		d, err := e.DB()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if err := s.dbQuota(d, nil); err != nil {
			httpErr(w, 422, err)
			return
		}
		handler, prefix = s.putDB, "/api/addons/"
	default:
		httpErr(w, 500, fmt.Errorf("unknown kind %q", e.Kind))
		return
	}
	e.Status, e.Owner, e.LeaseUntil = "restoring", replicaID, time.Now().UTC().Add(trashLease)
	if err := s.store.PutTrash(e); err != nil {
		httpErr(w, 409, fmt.Errorf("changed meanwhile, try again: %w", err))
		return
	}
	back := func(msg string) { // the record goes back to the trash
		if e.Kind == store.TrashApp {
			if a, err := e.App(); err == nil {
				s.stopApp(e.ID, a)
			}
		} else {
			s.stopDB(e.ID)
		}
		s.store.DeleteRecord(e.Kind, e.ID)
		e.Status, e.Owner, e.LeaseUntil = "", "", time.Time{}
		s.store.PutTrash(e)
		httpErr(w, 422, fmt.Errorf("restore: %s", msg))
	}
	// The record as it was, then a save of the same spec: the job,
	// backups, cron, links and the edge come back as on any save, env and
	// files from where they stayed.
	if err := s.store.PutRecordItems(e.Kind, e.ID, e.Items); err != nil {
		back(err.Error())
		return
	}
	if msg := s.internal(r, http.MethodPut, handler, prefix, e.ID, "", json.RawMessage(e.Items["spec"])); msg != "" {
		back(msg)
		return
	}
	if err := s.store.DeleteTrash(e.ID); err != nil {
		slog.Warn("trash: drop the restored entry", "id", e.ID, "err", err)
	}
	s.emit(store.Event{Time: time.Now().UTC(), Type: "trash_restored", Project: e.Project, Name: e.ID, User: who(r).Name,
		Detail: fmt.Sprintf("%s %s restored from the trash", kindNoun(e.Kind), e.ID)})
	writeJSON(w, map[string]any{"id": e.ID, "kind": e.Kind, "restored": true})
}

// checkRestoreApp: what a new app of this spec must pass before it may
// come back: its domains (claims), routes and edge ports free (409), the
// project's quota, its databases live.
func (s *Server) checkRestoreApp(a *app.App) (int, error) {
	if err := s.checkDomains(a, nil); err != nil {
		return 409, err
	}
	if err := s.checkRoutes(a, nil); err != nil {
		return 409, err
	}
	if err := s.checkTCPPorts(a); err != nil {
		return 409, err
	}
	for _, l := range a.Databases {
		if _, err := s.store.GetDB(l.DB); errors.Is(err, store.ErrNotFound) {
			if _, terr := s.store.GetTrash(l.DB); terr == nil {
				return 409, fmt.Errorf("database %s is in the trash: restore it first", l.DB)
			}
			return 409, fmt.Errorf("database %s no longer exists: purge the app, or re-create the database", l.DB)
		}
	}
	if err := s.appQuota(a, nil); err != nil {
		return 422, err
	}
	return 0, nil
}

// purgeTrashOf purges a project's entries (an environment's, or all with
// env ""): a torn-down environment or a deleted project takes its trash.
func (s *Server) purgeTrashOf(by, project, env string) error {
	es, err := s.store.ListTrash(project)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range es {
		if e.Project == project && (env == "" || e.Environment == env) {
			if err := s.purgeEntry(by, e, false); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", e.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}

// Trash purges expired entries every interval until ctx ends.
func (s *Server) Trash(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("trash", func() { s.trashOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) trashOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	es, err := s.store.ListTrash("")
	if err != nil {
		slog.Warn("trash: list", "err", err)
		return
	}
	for _, e := range es {
		switch {
		case now.Before(e.Expires):
		case e.Status != "" && e.Status != "failed" && now.Before(e.LeaseUntil): // another replica, or a restore
		case e.Status == "failed" && now.Before(e.LeaseUntil):
		default:
			s.expireTrash(e, now)
		}
	}
}

// expireTrash purges an expired entry under a lease (the entry itself,
// check-and-set).
func (s *Server) expireTrash(e *store.TrashEntry, now time.Time) {
	cur, err := s.store.GetTrash(e.ID) // the leader's copy (the list may be stale)
	if err != nil {
		return
	}
	if now.Before(cur.Expires) || cur.Status != "" && cur.Status != "failed" && now.Before(cur.LeaseUntil) {
		return // extended by a restore attempt, or taken meanwhile
	}
	e = cur
	e.Status, e.Owner, e.LeaseUntil = "purging", replicaID, now.Add(trashLease)
	if err := s.store.PutTrash(e); err != nil {
		return // another replica has it
	}
	if err := s.purgeEntry("trash", e, false); err != nil {
		slog.Warn("trash: purge", "id", e.ID, "err", err)
		e.Status, e.Error, e.Owner, e.LeaseUntil = "failed", err.Error(), "", now.Add(trashRetry)
		s.store.PutTrash(e)
		return
	}
	slog.Info("trash: purged", "id", e.ID, "kind", e.Kind)
}
