package server

// Database users made by hand (issue: users for people and tools that
// are not apps of the cluster, a BI tool, a migration runner).
//
// They live next to the links' users: the password in
// flotila/db-users/<db> under the user's name, the record
// (app.ManualDBUser: role, schema, by, when) under
// app.ManualDBUserKey(name). syncDBUsers treats them like link users
// without an app: created and granted with the same SQL on every sync
// (new tables included), never dropped because no link names them.
// Creating, rotating and deleting is the project's admin's; the
// password is in the answer once and never in a GET.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	manualUsersPerDB = 50
	manualUserWait   = 90 * time.Second
)

// manualUsers are the hand-made users in a db-users variable's items.
func manualUsers(items map[string]string) []roleLink {
	var out []roleLink
	for k, v := range items {
		u := app.ManualDBUserOf(k)
		if u == "" {
			continue
		}
		var m app.ManualDBUser
		if json.Unmarshal([]byte(v), &m) != nil || items[u] == "" {
			continue
		}
		l := roleLink{User: u, Role: m.Role, Schema: m.Schema, Manual: true, RotateWithDB: m.RotateWithDB, By: m.By}
		if !m.Created.IsZero() {
			l.Created = &m.Created
		}
		if !m.Rotated.IsZero() {
			l.Rotated = &m.Rotated
		}
		out = append(out, l)
	}
	slices.SortFunc(out, func(x, y roleLink) int { return strings.Compare(x.User, y.User) })
	return out
}

// setManualRotated stamps a manual user's record with the time of its
// new password.
func setManualRotated(items map[string]string, user string, at time.Time) {
	var m app.ManualDBUser
	if json.Unmarshal([]byte(items[app.ManualDBUserKey(user)]), &m) != nil {
		return
	}
	m.Rotated = at
	b, _ := json.Marshal(m)
	items[app.ManualDBUserKey(user)] = string(b)
}

// manualUserConn is how to connect as the user (credentialsOf with its
// name and password).
func (s *Server) manualUserConn(d *app.Database, user, pw string) map[string]string {
	out := credentialsOf(d, pw, s.dbAddress(d.ID, app.MemberGroup(d.Primary)))
	out["user"] = user
	if u := out["url"]; u != "" {
		out["url"] = strings.Replace(u, app.DBUser+":", user+":", 1)
	}
	return out
}

// createDBUser: POST /api/addons/{name}/users {"user","role","schema",
// "rotate_with_db"} → the user, its password (once) and how to connect.
func (s *Server) createDBUser(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	var b struct {
		User string `json:"user"`
		app.ManualDBUser
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&b); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	b.Role = cmpOr(b.Role, "readonly")
	if b.Schema == "public" {
		b.Schema = ""
	}
	if err := app.ValidateManualDBUser(d.Kind, b.User, b.ManualDBUser); err != nil {
		httpErr(w, 422, err)
		return
	}
	if _, err := s.primaryAlloc(d); err != nil {
		httpErr(w, 409, fmt.Errorf("the database is not running: %w", err))
		return
	}
	users, err := s.store.GetVar("default", dbUsersPath(d.ID))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	links, err := s.roleLinks(d.ID, nil)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	manual := manualUsers(users)
	if _, taken := users[b.User]; taken {
		httpErr(w, 409, fmt.Errorf("the database has a user %s already", b.User))
		return
	}
	if len(manual) >= manualUsersPerDB {
		httpErr(w, 422, fmt.Errorf("the database has %d users made by hand; delete some first", len(manual)))
		return
	}
	if b.Role == "owner" {
		for _, l := range append(links, manual...) {
			if l.Role == "owner" {
				httpErr(w, 409, fmt.Errorf("%s is the database's owner already (one owner per database: it owns the tables)", cmpOr(l.App, l.User)))
				return
			}
		}
	}
	id := who(r)
	now := time.Now().UTC()
	b.By, b.Created, b.Rotated = id.Name, now, time.Time{}
	rec, _ := json.Marshal(b.ManualDBUser)
	pw := store.NewPassword()
	if users == nil {
		users = map[string]string{}
	}
	users[b.User], users[app.ManualDBUserKey(b.User)] = pw, string(rec)
	// Stored first: a sync that runs meanwhile keeps it, and a crash
	// leaves a user the next sync makes (or a delete removes).
	if err := s.store.PutVar("default", dbUsersPath(d.ID), users); err != nil {
		httpErr(w, 500, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), manualUserWait)
	defer cancel()
	if err := s.syncDBUsers(ctx, d.ID, nil, ""); err != nil {
		s.forgetManualUser(context.Background(), d, b.User)
		httpErr(w, 502, fmt.Errorf("creating the user: %w", err))
		return
	}
	scope := ""
	if b.Schema != "" {
		scope = ", schema " + b.Schema
	}
	addAuditNote(r, fmt.Sprintf("database user %s (%s%s)", b.User, b.Role, scope))
	s.emit(store.Event{Time: now, Type: "db_user", Project: d.Project, Name: d.ID, User: id.Name,
		Detail: fmt.Sprintf("%s made the user %s (%s%s)", id.Name, b.User, b.Role, scope)})
	view := manualUsers(map[string]string{b.User: pw, app.ManualDBUserKey(b.User): string(rec)})[0]
	writeJSON(w, map[string]any{"user": view, "password": pw, "connection": s.manualUserConn(d, b.User, pw)})
}

// forgetManualUser undoes a failed create: dropped (best effort) and
// removed from the variable.
func (s *Server) forgetManualUser(ctx context.Context, d *app.Database, user string) {
	s.dropUserNow(ctx, d, user)
	users, err := s.store.GetVar("default", dbUsersPath(d.ID))
	if err != nil {
		return
	}
	delete(users, user)
	delete(users, app.ManualDBUserKey(user))
	s.store.PutVar("default", dbUsersPath(d.ID), users)
}

// manualUserOf answers 404 unless user is one made by hand in d.
func (s *Server) manualUserOf(w http.ResponseWriter, d *app.Database, user string) (map[string]string, bool) {
	users, err := s.store.GetVar("default", dbUsersPath(d.ID))
	if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	if users[user] == "" {
		httpErr(w, 404, store.ErrNotFound)
		return nil, false
	}
	if _, ok := users[app.ManualDBUserKey(user)]; !ok {
		httpErr(w, 422, fmt.Errorf("%s is a link's user: it follows its app's link and rotates with the database's password", user))
		return nil, false
	}
	return users, true
}

// rotateDBUser: POST /api/addons/{name}/users/{user}/rotate → a new
// password (once). The old one stops working at once; open sessions
// stay.
func (s *Server) rotateDBUser(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	user := r.PathValue("user")
	users, ok := s.manualUserOf(w, d, user)
	if !ok {
		return
	}
	al, err := s.primaryAlloc(d)
	if err != nil {
		httpErr(w, 409, fmt.Errorf("the database is not running: %w", err))
		return
	}
	old, pw, now := users[user], store.NewPassword(), time.Now().UTC()
	users[user] = pw
	setManualRotated(users, user, now)
	if err := s.store.PutVar("default", dbUsersPath(d.ID), users); err != nil {
		httpErr(w, 500, err)
		return
	}
	sql := fmt.Sprintf("ALTER USER '%s'@'%%' IDENTIFIED BY '%s'", user, pw)
	if d.Kind == "postgres" {
		sql = fmt.Sprintf(`ALTER ROLE %s PASSWORD '%s'`, user, pw)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.dbExec(ctx, d, al, []string{sql}); err != nil {
		if cur, gerr := s.store.GetVar("default", dbUsersPath(d.ID)); gerr == nil && cur[user] == pw {
			cur[user] = old
			s.store.PutVar("default", dbUsersPath(d.ID), cur)
		}
		httpErr(w, 502, fmt.Errorf("setting the password: %w", err))
		return
	}
	id := who(r)
	addAuditNote(r, "database user "+user)
	s.emit(store.Event{Time: now, Type: "db_user", Project: d.Project, Name: d.ID, User: id.Name,
		Detail: fmt.Sprintf("%s rotated the password of %s", id.Name, user)})
	var view roleLink
	for _, m := range manualUsers(users) {
		if m.User == user {
			view = m
		}
	}
	writeJSON(w, map[string]any{"user": view, "password": pw, "connection": s.manualUserConn(d, user, pw)})
}

// deleteDBUser: DELETE /api/addons/{name}/users/{user} ends the user's
// sessions and drops it (what it owned goes to the shared user).
func (s *Server) deleteDBUser(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	user := r.PathValue("user")
	if _, ok := s.manualUserOf(w, d, user); !ok {
		return
	}
	if err := s.dropUserNow(r.Context(), d, user); err != nil {
		httpErr(w, 502, fmt.Errorf("dropping the user: %w", err))
		return
	}
	users, err := s.store.GetVar("default", dbUsersPath(d.ID))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	delete(users, user)
	delete(users, app.ManualDBUserKey(user))
	if err := s.store.PutVar("default", dbUsersPath(d.ID), users); err != nil {
		httpErr(w, 500, err)
		return
	}
	id := who(r)
	addAuditNote(r, "database user "+user)
	s.emit(store.Event{Time: time.Now().UTC(), Type: "db_user", Project: d.Project, Name: d.ID, User: id.Name,
		Detail: fmt.Sprintf("%s dropped the user %s", id.Name, user)})
	w.WriteHeader(http.StatusNoContent)
}
