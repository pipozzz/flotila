package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Postgres extensions per database (Database.PGExtensions, app/pgext.go).
//
// Saving a running database creates its pg_extensions with CREATE
// EXTENSION IF NOT EXISTS through exec in the primary; one that is not
// running yet (new, restarting) gets them from the maintenance loop,
// which retries every extRetry while a wanted name is not in the
// record's ExtApplied (flotila/db-maintenance/<db>). Nothing is dropped
// automatically: tables may use an extension taken off the list, so the
// list shows it as left installed and the project's admin drops it.

// extRetry spaces the loop's tries after a failed one.
const extRetry = time.Minute

// extSaveWait bounds how long a save waits for the extensions.
const extSaveWait = 30 * time.Second

// pgExtPending: the wanted extensions not created yet.
func pgExtPending(d *app.Database, m *store.DBMaint) []string {
	var out []string
	for _, e := range d.PGExtensions {
		if !slices.Contains(m.ExtApplied, e) {
			out = append(out, e)
		}
	}
	return out
}

// pgExtSQL: the statements creating the database's extensions (allowed
// names only; Validate checked them, this checks again).
func pgExtSQL(d *app.Database) ([]string, error) {
	var sql []string
	for _, e := range d.PGExtensions {
		if !d.PGExtensionAllowed(e) {
			return nil, fmt.Errorf("extension %q is not allowed", e)
		}
		sql = append(sql, app.PGExtensionSQL(e))
	}
	return sql, nil
}

// applyPGExtensions creates d's extensions in the running primary al and
// records the outcome.
func (s *Server) applyPGExtensions(ctx context.Context, d *app.Database, al *api.Allocation) error {
	sql, err := pgExtSQL(d)
	if err == nil && len(sql) > 0 {
		_, err = s.psql(ctx, d, al, sql...)
	}
	now := time.Now().UTC()
	s.store.UpdateMaint(d.ID, func(m *store.DBMaint) error {
		m.ExtTried, m.ExtError = now, ""
		if err != nil {
			m.ExtError = err.Error()
			return nil
		}
		m.ExtApplied = slices.Sorted(slices.Values(d.PGExtensions))
		return nil
	})
	return err
}

// pgExtOnSave creates the extensions of a database just saved when it
// runs: "created", or "pending" (the loop creates them) with the reason.
func (s *Server) pgExtOnSave(ctx context.Context, d *app.Database) (string, string) {
	if d.Kind != "postgres" || len(d.PGExtensions) == 0 {
		return "", ""
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		return "pending", "created when the database runs"
	}
	ctx, cancel := context.WithTimeout(ctx, extSaveWait)
	defer cancel()
	if err := s.applyPGExtensions(ctx, d, al); err != nil {
		return "pending", err.Error()
	}
	return "created", ""
}

// pgExtStep (the maintenance loop) retries pending extensions.
func (s *Server) pgExtStep(ctx context.Context, d *app.Database, m *store.DBMaint, now time.Time) {
	if len(pgExtPending(d, m)) == 0 || now.Sub(m.ExtTried) < extRetry {
		return
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		return // not running: next round
	}
	if err := s.applyPGExtensions(ctx, d, al); err != nil {
		slog.Warn("pg_extensions", "db", d.ID, "err", err)
	}
}

// pgExtRow is one extension of GET /api/addons/{name}/extensions.
type pgExtRow struct {
	Name             string `json:"name"`
	DefaultVersion   string `json:"default_version,omitempty"`   // the image's
	InstalledVersion string `json:"installed_version,omitempty"` // empty: not installed
	Comment          string `json:"comment,omitempty"`
	// Available: the image has it (false: listed but missing).
	Available bool `json:"available"`
	Allowed   bool `json:"allowed"` // may be in pg_extensions
	Wanted    bool `json:"wanted"`  // in pg_extensions
	// Left: installed, allowed, off the list: it stays until dropped.
	Left bool `json:"left,omitempty"`
	// Droppable: the project's admin may drop it (DELETE .../{ext}).
	Droppable bool `json:"droppable,omitempty"`
}

type pgExtView struct {
	DB      string   `json:"addon"`
	Wanted  []string `json:"wanted"`
	Allowed []string `json:"allowed"`
	Pending []string `json:"pending"`
	// The last create: when and its error.
	Tried *time.Time `json:"tried,omitempty"`
	Error string     `json:"error,omitempty"`
	// Extensions: the live list (null when the database is not running:
	// LiveError says why).
	Extensions []pgExtRow `json:"extensions"`
	LiveError  string     `json:"live_error,omitempty"`
}

// pgExtQuery lists the allowed and the installed extensions as JSON.
func pgExtQuery(allowed []string) string {
	names := make([]string, len(allowed))
	for i, n := range allowed {
		names[i] = quoteLit(n)
	}
	return `SELECT coalesce(json_agg(json_build_object('name', name, 'default_version', coalesce(default_version, ''), 'installed_version', coalesce(installed_version, ''), 'comment', coalesce(comment, '')) ORDER BY name), '[]') FROM pg_available_extensions WHERE installed_version IS NOT NULL OR name IN (` + strings.Join(names, ", ") + `)`
}

// pgExtRows merges the live answer with the database's settings.
func pgExtRows(d *app.Database, live []pgExtRow) []pgExtRow {
	allowed := d.PGExtensionsAllowed()
	seen := map[string]bool{}
	out := []pgExtRow{}
	for _, r := range live {
		seen[r.Name] = true
		r.Available = true
		r.Allowed = slices.Contains(allowed, r.Name)
		r.Wanted = slices.Contains(d.PGExtensions, r.Name)
		r.Droppable = r.InstalledVersion != "" && pgExtDropErr(d, r.Name) == nil
		r.Left = r.Droppable
		out = append(out, r)
	}
	for _, n := range d.PGExtensions {
		if !seen[n] {
			out = append(out, pgExtRow{Name: n, Allowed: slices.Contains(allowed, n), Wanted: true})
		}
	}
	slices.SortFunc(out, func(a, b pgExtRow) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// pgExtDropErr: why the extension may not be dropped (nil: it may).
func pgExtDropErr(d *app.Database, name string) error {
	switch {
	case !slices.Contains(app.PGContrib, name):
		return fmt.Errorf("extension %q: only extensions of the allow list (%s) can be dropped here", name, strings.Join(app.PGContrib, ", "))
	case slices.Contains(d.PGExtensions, name):
		return fmt.Errorf("extension %q is in the database's pg_extensions: take it off the list first", name)
	case name == "pg_stat_statements" && d.InsightsOn():
		return errors.New("pg_stat_statements: query insights use it; turn insights off first")
	}
	return nil
}

func (s *Server) pgExtDB(w http.ResponseWriter, r *http.Request) *app.Database {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return nil
	}
	if d.Kind != "postgres" {
		httpErr(w, 422, errors.New("extensions are for postgres databases"))
		return nil
	}
	return d
}

// getPGExtensions: GET /api/addons/{name}/extensions.
func (s *Server) getPGExtensions(w http.ResponseWriter, r *http.Request) {
	d := s.pgExtDB(w, r)
	if d == nil {
		return
	}
	m, err := s.store.GetMaint(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := pgExtView{DB: d.ID, Wanted: d.PGExtensions, Allowed: d.PGExtensionsAllowed(), Pending: pgExtPending(d, m), Error: m.ExtError}
	if v.Wanted == nil {
		v.Wanted = []string{}
	}
	if v.Pending == nil {
		v.Pending = []string{}
	}
	if !m.ExtTried.IsZero() {
		v.Tried = &m.ExtTried
	}
	if al, err := s.primaryAlloc(d); err != nil {
		v.LiveError = err.Error()
	} else if out, err := s.psql(r.Context(), d, al, pgExtQuery(v.Allowed)); err != nil {
		v.LiveError = err.Error()
	} else {
		var live []pgExtRow
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &live); err != nil {
			v.LiveError = fmt.Sprintf("unexpected answer from psql: %.200s", out)
		} else {
			v.Extensions = pgExtRows(d, live)
		}
	}
	writeJSON(w, v)
}

// dropPGExtension: DELETE /api/addons/{name}/extensions/{ext} (the
// project's admin): DROP EXTENSION without CASCADE, so objects that use
// it keep it.
func (s *Server) dropPGExtension(w http.ResponseWriter, r *http.Request) {
	d := s.pgExtDB(w, r)
	if d == nil {
		return
	}
	name := r.PathValue("ext")
	if err := pgExtDropErr(d, name); err != nil {
		code := 409
		if !slices.Contains(app.PGContrib, name) {
			code = 422
		}
		httpErr(w, code, err)
		return
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	if _, err := s.psql(r.Context(), d, al, fmt.Sprintf(`DROP EXTENSION IF EXISTS "%s"`, name)); err != nil {
		if strings.Contains(err.Error(), "depend") {
			httpErr(w, 409, fmt.Errorf("objects use %s: %w", name, err))
			return
		}
		httpErr(w, 502, err)
		return
	}
	s.store.UpdateMaint(d.ID, func(m *store.DBMaint) error {
		if !slices.Contains(m.ExtApplied, name) {
			return store.ErrNoChange
		}
		m.ExtApplied = slices.DeleteFunc(m.ExtApplied, func(e string) bool { return e == name })
		return nil
	})
	slog.Info("extension dropped", "db", d.ID, "extension", name)
	writeJSON(w, map[string]string{"addon": d.ID, "dropped": name})
}
