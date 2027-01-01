package server

// Temporary database credentials: a person's own user in a postgres,
// mysql or mariadb database for 15 minutes to a day, instead of the app's
// password or the SQL console.
//
// The user (tmp_<who>_<random>) is made through exec in the primary as
// the superuser, like the users per link (dbusers.go), readonly or
// readwrite (project admins). The record (no password) is written before
// the user, so the expiry loop drops it even if the answer never arrived;
// postgres also gets VALID UNTIL, so its password stops working on time
// even if the loop is late. A project's access policy can require an
// elevation in force (the credential then ends with it).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	tempCredMin       = 15 * time.Minute
	tempCredMax       = 24 * time.Hour
	tempCredDefault   = time.Hour
	tempCredsPerDB    = 50
	tempCredConns     = 5 // connections per credential
	tempCredsLeaseFor = 2 * time.Minute
)

var (
	tempCredKinds  = []string{"postgres", "mysql", "mariadb"}
	tempUserRe     = regexp.MustCompile(`^tmp_[a-z0-9]{0,10}_[0-9a-f]{6}$`)
	tempUserNameRe = regexp.MustCompile(`[^a-z0-9]+`)
)

// tempUser names a credential's user after who asked for it.
func tempUser(who string) string {
	n := tempUserNameRe.ReplaceAllString(strings.ToLower(who), "")
	if len(n) > 10 {
		n = n[:10]
	}
	return "tmp_" + n + "_" + randomHex(3)
}

func (s *Server) tempCredDB(w http.ResponseWriter, r *http.Request) *app.Database {
	d, err := s.store.GetDB(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil
	} else if err != nil {
		httpErr(w, 500, err)
		return nil
	}
	if !slices.Contains(tempCredKinds, d.Kind) {
		httpErr(w, 422, fmt.Errorf("temporary credentials are for postgres, mysql and mariadb, not %s", d.Kind))
		return nil
	}
	return d
}

// listTempCredentials: GET /api/addons/{name}/temp-credentials.
func (s *Server) listTempCredentials(w http.ResponseWriter, r *http.Request) {
	d := s.tempCredDB(w, r)
	if d == nil {
		return
	}
	cs, err := s.store.TempCredentials(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, cs)
}

// createTempCredential: POST /api/addons/{name}/temp-credentials {"role",
// "ttl_minutes","reason","database"} → the credential and its password (once).
func (s *Server) createTempCredential(w http.ResponseWriter, r *http.Request) {
	d := s.tempCredDB(w, r)
	if d == nil {
		return
	}
	var b struct {
		Role     string `json:"role"`
		TTL      int    `json:"ttl_minutes"`
		Reason   string `json:"reason"`
		Database string `json:"database"` // one inside the add-on ("" = the main one)
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&b); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	id := who(r)
	b.Role = cmpOr(b.Role, "readonly")
	ttl := tempCredDefault
	if b.TTL != 0 {
		ttl = time.Duration(b.TTL) * time.Minute
	}
	b.Reason = strings.TrimSpace(b.Reason)
	switch {
	case b.Role != "readonly" && b.Role != "readwrite":
		httpErr(w, 422, errors.New("role: readonly or readwrite"))
		return
	case b.Role == "readwrite" && !id.roleIn(d.Project).Allows(auth.Admin):
		httpErr(w, 403, errors.New("readwrite credentials need the project's admin"))
		return
	case ttl < tempCredMin || ttl > tempCredMax:
		httpErr(w, 422, errors.New("ttl_minutes: 15 to 1440"))
		return
	case len(b.Reason) > 200:
		httpErr(w, 422, errors.New("reason: at most 200 characters"))
		return
	}
	main := d.Name
	now := time.Now().UTC()
	expires := now.Add(ttl)
	// A project's access policy may require an elevation in force.
	if p, err := s.store.GetProject(d.Project); err == nil && p.Access != nil && p.Access.Credentials && id.Via != "root" {
		var until time.Time
		for _, e := range id.Elevations {
			if e.Project == d.Project && e.Until.After(now) && e.Until.After(until) {
				until = e.Until
			}
		}
		if until.IsZero() {
			httpErr(w, 403, fmt.Errorf("project %s gives temporary database credentials only with just-in-time access in force: ask for it first (flotila access)", d.Project))
			return
		}
		if expires.After(until) {
			expires = until // it ends with the elevation
		}
	}
	cs, err := s.store.TempCredentials(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if len(cs) >= tempCredsPerDB {
		httpErr(w, 422, fmt.Errorf("the database has %d temporary credentials; revoke some first", len(cs)))
		return
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		httpErr(w, 409, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	d, code, err := s.inDatabase(ctx, d, al, b.Database)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	where := ""
	if b.Database = ""; d.Name != main {
		b.Database, where = d.Name, " in "+d.Name
	}
	c := &store.TempCredential{User: tempUser(id.Name), DB: d.ID, Database: b.Database, Role: b.Role, By: id.Name, Reason: b.Reason, Created: now, Expires: expires}
	pw := randomHex(16)
	if err := s.store.PutTempCredential(c); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.dbExec(ctx, d, al, tempUserSQL(d, c, pw)); err != nil {
		s.store.DeleteTempCredential(d.ID, c.User)
		httpErr(w, 502, fmt.Errorf("creating the user: %w", err))
		return
	}
	addAuditNote(r, fmt.Sprintf("temporary credential %s (%s)%s until %s", c.User, c.Role, where, c.Expires.Format(time.RFC3339)))
	s.emit(store.Event{Time: now, Type: "db_credential", Project: d.Project, Name: d.ID, User: id.Name,
		Detail: fmt.Sprintf("%s made %s (%s)%s until %s%s", id.Name, c.User, c.Role, where, c.Expires.Format("Jan 2 15:04 MST"), orSuffix(" — ", c.Reason))})
	out := credentialsOf(d, pw, s.dbAddress(d.ID, app.MemberGroup(d.Primary)))
	out["user"] = c.User
	if u := out["url"]; u != "" {
		out["url"] = strings.Replace(u, app.DBUser+":", c.User+":", 1)
	}
	writeJSON(w, map[string]any{"credential": c, "password": pw, "connection": out})
}

func orSuffix(sep, s string) string {
	if s == "" {
		return ""
	}
	return sep + s
}

// revokeTempCredential: DELETE /api/addons/{name}/temp-credentials/{user}
// drops the user and ends its sessions now.
func (s *Server) revokeTempCredential(w http.ResponseWriter, r *http.Request) {
	d := s.tempCredDB(w, r)
	if d == nil {
		return
	}
	user := r.PathValue("user")
	cs, err := s.store.TempCredentials(d.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var c *store.TempCredential
	for _, x := range cs {
		if x.User == user {
			c = x
		}
	}
	if c == nil {
		httpErr(w, 404, store.ErrNotFound)
		return
	}
	if err := s.dropTempUser(r.Context(), d, c); err != nil {
		httpErr(w, 502, err)
		return
	}
	id := who(r)
	addAuditNote(r, "temporary credential "+c.User)
	s.emit(store.Event{Time: time.Now().UTC(), Type: "db_credential", Project: d.Project, Name: d.ID, User: id.Name,
		Detail: fmt.Sprintf("%s revoked %s (made by %s)", id.Name, c.User, c.By)})
	w.WriteHeader(http.StatusNoContent)
}

// dropTempUser ends the user's sessions, drops it and forgets it.
func (s *Server) dropTempUser(ctx context.Context, d *app.Database, c *store.TempCredential) error {
	if !tempUserRe.MatchString(c.User) { // never drop anything else
		return s.store.DeleteTempCredential(d.ID, c.User)
	}
	if c.Database != "" && d.Kind == "postgres" {
		// Its rights are in that database: they are dropped from there,
		// or are gone with it.
		al, err := s.primaryAlloc(d)
		if err != nil {
			return err
		}
		in, code, err := s.inDatabase(ctx, d, al, c.Database)
		if err == nil {
			d = in
		} else if code != 404 {
			return err
		}
	}
	if err := s.dropUserNow(ctx, d, c.User); err != nil {
		return err
	}
	return s.store.DeleteTempCredential(d.ID, c.User)
}

// dropUserNow ends a database user's sessions and drops it (what it
// owned goes to the shared user). user must be a validated [a-z0-9_]
// name.
func (s *Server) dropUserNow(ctx context.Context, d *app.Database, user string) error {
	al, err := s.primaryAlloc(d)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch d.Kind {
	case "postgres":
		_, err = s.psql(ctx, d, al,
			fmt.Sprintf(`SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE usename = '%s'`, user),
			fmt.Sprintf(`DO $$BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname = '%[1]s') THEN EXECUTE 'ALTER ROLE %[1]s NOLOGIN'; EXECUTE 'REASSIGN OWNED BY %[1]s TO %[2]s'; EXECUTE 'DROP OWNED BY %[1]s'; EXECUTE 'DROP ROLE %[1]s'; END IF; END$$`, user, app.DBUser))
	case "mysql", "mariadb":
		var pw, ids string
		if pw, err = s.store.DBPassword(d.ID); err != nil {
			return err
		}
		// Dropping a user leaves its sessions open: kill them first.
		ids, err = s.execOut(ctx, al, d.Kind, []string{"env", "MYSQL_PWD=" + pw, d.Kind, myCharset, "-uroot", "-N", "-B", "-e",
			fmt.Sprintf("SELECT id FROM information_schema.processlist WHERE user = '%s'", user)})
		if err != nil {
			return err
		}
		sql := []string{fmt.Sprintf("DROP USER IF EXISTS '%s'@'%%'", user)}
		for _, f := range strings.Fields(ids) {
			if strings.Trim(f, "0123456789") == "" {
				sql = append(sql, "KILL "+f)
			}
		}
		err = s.dbExec(ctx, d, al, []string{strings.Join(sql, ";\n")})
		if err != nil && strings.Contains(err.Error(), "Unknown thread id") {
			err = nil // it ended by itself in between
		}
	}
	return err
}

// tempUserSQL makes the user. Names are tmp_[a-z0-9_] and passwords hex:
// safe to quote.
func tempUserSQL(d *app.Database, c *store.TempCredential, pw string) []string {
	db := app.EngineDB(d.Kind, d.Name)
	if d.Kind == "postgres" {
		tables, seqs := "SELECT", "SELECT"
		if c.Role == "readwrite" {
			tables, seqs = "SELECT, INSERT, UPDATE, DELETE", "USAGE, SELECT, UPDATE"
		}
		out := []string{
			fmt.Sprintf(`CREATE ROLE %s LOGIN PASSWORD '%s' VALID UNTIL '%s' CONNECTION LIMIT %d`, c.User, pw, c.Expires.Format(time.RFC3339), tempCredConns),
			fmt.Sprintf(`GRANT CONNECT ON DATABASE %q TO %s`, db, c.User),
			fmt.Sprintf(`GRANT USAGE ON SCHEMA public TO %s`, c.User),
			fmt.Sprintf(`GRANT %s ON ALL TABLES IN SCHEMA public TO %s`, tables, c.User),
			fmt.Sprintf(`GRANT %s ON ALL SEQUENCES IN SCHEMA public TO %s`, seqs, c.User),
		}
		if c.Role == "readonly" {
			out = append(out, fmt.Sprintf(`ALTER ROLE %s SET default_transaction_read_only = on`, c.User))
		}
		return out
	}
	privs := "SELECT, SHOW VIEW"
	if c.Role == "readwrite" {
		privs = "SELECT, INSERT, UPDATE, DELETE, CREATE TEMPORARY TABLES, LOCK TABLES, EXECUTE, SHOW VIEW"
	}
	return []string{
		fmt.Sprintf("CREATE USER '%s'@'%%' IDENTIFIED BY '%s' WITH MAX_USER_CONNECTIONS %d", c.User, pw, tempCredConns),
		fmt.Sprintf("GRANT %s ON `%s`.* TO '%s'@'%%'", privs, myGrantName(db), c.User),
	}
}

// TempCredentials runs the expiry loop: expired users are dropped and
// their sessions ended, under a lease.
func (s *Server) TempCredentials(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("temp-credentials", func() { s.tempCredsOnce(ctx, time.Now().UTC()) })
		}
	}
}

func (s *Server) tempCredsOnce(ctx context.Context, now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeTempCredsLease(replicaID, now, now.Add(tempCredsLeaseFor)); err != nil || !held {
		return
	}
	cs, err := s.store.TempCredentials("")
	if err != nil {
		return
	}
	for _, c := range cs {
		if now.Before(c.Expires) {
			continue
		}
		d, err := s.store.GetDB(c.DB)
		if errors.Is(err, store.ErrNotFound) {
			if _, terr := s.store.GetTrash(c.DB); terr == nil {
				continue // in the trash: dropped after a restore, or forgotten by the purge
			}
			s.store.DeleteTempCredential(c.DB, c.User) // the database is gone, and its users
			continue
		} else if err != nil {
			continue
		}
		if err := s.dropTempUser(ctx, d, c); err != nil {
			slog.Warn("temporary credentials: drop", "db", c.DB, "user", c.User, "err", err)
			continue
		}
		s.emit(store.Event{Time: now, Type: "db_credential", Project: d.Project, Name: d.ID,
			Detail: fmt.Sprintf("%s (made by %s) expired and was dropped", c.User, c.By)})
	}
}
