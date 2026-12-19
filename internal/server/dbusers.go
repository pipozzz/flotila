package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Database users per link (a link's role, app/linkuser.go).
//
// A link with a role connects as the app's own user (app.LinkUser) with
// a password of its own, kept in flotila/db-users/<db> (user → password,
// readable only by the control plane) and copied into the app's link
// variables under app.LinkUserKey(db). Saving the app creates or updates
// the user through exec in the database's primary, then grants every
// role user of that database its rights again (new tables included);
// removing the link or the app drops the user. Replicas get the users
// through replication. Rotating the database's password rotates these
// too.

func dbUsersPath(db string) string { return "flotila/db-users/" + db }

// linkUserWait bounds how long a save waits for a database that is still
// starting (an apply creates the database and the app together).
const linkUserWait = 3 * time.Minute

// roleLink is one link with a role: the app and its link.
type roleLink struct {
	App  string `json:"app"`
	User string `json:"user"`
	Role string `json:"role"`
}

// roleLinks lists the links with a role to database db over every app,
// with a (when not nil) in place of its stored record.
func (s *Server) roleLinks(db string, a *app.App) ([]roleLink, error) {
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	var out []roleLink
	for _, id := range ids {
		x := a
		if a == nil || id != a.ID {
			if x, err = s.store.Get(id); err != nil {
				continue
			}
		}
		for _, l := range x.Databases {
			if l.DB == db && l.Role != "" {
				out = append(out, roleLink{App: x.ID, User: app.LinkUser(x.ID), Role: l.Role})
			}
		}
	}
	if a != nil && !slices.Contains(ids, a.ID) {
		for _, l := range a.Databases {
			if l.DB == db && l.Role != "" {
				out = append(out, roleLink{App: a.ID, User: app.LinkUser(a.ID), Role: l.Role})
			}
		}
	}
	slices.SortFunc(out, func(x, y roleLink) int { return strings.Compare(x.User, y.User) })
	return out, nil
}

// linkUserPasswords adds the passwords of a's own users to its link
// passwords (made on first use).
func (s *Server) linkUserPasswords(a *app.App, pw map[string]string) error {
	for _, l := range a.Databases {
		if l.Role == "" {
			continue
		}
		users, err := s.store.GetVar("default", dbUsersPath(l.DB))
		if err != nil {
			return err
		}
		user := app.LinkUser(a.ID)
		if users[user] == "" {
			if users == nil {
				users = map[string]string{}
			}
			users[user] = store.NewPassword()
			if err := s.store.PutVar("default", dbUsersPath(l.DB), users); err != nil {
				return err
			}
		}
		pw[app.LinkUserKey(l.DB)] = users[user]
	}
	return nil
}

// checkOwners: at most one owner link per database (the owner owns the
// tables).
func (s *Server) checkOwners(a *app.App) error {
	for _, l := range a.Databases {
		if l.Role != "owner" {
			continue
		}
		links, err := s.roleLinks(l.DB, a)
		if err != nil {
			return err
		}
		for _, o := range links {
			if o.Role == "owner" && o.App != a.ID {
				return fmt.Errorf("database %q: app %s is its owner already (one owner per database; this link can be readwrite)", l.DB, o.App)
			}
		}
	}
	return nil
}

// syncLinkUsers makes the databases a links to (and those old linked to
// with a role) match: users created, rights granted, removed ones
// dropped. a is nil when the app is deleted.
func (s *Server) syncLinkUsers(ctx context.Context, a, old *app.App) error {
	dbs := map[string]bool{}
	id := ""
	if a != nil {
		id = a.ID
		for _, l := range a.Databases {
			if l.Role != "" {
				dbs[l.DB] = true
			}
		}
	}
	if old != nil {
		id = old.ID
		for _, l := range old.Databases {
			if l.Role != "" {
				dbs[l.DB] = true
			}
		}
	}
	var errs []error
	for _, db := range slices.Sorted(maps.Keys(dbs)) {
		if err := s.syncDBUsers(ctx, db, a, id); err != nil {
			errs = append(errs, fmt.Errorf("database %s: %w", db, err))
		}
	}
	return errors.Join(errs...)
}

// syncDBUsers applies the users of database db: the role links of every
// app (a in place of the stored record of app id; a nil: id is gone).
func (s *Server) syncDBUsers(ctx context.Context, db string, a *app.App, id string) error {
	d, err := s.store.GetDB(db)
	if errors.Is(err, store.ErrNotFound) {
		return nil // removed: its users went with it
	} else if err != nil {
		return err
	}
	if !slices.Contains(app.LinkRoleKinds, d.Kind) {
		return nil
	}
	var links []roleLink
	if a != nil {
		links, err = s.roleLinks(db, a)
	} else {
		links, err = s.roleLinks(db, nil)
		links = slices.DeleteFunc(links, func(l roleLink) bool { return l.App == id })
	}
	if err != nil {
		return err
	}
	users, err := s.store.GetVar("default", dbUsersPath(db))
	if err != nil {
		return err
	}
	var drop []string
	keep := map[string]bool{}
	for _, l := range links {
		keep[l.User] = true
	}
	for u := range users {
		if !keep[u] {
			drop = append(drop, u)
		}
	}
	slices.Sort(drop)
	sql, err := linkUsersSQL(d, links, users, drop)
	if err != nil {
		return err
	}
	if sql == nil {
		return nil
	}
	if err := s.dbExecWait(ctx, d, sql); err != nil {
		return err
	}
	if len(drop) > 0 {
		for _, u := range drop {
			delete(users, u)
		}
		return s.store.PutVar("default", dbUsersPath(db), users)
	}
	return nil
}

// dbExecWait runs SQL statements in the database's primary as its
// superuser, waiting while it starts.
func (s *Server) dbExecWait(ctx context.Context, d *app.Database, sql []string) error {
	ctx, cancel := context.WithTimeout(ctx, linkUserWait)
	defer cancel()
	var err error
	for {
		var al *api.Allocation
		if al, err = s.primaryAlloc(d); err == nil {
			if err = s.dbExec(ctx, d, al, sql); err == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the database is not ready: %w", err)
		case <-time.After(3 * time.Second):
		}
	}
}

func (s *Server) dbExec(ctx context.Context, d *app.Database, al *api.Allocation, sql []string) error {
	switch d.Kind {
	case "postgres":
		_, err := s.psql(ctx, d, al, sql...)
		return err
	case "mysql", "mariadb":
		pw, err := s.store.DBPassword(d.ID)
		if err != nil {
			return err
		}
		_, err = s.execOut(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + pw, d.Kind, "-uroot", "-e", strings.Join(sql, ";\n")})
		return err
	}
	return fmt.Errorf("%s has no users per link", d.Kind)
}

// linkUsersSQL is what makes the database's users match links (drop:
// users of links that are gone). Passwords and names are hex and
// [a-z0-9_]: safe to quote.
func linkUsersSQL(d *app.Database, links []roleLink, pw map[string]string, drop []string) ([]string, error) {
	if len(links) == 0 && len(drop) == 0 {
		return nil, nil
	}
	db := app.EngineDB(d.Kind, d.Name)
	var out []string
	switch d.Kind {
	case "postgres":
		// Who creates tables: the shared user, and the owner link's user.
		creators := []string{app.DBUser}
		for _, l := range links {
			if l.Role == "owner" {
				creators = append(creators, l.User)
			}
		}
		// Every role first: default privileges name the owner's.
		for _, l := range links {
			p := pw[l.User]
			if p == "" {
				return nil, fmt.Errorf("no password for %s", l.User)
			}
			out = append(out, fmt.Sprintf(`DO $$BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '%[1]s') THEN CREATE ROLE %[1]s LOGIN PASSWORD '%[2]s'; ELSE ALTER ROLE %[1]s LOGIN PASSWORD '%[2]s'; END IF; END$$`, l.User, p))
		}
		for _, l := range links {
			out = append(out, fmt.Sprintf(`GRANT CONNECT, TEMP ON DATABASE %q TO %s`, db, l.User))
			if l.Role != "owner" {
				// A former owner hands its tables back; then only what
				// the role grants below.
				out = append(out,
					fmt.Sprintf(`REASSIGN OWNED BY %s TO %s`, l.User, app.DBUser),
					fmt.Sprintf(`REVOKE ALL ON ALL TABLES IN SCHEMA public FROM %s`, l.User),
					fmt.Sprintf(`REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM %s`, l.User),
					fmt.Sprintf(`REVOKE CREATE ON SCHEMA public FROM %s`, l.User))
			}
			out = append(out, fmt.Sprintf(`GRANT USAGE ON SCHEMA public TO %s`, l.User))
			var tables, seqs string
			switch l.Role {
			case "owner":
				tables, seqs = "ALL", "ALL"
				out = append(out, fmt.Sprintf(`GRANT CREATE ON SCHEMA public TO %s`, l.User),
					// The owner owns the tables the shared user made (a
					// restore, earlier migrations), so it can alter them.
					fmt.Sprintf(`DO $$DECLARE r record; BEGIN FOR r IN SELECT c.relname, c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace JOIN pg_roles o ON o.oid = c.relowner WHERE n.nspname = 'public' AND o.rolname = '%s' AND c.relkind IN ('r','p','v','m','S','f') LOOP EXECUTE format(CASE r.relkind WHEN 'S' THEN 'ALTER SEQUENCE %%I OWNER TO %s' WHEN 'v' THEN 'ALTER VIEW %%I OWNER TO %s' WHEN 'm' THEN 'ALTER MATERIALIZED VIEW %%I OWNER TO %s' WHEN 'f' THEN 'ALTER FOREIGN TABLE %%I OWNER TO %s' ELSE 'ALTER TABLE %%I OWNER TO %s' END, r.relname); END LOOP; END$$`,
						app.DBUser, l.User, l.User, l.User, l.User, l.User))
			case "readwrite":
				tables, seqs = "SELECT, INSERT, UPDATE, DELETE", "USAGE, SELECT, UPDATE"
			default:
				tables, seqs = "SELECT", "SELECT"
			}
			out = append(out,
				fmt.Sprintf(`GRANT %s ON ALL TABLES IN SCHEMA public TO %s`, tables, l.User),
				fmt.Sprintf(`GRANT %s ON ALL SEQUENCES IN SCHEMA public TO %s`, seqs, l.User))
			for _, c := range creators {
				if c == l.User {
					continue
				}
				out = append(out,
					fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public REVOKE ALL ON TABLES FROM %s`, c, l.User),
					fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public REVOKE ALL ON SEQUENCES FROM %s`, c, l.User),
					fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT %s ON TABLES TO %s`, c, tables, l.User),
					fmt.Sprintf(`ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT %s ON SEQUENCES TO %s`, c, seqs, l.User))
			}
		}
		for _, u := range drop {
			// What it owned goes back to the shared user.
			out = append(out, fmt.Sprintf(`DO $$BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname = '%[1]s') THEN EXECUTE 'REASSIGN OWNED BY %[1]s TO %[2]s'; EXECUTE 'DROP OWNED BY %[1]s'; EXECUTE 'DROP ROLE %[1]s'; END IF; END$$`, u, app.DBUser))
		}
	case "mysql", "mariadb":
		for _, l := range links {
			p := pw[l.User]
			if p == "" {
				return nil, fmt.Errorf("no password for %s", l.User)
			}
			privs := map[string]string{"owner": "ALL PRIVILEGES", "readwrite": "SELECT, INSERT, UPDATE, DELETE, CREATE TEMPORARY TABLES, LOCK TABLES, EXECUTE", "readonly": "SELECT, SHOW VIEW"}[l.Role]
			out = append(out,
				fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%%' IDENTIFIED BY '%s'", l.User, p),
				fmt.Sprintf("ALTER USER '%s'@'%%' IDENTIFIED BY '%s'", l.User, p),
				fmt.Sprintf("REVOKE ALL PRIVILEGES, GRANT OPTION FROM '%s'@'%%'", l.User),
				fmt.Sprintf("GRANT %s ON `%s`.* TO '%s'@'%%'", privs, db, l.User))
		}
		for _, u := range drop {
			out = append(out, fmt.Sprintf("DROP USER IF EXISTS '%s'@'%%'", u))
		}
	default:
		return nil, fmt.Errorf("%s has no users per link", d.Kind)
	}
	return out, nil
}

// rotateLinkUsers gives every link user of d a new password (after the
// shared one rotated): set in the database (MySQL keeps the old one
// next to it until the grace ends), stored, and copied into the link
// variables, which restarts the apps.
func (s *Server) rotateLinkUsers(ctx context.Context, d *app.Database) error {
	users, err := s.store.GetVar("default", dbUsersPath(d.ID))
	if err != nil || len(users) == 0 {
		return err
	}
	links, err := s.roleLinks(d.ID, nil)
	if err != nil {
		return err
	}
	next := map[string]string{}
	for _, l := range links {
		next[l.User] = store.NewPassword()
	}
	if len(next) == 0 {
		return nil
	}
	var sql []string
	for _, u := range slices.Sorted(maps.Keys(next)) {
		switch d.Kind {
		case "postgres":
			sql = append(sql, fmt.Sprintf(`ALTER ROLE %s PASSWORD '%s'`, u, next[u]))
		case "mysql":
			sql = append(sql, fmt.Sprintf("ALTER USER '%s'@'%%' IDENTIFIED BY '%s' RETAIN CURRENT PASSWORD", u, next[u]))
		case "mariadb":
			sql = append(sql, fmt.Sprintf("ALTER USER '%s'@'%%' IDENTIFIED BY '%s'", u, next[u]))
		}
	}
	if err := s.dbExecWait(ctx, d, sql); err != nil {
		return err
	}
	for u, p := range next {
		users[u] = p
	}
	if err := s.store.PutVar("default", dbUsersPath(d.ID), users); err != nil {
		return err
	}
	return s.putLinkUserPasswords(d.ID, links, users)
}

// putLinkUserPasswords copies the users' passwords into the link
// variables of their apps (every group: services, cron, release, runs).
func (s *Server) putLinkUserPasswords(db string, links []roleLink, users map[string]string) error {
	byApp := map[string]string{}
	for _, l := range links {
		byApp[l.App] = users[l.User]
	}
	metas, _, err := s.nomad.Variables().PrefixList("nomad/jobs/", &api.QueryOptions{Namespace: "default"})
	if err != nil {
		return err
	}
	key := app.LinkUserKey(db)
	for _, m := range metas {
		job, _, ok := strings.Cut(strings.TrimPrefix(m.Path, "nomad/jobs/"), "/")
		if !ok {
			continue
		}
		pw, ok := byApp[job]
		if !ok {
			continue
		}
		items, err := s.store.GetVar("default", m.Path)
		if err != nil {
			return err
		}
		if v, ok := items[key]; !ok || v == pw {
			continue
		}
		items[key] = pw
		if err := s.store.PutVar("default", m.Path, items); err != nil {
			return err
		}
	}
	return nil
}

// dropOldLinkPasswords ends the MySQL grace for the link users.
func (s *Server) dropOldLinkPasswords(ctx context.Context, d *app.Database, al *api.Allocation) error {
	if d.Kind != "mysql" {
		return nil
	}
	users, err := s.store.GetVar("default", dbUsersPath(d.ID))
	if err != nil || len(users) == 0 {
		return err
	}
	var sql []string
	for _, u := range slices.Sorted(maps.Keys(users)) {
		sql = append(sql, fmt.Sprintf("ALTER USER IF EXISTS '%s'@'%%' DISCARD OLD PASSWORD", u))
	}
	return s.dbExec(ctx, d, al, sql)
}

// getDBUsers: GET /api/dbs/{name}/users: the links with users of their
// own ({"users":[{"app","user","role"}]}; no passwords).
func (s *Server) getDBUsers(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	links, err := s.roleLinks(d.ID, nil)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if links == nil {
		links = []roleLink{}
	}
	writeJSON(w, map[string]any{"db": d.ID, "supported": slices.Contains(app.LinkRoleKinds, d.Kind), "shared_user": app.DBUser, "users": links})
}

// logLinkUsers logs a failed best-effort sync (an app deleted).
func logLinkUsers(err error, id string) {
	if err != nil {
		slog.Warn("database users", "app", id, "err", err)
	}
}
