package server

import (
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
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// Table restore: chosen tables of a postgres, mysql or mariadb backup
// restored into the running database without touching the rest
// (render/tablerestore.go). The tables a snapshot holds are read by a
// short job (fetch + pg_restore -l, or the dump's table headers) and
// cached per database in flotila/backup-tables/<db>, so the restore that
// follows the listing checks its names without another job. Requested
// names are checked against that list; the restore script checks again
// that each one is in the dump before it loads anything.

const tablesCachePrefix = "flotila/backup-tables/"

// tablesCacheMax: listings kept per database.
const tablesCacheMax = 8

type tablesEntry struct {
	Key      string    `json:"key"` // repo/from/requested snapshot ID
	Snapshot string    `json:"snapshot"`
	Tables   []string  `json:"tables"`
	At       time.Time `json:"at"`
}

func (s *Server) tablesCache(name string) []tablesEntry {
	v, err := s.store.GetVar("default", tablesCachePrefix+name)
	if err != nil || v == nil {
		return nil
	}
	var es []tablesEntry
	json.Unmarshal([]byte(v["entries"]), &es)
	return es
}

func (s *Server) cacheTables(name string, e tablesEntry) {
	es := slices.DeleteFunc(s.tablesCache(name), func(x tablesEntry) bool { return x.Key == e.Key })
	es = append([]tablesEntry{e}, es...)
	if len(es) > tablesCacheMax {
		es = es[:tablesCacheMax]
	}
	b, _ := json.Marshal(es)
	if len(b) > 48<<10 { // a variable holds 64 KiB: keep only this one, or none
		es = es[:1]
		if b, _ = json.Marshal(es); len(b) > 48<<10 {
			return
		}
	}
	if err := s.store.PutVar("default", tablesCachePrefix+name, map[string]string{"entries": string(b)}); err != nil {
		slog.Warn("table restore: cache the listing", "db", name, "err", err)
	}
}

// snapshotTables returns the snapshot's full ID and the tables its dump
// holds; from is the database whose backups it is (d or another of the
// same kind), repo "" or "copy", database one inside the add-on or "".
// code is the HTTP status for err.
func (s *Server) snapshotTables(d *app.Database, from, snap, repo, database string) (string, []string, int, error) {
	key := repo + "/" + from + "/" + snap
	if database != "" {
		key += "/" + database
	}
	for _, e := range s.tablesCache(d.ID) {
		if e.Key == key {
			return e.Snapshot, e.Tables, 200, nil
		}
	}
	// The snapshot must be one of from's (in that repository).
	var snaps []snapshot
	var code int
	var err error
	if repo == "copy" {
		snaps, code, err = s.listCopySnapshots(from)
	} else {
		snaps, code, err = s.listSnapshots(from, from, render.PreRestoreTag(from))
	}
	if err != nil {
		return "", nil, code, err
	}
	sn, ok := findSnapshot(snaps, snap)
	if !ok {
		return "", nil, 404, fmt.Errorf("no snapshot %s of %s", snap, from)
	}
	id := render.TablesJobID(d.ID)
	vars := map[string]string(nil)
	if repo == "copy" {
		if vars, err = s.withCopyKeys(map[string]string{"FLOTILA_REPO_COPY": "1"}); err != nil {
			return "", nil, 409, err
		}
	}
	if err := s.store.PutVar(render.SystemNamespace, store.EnvPath(id), vars); err != nil {
		return "", nil, 500, err
	}
	req := newBuildID()
	if _, _, err := s.nomad.Jobs().Register(render.TablesJob(d, req, sn.ID, database), sysW); err != nil {
		return "", nil, 502, err
	}
	al, err := s.waitOneShot(id, "flotila.req", req, 5*time.Minute)
	if err != nil {
		return "", nil, 504, errors.New("timed out reading the backup's tables")
	}
	out, _ := s.allocLogs(al, "list", "stdout")
	if al.ClientStatus != "complete" || failed(al) {
		msg, _ := s.allocLogs(al, "fetch", "stderr")
		if m, _ := s.allocLogs(al, "list", "stderr"); strings.TrimSpace(m) != "" {
			msg = m
		}
		if database != "" && strings.Contains(msg, "not found in snapshot") {
			return "", nil, 404, fmt.Errorf("the backup holds no database %s", database)
		}
		return "", nil, 502, fmt.Errorf("reading the backup's tables: %s", lastLines(msg, 5))
	}
	tables := parseTables(d.Kind, out)
	s.cacheTables(d.ID, tablesEntry{Key: key, Snapshot: sn.ID, Tables: tables, At: time.Now().UTC()})
	return sn.ID, tables, 200, nil
}

// parseTables keeps the listed tables a restore can name, sorted; TimescaleDB's
// internal chunks are left out.
func parseTables(kind, out string) []string {
	tables := []string{}
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "_timescaledb") || !app.ValidTableName(kind, l) || slices.Contains(tables, l) {
			continue
		}
		tables = append(tables, l)
	}
	slices.Sort(tables)
	return tables
}

// tablesFrom checks ?from= / the body's from: another database of the
// same kind the caller sees, or d itself.
func (s *Server) tablesFrom(w http.ResponseWriter, r *http.Request, d *app.Database, from string) (string, bool) {
	if from == "" || from == d.ID {
		return d.ID, true
	}
	if src, err := s.store.GetDB(from); err != nil || src.Kind != d.Kind || !who(r).sees(src.Project) {
		httpErr(w, 422, fmt.Errorf("from: no %s database %q", d.Kind, from))
		return "", false
	}
	return from, true
}

// getBackupTables: GET /api/addons/{name}/backups/{snapshot}/tables
// [?repo=copy][&from=<db>][&database=<one inside>], the tables a snapshot's dump holds.
func (s *Server) getBackupTables(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	if !app.TableRestoreKinds[d.Kind] {
		httpErr(w, 422, fmt.Errorf("%s backups do not restore table by table (postgres, mysql and mariadb do)", d.Kind))
		return
	}
	snap := r.PathValue("snapshot")
	if !snapRe.MatchString(snap) {
		httpErr(w, 400, errors.New("snapshot: a restic snapshot ID"))
		return
	}
	repo := r.URL.Query().Get("repo")
	if repo != "" && repo != "copy" {
		httpErr(w, 422, errors.New(`repo: "copy" (the second repository) or empty`))
		return
	}
	from, ok := s.tablesFrom(w, r, d, r.URL.Query().Get("from"))
	if !ok {
		return
	}
	database, err := innerName(d, r.URL.Query().Get("database"))
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	full, tables, code, err := s.snapshotTables(d, from, snap, repo, database)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, map[string]any{"snapshot": full, "kind": d.Kind, "tables": tables})
}

// innerName is the name of a database inside d a request asks for; "" for
// its main one.
func innerName(d *app.Database, name string) (string, error) {
	if name == "" || name == d.Name {
		return "", nil
	}
	return name, app.ValidInnerDB(d.Kind, d.Name, name)
}

// restoreTables is POST /api/addons/{name}/restore with tables: they land
// under a new name next to the live ones (target rename, the default) or
// under their own names (target original: created where missing, or with
// replace their rows replaced after a pre-restore backup of them).
func (s *Server) restoreTables(w http.ResponseWriter, r *http.Request, d *app.Database, body restoreReq) {
	if !app.TableRestoreKinds[d.Kind] {
		httpErr(w, 422, fmt.Errorf("tables: %s backups do not restore table by table (postgres, mysql and mariadb do)", d.Kind))
		return
	}
	if body.Mask {
		httpErr(w, 422, errors.New("mask: not with tables"))
		return
	}
	target := cmpOr(body.Target, app.TablesRename)
	if target != app.TablesRename && target != app.TablesOriginal {
		httpErr(w, 422, errors.New(`target: "rename" (new names next to the tables) or "original" (their own names)`))
		return
	}
	if body.Replace && target != app.TablesOriginal {
		httpErr(w, 422, errors.New(`replace: only with target "original"`))
		return
	}
	if len(body.Tables) == 0 {
		httpErr(w, 422, errors.New("tables: name at least one table"))
		return
	}
	if len(body.Tables) > app.MaxRestoreTables {
		httpErr(w, 422, fmt.Errorf("tables: at most %d per restore", app.MaxRestoreTables))
		return
	}
	for _, t := range body.Tables {
		n := strings.TrimSpace(t)
		if d.Kind == "postgres" && !strings.Contains(n, ".") {
			n = "public." + n
		}
		if !app.ValidTableName(d.Kind, n) {
			httpErr(w, 422, fmt.Errorf("tables: %q is not a plain table name", t))
			return
		}
	}
	from, ok := s.tablesFrom(w, r, d, body.From)
	if !ok {
		return
	}
	if !s.dbHealthy(d.ID) {
		httpErr(w, 409, fmt.Errorf("database %s is not running and healthy yet; restore once it is", d.ID))
		return
	}
	database, err := innerName(d, body.Database)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if database != "" { // it must be there: only an app's link makes one
		al, err := s.primaryAlloc(d)
		if err != nil {
			httpErr(w, 409, err)
			return
		}
		if s.askedDatabase(w, r, d, al, database) == nil {
			return
		}
	}
	full, avail, code, err := s.snapshotTables(d, from, body.Snapshot, body.Repo, database)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	tables, err := app.PickTables(d.Kind, body.Tables, avail)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	targets := app.TableTargets(d.Kind, tables, target, time.Now().UTC().Format("20060102150405"))
	pw, err := s.store.DBPassword(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	secrets := map[string]string{"PASSWORD": pw}
	if body.Repo == "copy" {
		if secrets, err = s.withCopyKeys(secrets); err != nil {
			httpErr(w, 409, err)
			return
		}
		secrets["FLOTILA_REPO_COPY"] = "1"
	}
	var as []string
	for _, t := range targets {
		as = append(as, t.Table+" as "+t.As)
	}
	note := "tables " + strings.Join(as, ", ") + " from " + full[:min(8, len(full))]
	if database != "" {
		note += " in the database " + database
	}
	if body.Replace {
		note += "; rows replaced"
	}
	addAuditNote(r, note)
	tr := render.TableRestore{Tables: targets, Target: target, Replace: body.Replace, Database: database}
	id, code, err := s.beginRestore(d.ID, full, secrets, func(id string) *api.Job { return render.TableRestoreJob(d, id, full, tr) })
	if err != nil {
		httpErr(w, code, err)
		return
	}
	out := map[string]any{"name": d.ID, "restore_id": id, "snapshot": full, "target": target, "replace": body.Replace, "tables": targets}
	if database != "" {
		out["database"] = database
	}
	if body.Replace {
		out["pre_restore_tag"] = render.PreRestoreTag(d.ID)
	}
	writeJSON(w, out)
}

// removeTableRestore drops a deleted database's listing job, its keys and
// the cached listings.
func (s *Server) removeTableRestore(name string) {
	s.purgeJob(render.TablesJobID(name), sysW)
	s.store.PutVar(render.SystemNamespace, store.EnvPath(render.TablesJobID(name)), nil)
	s.store.PutVar("default", tablesCachePrefix+name, nil)
}
