package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// Saved SQL console queries (server/sqlqueries.go):
//
//	flotila/sql-queries/<project>      item "queries": shared with the project
//	flotila/sql-queries/user/<name>    item "queries": one user's own
const (
	sqlQueriesPrefix     = "flotila/sql-queries/"
	sqlQueriesUserPrefix = sqlQueriesPrefix + "user/"
)

// SQLQueriesMax is how many queries one record (a project's shared ones
// or a user's own) keeps.
const SQLQueriesMax = 50

// QueryParam is a saved query's parameter: :name in its text, bound as a
// literal of its type when it runs.
type QueryParam struct {
	Name    string `json:"name"`
	Type    string `json:"type"`              // int, float, bool or string
	Default string `json:"default,omitempty"` // empty: the runner must give a value
	Help    string `json:"help,omitempty"`
}

// SavedQuery is a statement (or a redis command) of the SQL console under
// a name. It runs through the console like a typed one: as the read-only
// role unless Write, which needs the project's admin.
type SavedQuery struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	SQL         string       `json:"sql"`
	Write       bool         `json:"write,omitempty"`
	Params      []QueryParam `json:"params,omitempty"`
	// Kind is the database kind it is written for. Database: the one
	// database it is for; empty: every database of Kind (in Project for a
	// shared query, anywhere for one's own).
	Kind     string `json:"kind"`
	Database string `json:"addon,omitempty"`
	// Shared: kept with Project for everyone who sees the project; else
	// only its owner lists it.
	Shared  bool      `json:"shared,omitempty"`
	Project string    `json:"project,omitempty"`
	Owner   string    `json:"owner,omitempty"`
	Created time.Time `json:"created,omitzero"`
	By      string    `json:"by,omitempty"` // who saved it last
	Builtin bool      `json:"builtin,omitempty"`
}

// UnmarshalJSON reads a query; an old record names its add-on as "database".
func (q *SavedQuery) UnmarshalJSON(b []byte) error {
	type plain SavedQuery
	return json.Unmarshal(app.RenameOldKey(b, "database", "addon"), (*plain)(q))
}

// SQLQueryPath is the record of a project's shared queries (user ""), or
// of a user's own (project "").
func SQLQueryPath(project, user string) string {
	if user != "" {
		return sqlQueriesUserPrefix + user
	}
	return sqlQueriesPrefix + project
}

// SQLQueries returns the queries of one record (none: an empty list).
func (s *Store) SQLQueries(path string) ([]SavedQuery, error) {
	v, _, err := s.c.Variables().Peek(path, nil)
	if err != nil {
		return nil, err
	}
	out := []SavedQuery{}
	if v == nil {
		return out, nil
	}
	if err := json.Unmarshal([]byte(v.Items["queries"]), &out); err != nil {
		return nil, fmt.Errorf("decode saved queries %s: %w", path, err)
	}
	return out, nil
}

// UpdateSQLQueries changes one record's queries with fn and writes them
// check-and-set; an empty list removes the record.
func (s *Store) UpdateSQLQueries(path string, fn func([]SavedQuery) ([]SavedQuery, error)) error {
	v, _, err := s.c.Variables().Peek(path, nil)
	if err != nil {
		return err
	}
	cur := []SavedQuery{}
	var idx uint64
	if v != nil {
		idx = v.ModifyIndex
		if err := json.Unmarshal([]byte(v.Items["queries"]), &cur); err != nil {
			return fmt.Errorf("decode saved queries %s: %w", path, err)
		}
	}
	next, err := fn(cur)
	if err != nil {
		return err
	}
	if len(next) == 0 {
		if v == nil {
			return nil
		}
		_, err := s.c.Variables().CheckedDelete(path, idx, nil)
		return err
	}
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	return s.checkedPut(&api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"queries": string(b)}})
}

// DeleteSQLQueries removes a record (a deleted project's or user's).
func (s *Store) DeleteSQLQueries(path string) error {
	_, err := s.c.Variables().Delete(path, nil)
	return err
}
