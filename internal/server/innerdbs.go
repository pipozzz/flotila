package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Databases inside an add-on (a link's database, app/linkdb.go).
//
// Saving an app makes the database its link names next to the add-on's
// main one, with the app's own user in it (dbusers.go). The server is the
// record: what is there is listed from it, nothing is stored. flotila
// never drops one by itself: an app that goes leaves its database, and
// the project's admin deletes it when no app links to it.

// pgInnerDBs lists the databases inside d (postgres).
func (s *Server) pgInnerDBs(ctx context.Context, d *app.Database, al *api.Allocation) ([]string, error) {
	out, err := s.psql(ctx, d, al, fmt.Sprintf(`SELECT datname FROM pg_database WHERE NOT datistemplate AND datallowconn AND datname NOT IN ('postgres', '%s') AND datname ~ '%s' ORDER BY 1`, d.Name, app.InnerDBPattern))
	return strings.Fields(out), err
}

// applyDBUsers makes the server's databases and users match the links of
// the add-on: databases missing are made, users get their rights in the
// ones they link to and lose them in the others, drop goes.
func (s *Server) applyDBUsers(ctx context.Context, d *app.Database, al *api.Allocation, links []roleLink, pw map[string]string, drop []string) error {
	var inner []string
	for _, l := range links {
		if l.Database != "" && !slices.Contains(inner, l.Database) {
			inner = append(inner, l.Database)
		}
	}
	if d.Kind != "postgres" {
		var sql []string
		for _, n := range inner {
			sql = append(sql, fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s`", n),
				// The shared user takes the backups (render/innerdb.go).
				fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%%'", myGrantName(n), app.DBUser))
		}
		users, err := linkUsersSQL(d, links, pw, drop)
		if err != nil {
			return err
		}
		return s.dbExec(ctx, d, al, append(sql, users...))
	}

	have, err := s.pgInnerDBs(ctx, d, al)
	if err != nil {
		return err
	}
	if len(inner) == 0 && len(have) == 0 {
		sql, err := linkUsersSQL(d, links, pw, drop)
		if err != nil {
			return err
		}
		return s.dbExec(ctx, d, al, sql)
	}
	roles, err := pgRolesSQL(links, pw)
	if err != nil {
		return err
	}
	if len(roles) > 0 {
		if _, err := s.psql(ctx, d, al, roles...); err != nil {
			return err
		}
	}
	ext, err := pgInnerExtSQL(d)
	if err != nil {
		return err
	}
	for _, n := range inner {
		if slices.Contains(have, n) {
			continue
		}
		if _, err := s.psql(ctx, d, al, fmt.Sprintf(`CREATE DATABASE %q`, n), fmt.Sprintf(`REVOKE ALL ON DATABASE %q FROM PUBLIC`, n)); err != nil {
			return fmt.Errorf("creating the database %s: %w", n, err)
		}
		have = append(have, n)
		slog.Info("database made inside an add-on", "addon", d.ID, "database", n)
	}
	var users []string
	for _, l := range links {
		if !slices.Contains(users, l.User) {
			users = append(users, l.User)
		}
	}
	for _, n := range append([]string{d.Name}, have...) {
		main := n == d.Name
		var here []roleLink
		for _, l := range links {
			if l.Database == n || main && l.Database == "" {
				here = append(here, l)
			}
		}
		var sql []string
		switch {
		case main && len(inner) > 0:
			sql = append(sql, pgCloseSQL(d.Name, links))
		case !main && len(here) > 0: // one made by hand stays as it is
			sql = append(append(sql, ext...), fmt.Sprintf(`REVOKE ALL ON DATABASE %q FROM PUBLIC`, n))
		}
		for _, u := range users {
			if !slices.ContainsFunc(here, func(l roleLink) bool { return l.User == u }) {
				// Linked elsewhere now: its tables stay, for the next owner.
				sql = append(sql, fmt.Sprintf(`REASSIGN OWNED BY %s TO %s`, u, app.DBUser),
					fmt.Sprintf(`REVOKE ALL ON DATABASE %q FROM %s`, n, u))
			}
		}
		for _, u := range drop {
			sql = append(sql, pgDisownSQL(u))
		}
		for _, l := range here {
			if !main && l.Role == "owner" {
				sql = append(sql, fmt.Sprintf(`GRANT CREATE ON DATABASE %q TO %s`, n, l.User), pgAdoptSQL(l.User))
			}
		}
		sql = append(sql, pgGrantsSQL(n, here)...)
		if len(sql) == 0 {
			continue
		}
		if _, err := s.psqlIn(ctx, d, al, n, sql...); err != nil {
			return fmt.Errorf("database %s: %w", n, err)
		}
	}
	if len(drop) == 0 {
		return nil
	}
	var sql []string
	for _, u := range drop {
		sql = append(sql, pgDropRoleSQL(u))
	}
	_, err = s.psql(ctx, d, al, sql...)
	return err
}

// pgInnerExtSQL: the extensions of the add-on, for a database inside it
// (its owner may not make most of them).
func pgInnerExtSQL(d *app.Database) ([]string, error) {
	var sql []string
	for _, e := range d.Extensions {
		sql = append(sql, fmt.Sprintf("CREATE EXTENSION IF NOT EXISTS %q", e))
	}
	more, err := pgExtSQL(d)
	return append(sql, more...), err
}

// pgCloseSQL lets only granted roles connect to the main database, once
// there are others inside the add-on: by default Postgres lets everyone.
// Roles that could connect until now keep it, except users that link only
// to a database of their own.
func pgCloseSQL(name string, links []roleLink) string {
	var not []string
	for _, l := range links {
		if l.Database != "" {
			not = append(not, quoteLit(l.User))
		}
	}
	if len(not) == 0 {
		not = []string{"''"}
	}
	return fmt.Sprintf(`DO $$DECLARE r record; BEGIN
IF EXISTS (SELECT FROM pg_database d, aclexplode(coalesce(d.datacl, acldefault('d', d.datdba))) a WHERE d.datname = '%[1]s' AND a.grantee = 0) THEN
FOR r IN SELECT rolname FROM pg_roles WHERE rolcanlogin AND NOT rolsuper AND rolname NOT IN (%[2]s) LOOP EXECUTE format('GRANT CONNECT, TEMP ON DATABASE %%I TO %%I', '%[1]s', r.rolname); END LOOP;
EXECUTE format('REVOKE ALL ON DATABASE %%I FROM PUBLIC', '%[1]s');
END IF; END$$`, name, strings.Join(not, ", "))
}

// pgAdoptSQL makes u the owner of everything the shared user owns in the
// current database but extensions' objects: after a restore, or when the
// database gets a new owner. Sequences last: a column's follows its table.
func pgAdoptSQL(u string) string {
	const own = `o.rolname = '` + app.DBUser + `' AND n.nspname !~ '^pg_' AND n.nspname <> 'information_schema' AND n.nspname !~ '^_?timescaledb'`
	ext := func(class, oid string) string {
		return ` AND NOT EXISTS (SELECT FROM pg_depend x WHERE x.classid = '` + class + `'::regclass AND x.objid = ` + oid + ` AND x.deptype = 'e')`
	}
	return `DO $$DECLARE r record; BEGIN FOR r IN
SELECT 1 AS k, format('SCHEMA %I', n.nspname) AS what FROM pg_namespace n JOIN pg_roles o ON o.oid = n.nspowner WHERE n.nspname <> 'public' AND ` + own + ext("pg_namespace", "n.oid") + `
UNION ALL SELECT CASE c.relkind WHEN 'S' THEN 3 ELSE 2 END, format('%s %I.%I', CASE c.relkind WHEN 'S' THEN 'SEQUENCE' WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW' WHEN 'f' THEN 'FOREIGN TABLE' ELSE 'TABLE' END, n.nspname, c.relname) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace JOIN pg_roles o ON o.oid = c.relowner WHERE c.relkind IN ('r','p','v','m','S','f') AND ` + own + ext("pg_class", "c.oid") + `
UNION ALL SELECT 2, format('TYPE %I.%I', n.nspname, t.typname) FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace JOIN pg_roles o ON o.oid = t.typowner WHERE (t.typtype IN ('e','d','r') OR t.typtype = 'c' AND EXISTS (SELECT FROM pg_class c WHERE c.oid = t.typrelid AND c.relkind = 'c')) AND ` + own + ext("pg_type", "t.oid") + `
UNION ALL SELECT 2, format('ROUTINE %s', p.oid::regprocedure) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace JOIN pg_roles o ON o.oid = p.proowner WHERE ` + own + ext("pg_proc", "p.oid") + `
ORDER BY 1 LOOP EXECUTE 'ALTER ' || r.what || ' OWNER TO ` + u + `'; END LOOP; END$$`
}

// myGrantName is a database's name in a MySQL GRANT, where _ matches any
// character.
func myGrantName(n string) string { return strings.ReplaceAll(n, "_", `\_`) }

// Restores drop and make the tables again, so the grants on them and
// their owner are gone (or another add-on's): once the restore job of a
// database ends, its users get their rights again.

const dbResyncPrefix = "flotila/db-resync/"

// noteRestore records that restore id (of an add-on or an app) runs.
func (s *Server) noteRestore(name, id string) error {
	d, err := s.store.GetDB(name)
	if errors.Is(err, store.ErrNotFound) {
		return nil // an app's own backup
	} else if err != nil {
		return err
	}
	if !slices.Contains(app.LinkRoleKinds, d.Kind) {
		return nil
	}
	return s.store.PutVar("default", dbResyncPrefix+name, map[string]string{"restore": id, "since": strconv.FormatInt(time.Now().Unix(), 10)})
}

// reconcileRestoredUsers syncs the users of databases whose restore ended
// (idempotent, on every replica; called with the build reconcile).
func (s *Server) reconcileRestoredUsers() {
	if s.writable() != nil {
		return
	}
	metas, _, err := s.nomad.Variables().PrefixList(dbResyncPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return
	}
	for _, m := range metas {
		id := strings.TrimPrefix(m.Path, dbResyncPrefix)
		rec, err := s.store.GetVar("default", m.Path)
		if err != nil || rec == nil {
			continue
		}
		since, _ := strconv.ParseInt(rec["since"], 10, 64)
		if v, _ := s.restoreState(id); v != nil && v.ID == rec["restore"] {
			if v.Status == "running" || v.Status == "queued" && time.Since(time.Unix(since, 0)) < time.Hour {
				continue
			}
		} else if time.Since(time.Unix(since, 0)) < time.Minute {
			continue // not registered yet
		}
		d, err := s.store.GetDB(id)
		if err == nil {
			if _, err := s.primaryAlloc(d); err != nil {
				continue // not running: next round
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			err = s.syncDBUsers(ctx, id, nil, "")
			cancel()
			if err != nil {
				slog.Warn("database users after a restore", "db", id, "err", err)
				continue
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			continue
		}
		if cur, err := s.store.GetVar("default", m.Path); err == nil && cur["restore"] == rec["restore"] {
			s.store.PutVar("default", m.Path, nil)
		}
	}
}

// innerDB is one database of GET /api/addons/{name}/databases.
type innerDB struct {
	Name string `json:"name"`
	Main bool   `json:"main,omitempty"`
	Size int64  `json:"size"`
	// Apps link to it; the ones without a role use the shared user.
	Apps []innerApp `json:"apps"`
}

type innerApp struct {
	App  string `json:"app"`
	Role string `json:"role,omitempty"`
}

// dbApps: who links to which database of the add-on ("" = the main one).
func (s *Server) dbApps(db string) (map[string][]innerApp, error) {
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	out := map[string][]innerApp{}
	for _, id := range ids {
		a, err := s.store.Get(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		for _, l := range a.Databases {
			if x := (innerApp{App: a.ID, Role: l.Role}); l.DB == db && !slices.Contains(out[l.Database], x) {
				out[l.Database] = append(out[l.Database], x)
			}
		}
	}
	return out, nil
}

// innerDBs lists the add-on's databases with their sizes from the server.
func (s *Server) innerDBs(ctx context.Context, d *app.Database, al *api.Allocation) ([]innerDB, error) {
	var out string
	var err error
	if d.Kind == "postgres" {
		out, err = s.psql(ctx, d, al, fmt.Sprintf(`SELECT datname, pg_database_size(oid) FROM pg_database WHERE datname = '%[1]s' OR NOT datistemplate AND datallowconn AND datname <> 'postgres' AND datname ~ '%[2]s' ORDER BY datname <> '%[1]s', 1`, d.Name, app.InnerDBPattern))
		out = strings.ReplaceAll(out, "|", "\t")
	} else {
		pw, perr := s.store.DBPassword(d.ID)
		if perr != nil {
			return nil, perr
		}
		out, err = s.execOut(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + pw, d.Kind, myCharset, "-u" + app.DBUser, "-N", "-B", "-e",
			fmt.Sprintf("SELECT s.schema_name, COALESCE(SUM(t.data_length + t.index_length), 0) FROM information_schema.schemata s LEFT JOIN information_schema.tables t ON t.table_schema = s.schema_name WHERE s.schema_name = '%[1]s' OR s.schema_name NOT IN ('mysql', 'sys', 'information_schema', 'performance_schema') AND s.schema_name REGEXP '%[2]s' GROUP BY s.schema_name ORDER BY s.schema_name <> '%[1]s', 1", d.Name, app.InnerDBPattern)})
	}
	if err != nil {
		return nil, err
	}
	apps, err := s.dbApps(d.ID)
	if err != nil {
		return nil, err
	}
	dbs := []innerDB{}
	for line := range strings.Lines(out) {
		name, size, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			continue
		}
		x := innerDB{Name: name, Main: name == d.Name}
		x.Size, _ = strconv.ParseInt(size, 10, 64)
		if x.Apps = apps[name]; x.Main {
			x.Apps = apps[""]
		}
		if x.Apps == nil {
			x.Apps = []innerApp{}
		}
		dbs = append(dbs, x)
	}
	return dbs, nil
}

// innerAddon loads the add-on and its running primary.
func (s *Server) innerAddon(w http.ResponseWriter, r *http.Request) (*app.Database, *api.Allocation) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return nil, nil
	}
	if !slices.Contains(app.LinkRoleKinds, d.Kind) {
		httpErr(w, 422, fmt.Errorf("databases inside an add-on are for %s, not %s", strings.Join(app.LinkRoleKinds, ", "), d.Kind))
		return nil, nil
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		httpErr(w, 409, fmt.Errorf("the database is not running: %w", err))
		return nil, nil
	}
	return d, al
}

// inDatabase is the add-on as seen from one of the databases inside it
// (the console and the schema browser take "database"): the record with that
// database's name. An empty name or the main one is the add-on itself.
func (s *Server) inDatabase(ctx context.Context, d *app.Database, al *api.Allocation, name string) (*app.Database, int, error) {
	if name == "" || name == d.Name {
		return d, 0, nil
	}
	if err := app.ValidInnerDB(d.Kind, d.Name, name); err != nil {
		return nil, 422, err
	}
	out, err := "", error(nil)
	if d.Kind == "postgres" {
		out, err = s.psql(ctx, d, al, "SELECT 1 FROM pg_database WHERE datname = '"+name+"'")
	} else {
		out, err = s.myRoot(ctx, d, al, 15*time.Second, "SELECT 1 FROM information_schema.schemata WHERE schema_name = '"+name+"'")
	}
	if err != nil {
		return nil, 502, err
	}
	if strings.TrimSpace(out) != "1" {
		return nil, 404, fmt.Errorf("no database %s in %s", name, d.ID)
	}
	in := *d
	in.Name = name
	return &in, 0, nil
}

// askedDatabase is inDatabase for a request that may name one: it answers
// the error itself and returns nil.
func (s *Server) askedDatabase(w http.ResponseWriter, r *http.Request, d *app.Database, al *api.Allocation, name string) *app.Database {
	in, code, err := s.inDatabase(r.Context(), d, al, name)
	if err != nil {
		httpErr(w, code, err)
		return nil
	}
	return in
}

// getInnerDBs: GET /api/addons/{name}/databases.
func (s *Server) getInnerDBs(w http.ResponseWriter, r *http.Request) {
	d, al := s.innerAddon(w, r)
	if d == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	dbs, err := s.innerDBs(ctx, d, al)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"addon": d.ID, "kind": d.Kind, "databases": dbs})
}

// deleteInnerDB: DELETE /api/addons/{name}/databases/{database} (the
// project's admin) drops one that no app links to, with its data.
func (s *Server) deleteInnerDB(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("database")
	d, al := s.innerAddon(w, r)
	if d == nil {
		return
	}
	if err := app.ValidInnerDB(d.Kind, d.Name, name); err != nil {
		httpErr(w, 422, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	dbs, err := s.innerDBs(ctx, d, al)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	i := slices.IndexFunc(dbs, func(x innerDB) bool { return x.Name == name })
	if i < 0 {
		httpErr(w, 404, fmt.Errorf("no database %s in %s", name, d.ID))
		return
	}
	var users []string
	for _, a := range dbs[i].Apps {
		users = append(users, a.App)
	}
	// An app in the trash comes back with its link: it counts.
	trash, err := s.store.ListTrash(d.Project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, e := range trash {
		a, err := e.App()
		if err != nil {
			continue
		}
		if slices.ContainsFunc(a.Databases, func(l app.DBLink) bool { return l.DB == d.ID && l.Database == name }) {
			users = append(users, e.ID+" (in the trash)")
		}
	}
	if len(users) > 0 {
		httpErr(w, 409, fmt.Errorf("%s use the database %s: unlink them first", strings.Join(users, ", "), name))
		return
	}
	if d.Kind == "postgres" {
		_, err = s.psql(ctx, d, al,
			fmt.Sprintf(`REVOKE CONNECT ON DATABASE %q FROM PUBLIC`, name),
			fmt.Sprintf(`SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE datname = '%s' AND pid <> pg_backend_pid()`, name),
			fmt.Sprintf(`DROP DATABASE IF EXISTS %q`, name))
	} else {
		err = s.dbExec(ctx, d, al, []string{
			fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO '%s'@'%%'", myGrantName(name), app.DBUser), // so the revoke has something to take
			fmt.Sprintf("REVOKE ALL PRIVILEGES ON `%s`.* FROM '%s'@'%%'", myGrantName(name), app.DBUser),
			fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", name)})
	}
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	addAuditNote(r, "database "+name)
	id := who(r)
	s.emit(store.Event{Time: time.Now().UTC(), Type: "db_user", Project: d.Project, Name: d.ID, User: id.Name,
		Detail: fmt.Sprintf("%s deleted the database %s", id.Name, name)})
	w.WriteHeader(http.StatusNoContent)
}
