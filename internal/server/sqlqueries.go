package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Saved queries of the SQL console: a statement (or redis command) with
// typed :name parameters under a name, a user's own
// (flotila/sql-queries/user/<name>) or shared with the project
// (flotila/sql-queries/<project>), for one database or every database of
// its kind; plus the built-in library (sqllibrary.go). They run through
// POST /api/addons/{id}/query with "saved": the same roles, read-only role,
// session gate and audit as a typed statement, the parameters bound as
// literals (sqlparams.go). A query that writes is saved and run only by
// the project's admins.

const sqlQueryTextMax = 16 << 10

type savedQueryView struct {
	store.SavedQuery
	// CanDelete: the caller may delete (or replace) it.
	CanDelete bool `json:"can_delete,omitempty"`
}

// queryFor: the query applies to database d.
func queryFor(q store.SavedQuery, d *app.Database) bool {
	if q.Kind != d.Kind {
		return false
	}
	if q.Shared && q.Project != d.Project {
		return false
	}
	return q.Database == "" || q.Database == d.ID
}

// savedQueriesFor lists the queries of database d the caller sees: own,
// the project's shared ones, then the built-in library.
func (s *Server) savedQueriesFor(id identity, d *app.Database) ([]savedQueryView, error) {
	var mine, shared []store.SavedQuery
	if ownerRe.MatchString(id.Name) {
		own, err := s.store.SQLQueries(store.SQLQueryPath("", id.Name))
		if err != nil {
			return nil, err
		}
		mine = own
	}
	sh, err := s.store.SQLQueries(store.SQLQueryPath(d.Project, ""))
	if err != nil {
		return nil, err
	}
	shared = sh
	out := []savedQueryView{}
	byName := func(a, b savedQueryView) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	}
	for _, list := range [][]store.SavedQuery{mine, shared} {
		part := []savedQueryView{}
		for _, q := range list {
			if !queryFor(q, d) {
				continue
			}
			can := !q.Shared || q.Owner == id.Name || id.roleIn(d.Project).Allows(auth.Deployer)
			if q.Write && !id.roleIn(d.Project).Allows(auth.Admin) {
				can = q.Owner == id.Name && !q.Shared
			}
			part = append(part, savedQueryView{SavedQuery: q, CanDelete: can})
		}
		slices.SortStableFunc(part, byName)
		out = append(out, part...)
	}
	for _, q := range queryLibrary(d.Kind) {
		out = append(out, savedQueryView{SavedQuery: q})
	}
	return out, nil
}

// findSavedQuery finds a query of database d by its ID, else by its name
// when only one has it (errAmbiguousQuery otherwise).
func (s *Server) findSavedQuery(id identity, d *app.Database, ref string) (*savedQueryView, error) {
	list, err := s.savedQueriesFor(id, d)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(list, func(q savedQueryView) bool { return q.ID == ref }); i >= 0 {
		return &list[i], nil
	}
	var found []int
	for i, q := range list {
		if strings.EqualFold(q.Name, strings.TrimSpace(ref)) {
			found = append(found, i)
		}
	}
	switch len(found) {
	case 0:
		return nil, store.ErrNotFound
	case 1:
		return &list[found[0]], nil
	}
	return nil, errAmbiguousQuery
}

var errAmbiguousQuery = errors.New("several saved queries have this name: give its ID (the list shows them)")

func (s *Server) dbOf(w http.ResponseWriter, r *http.Request) (*app.Database, bool) {
	d, err := s.store.GetDB(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return d, true
}

func consoleKind(kind string) bool {
	switch kind {
	case "postgres", "mysql", "mariadb", "redis", "valkey":
		return true
	}
	return false
}

// listSavedQueries: GET /api/addons/{id}/queries
func (s *Server) listSavedQueries(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbOf(w, r)
	if !ok {
		return
	}
	if !consoleKind(d.Kind) {
		writeJSON(w, map[string]any{"queries": []savedQueryView{}})
		return
	}
	out, err := s.savedQueriesFor(who(r), d)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"queries": out})
}

type saveQueryReq struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	SQL         string             `json:"sql"`
	Write       bool               `json:"write"`
	Params      []store.QueryParam `json:"params"`
	Shared      bool               `json:"shared"`
	// Scope: "database" (default: this database) or "kind" (every
	// database of its kind: in the project when shared, else anywhere).
	Scope string `json:"scope"`
}

// validSavedQuery normalizes a query to save for database d.
func validSavedQuery(id identity, d *app.Database, req saveQueryReq) (store.SavedQuery, error) {
	q := store.SavedQuery{Name: strings.TrimSpace(req.Name), Description: strings.TrimSpace(req.Description),
		SQL: strings.TrimSpace(req.SQL), Write: req.Write, Params: req.Params, Kind: d.Kind, Shared: req.Shared}
	if q.Name == "" || utf8.RuneCountInString(q.Name) > 60 || strings.IndexFunc(q.Name, unicode.IsControl) >= 0 {
		return q, errors.New("name: 1 to 60 characters")
	}
	if utf8.RuneCountInString(q.Description) > 500 || !utf8.ValidString(q.Description) {
		return q, errors.New("description: at most 500 characters")
	}
	if q.SQL == "" || len(q.SQL) > sqlQueryTextMax || !utf8.ValidString(q.SQL) {
		return q, fmt.Errorf("sql: a statement of at most %d KiB", sqlQueryTextMax>>10)
	}
	if !consoleKind(d.Kind) {
		return q, fmt.Errorf("saved queries are for postgres, mysql, mariadb, redis and valkey, not %s", d.Kind)
	}
	if err := consoleClientCommand(d.Kind, q.SQL); err != nil {
		return q, err
	}
	switch req.Scope {
	case "", "database":
		q.Database = d.ID
	case "kind":
	default:
		return q, errors.New("scope: database or kind")
	}
	if err := validQueryParams(d.Kind, q.SQL, q.Params); err != nil {
		return q, err
	}
	if q.Shared {
		q.Project = d.Project
		if !id.roleIn(d.Project).Allows(auth.Deployer) {
			return q, fmt.Errorf("sharing queries with project %s needs its deployer role", d.Project)
		}
	} else if !ownerRe.MatchString(id.Name) {
		return q, errors.New("private queries need a user account; share it with the project instead")
	}
	return q, nil
}

// saveSavedQuery: POST /api/addons/{id}/queries {name, description, sql,
// write, params, shared, scope}. The same name in the same place
// replaces that query. A query that writes needs the project's admin.
func (s *Server) saveSavedQuery(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbOf(w, r)
	if !ok {
		return
	}
	var req saveQueryReq
	if err := json.NewDecoder(io.LimitReader(r.Body, sqlQueryTextMax+32<<10)).Decode(&req); err != nil {
		httpErr(w, 400, err)
		return
	}
	id := who(r)
	if req.Write && !id.roleIn(d.Project).Allows(auth.Admin) {
		httpErr(w, 403, errors.New("saved queries that write need the project's admin"))
		return
	}
	q, err := validSavedQuery(id, d, req)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	path := store.SQLQueryPath("", id.Name)
	if q.Shared {
		path = store.SQLQueryPath(d.Project, "")
	}
	q.By, q.Created = id.Name, time.Now().UTC()
	err = s.store.UpdateSQLQueries(path, func(cur []store.SavedQuery) ([]store.SavedQuery, error) {
		if i := slices.IndexFunc(cur, func(x store.SavedQuery) bool {
			return strings.EqualFold(x.Name, q.Name) && x.Kind == q.Kind && x.Database == q.Database
		}); i >= 0 {
			if cur[i].Write && !id.roleIn(d.Project).Allows(auth.Admin) {
				return nil, errors.New("replacing a saved query that writes needs the project's admin")
			}
			q.ID, q.Owner, q.Created = cur[i].ID, cur[i].Owner, cur[i].Created
			cur[i] = q
			return cur, nil
		}
		if len(cur) >= store.SQLQueriesMax {
			return nil, fmt.Errorf("at most %d saved queries here", store.SQLQueriesMax)
		}
		q.ID, q.Owner = randomHex(6), id.Name
		return append(cur, q), nil
	})
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	addAuditNote(r, "saved query "+strconv.Quote(q.Name))
	writeJSON(w, savedQueryView{SavedQuery: q, CanDelete: true})
}

// deleteSavedQuery: DELETE /api/addons/{id}/queries/{query}: the caller's
// own, or a shared one by a deployer of the project (one that writes: its
// admin).
func (s *Server) deleteSavedQuery(w http.ResponseWriter, r *http.Request) {
	d, ok := s.dbOf(w, r)
	if !ok {
		return
	}
	id := who(r)
	list, err := s.savedQueriesFor(id, d)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	i := slices.IndexFunc(list, func(q savedQueryView) bool { return q.ID == r.PathValue("query") })
	if i < 0 {
		httpErr(w, 404, errors.New("no such saved query"))
		return
	}
	q := list[i]
	if q.Builtin {
		httpErr(w, 422, errors.New("built-in queries cannot be deleted"))
		return
	}
	if !q.CanDelete {
		httpErr(w, 403, errors.New("deleting this saved query needs the project's deployer role (admin for one that writes)"))
		return
	}
	path := store.SQLQueryPath("", id.Name)
	if q.Shared {
		path = store.SQLQueryPath(q.Project, "")
	}
	err = s.store.UpdateSQLQueries(path, func(cur []store.SavedQuery) ([]store.SavedQuery, error) {
		return slices.DeleteFunc(cur, func(x store.SavedQuery) bool { return x.ID == q.ID }), nil
	})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	addAuditNote(r, "deleted saved query "+strconv.Quote(q.Name))
	w.WriteHeader(http.StatusNoContent)
}

// resolveSavedQuery turns a console request with "saved" into its text
// with the parameters bound and the query's write flag.
func (s *Server) resolveSavedQuery(id identity, d *app.Database, req *queryReq) (string, error) {
	if strings.TrimSpace(req.SQL) != "" {
		return "", errors.New("give sql or saved, not both")
	}
	q, err := s.findSavedQuery(id, d, req.Saved)
	if errors.Is(err, store.ErrNotFound) {
		return "", fmt.Errorf("no saved query %q for this database", req.Saved)
	} else if err != nil {
		return "", err
	}
	vals := map[string]string{}
	for k, v := range req.Params {
		switch t := v.(type) {
		case string:
			vals[k] = t
		case json.Number:
			vals[k] = t.String()
		case float64:
			vals[k] = strconv.FormatFloat(t, 'f', -1, 64)
		case bool:
			vals[k] = strconv.FormatBool(t)
		default:
			return "", fmt.Errorf("params: %s: a string, number or boolean", k)
		}
	}
	text, err := bindQueryParams(d.Kind, q.SQL, q.Params, vals)
	if err != nil {
		return "", err
	}
	req.SQL, req.Write, req.pinModes = text, q.Write && !q.Builtin, true
	return q.Name, nil
}
