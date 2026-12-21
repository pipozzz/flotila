package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Saved log searches (server/logsearches.go):
//
//	flotila/log-searches/<project>      item "searches": shared with the project
//	flotila/log-searches/user/<name>    item "searches": one user's own
const (
	logSearchesPrefix     = "flotila/log-searches/"
	logSearchesUserPrefix = logSearchesPrefix + "user/"
)

// LogSearchesMax is how many searches one record (a project's shared ones
// or a user's own) keeps.
const LogSearchesMax = 50

// LogSearch is a saved central-log search: the log search's filters
// (never LogsQL of its own), checked against the caller's access each
// time it is run like any other search.
type LogSearch struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Shared: kept with Project for everyone who sees the project; else
	// only its owner lists it.
	Shared bool   `json:"shared,omitempty"`
	Owner  string `json:"owner,omitempty"`
	// Filters (server.logFilter): scope apps|platform|all, project,
	// environment, app, service, level, q, trace; range of the search.
	Scope       string `json:"scope,omitempty"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	App         string `json:"app,omitempty"`
	Service     string `json:"service,omitempty"`
	Level       string `json:"level,omitempty"`
	Q           string `json:"q,omitempty"`
	Trace       string `json:"trace,omitempty"`
	Range       string `json:"range,omitempty"`

	Created time.Time `json:"created,omitzero"`
	By      string    `json:"by,omitempty"` // who saved it last
}

// LogSearchPath is the record of a project's shared searches (user ""),
// or of a user's own (project "").
func LogSearchPath(project, user string) string {
	if user != "" {
		return logSearchesUserPrefix + user
	}
	return logSearchesPrefix + project
}

// LogSearches returns the searches of one record (none: an empty list).
func (s *Store) LogSearches(path string) ([]LogSearch, error) {
	v, _, err := s.c.Variables().Peek(path, nil)
	if err != nil {
		return nil, err
	}
	out := []LogSearch{}
	if v == nil {
		return out, nil
	}
	if err := json.Unmarshal([]byte(v.Items["searches"]), &out); err != nil {
		return nil, fmt.Errorf("decode log searches %s: %w", path, err)
	}
	return out, nil
}

// LogSearchProjects lists the projects that have shared searches.
func (s *Store) LogSearchProjects() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(logSearchesPrefix, nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		if p := strings.TrimPrefix(m.Path, logSearchesPrefix); !strings.Contains(p, "/") {
			out = append(out, p)
		}
	}
	return out, nil
}

// UpdateLogSearches changes one record's searches with fn and writes them
// check-and-set (a conflicting write from another user fails); an empty
// list removes the record.
func (s *Store) UpdateLogSearches(path string, fn func([]LogSearch) ([]LogSearch, error)) error {
	v, _, err := s.c.Variables().Peek(path, nil)
	if err != nil {
		return err
	}
	cur := []LogSearch{}
	var idx uint64
	if v != nil {
		idx = v.ModifyIndex
		if err := json.Unmarshal([]byte(v.Items["searches"]), &cur); err != nil {
			return fmt.Errorf("decode log searches %s: %w", path, err)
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
	return s.checkedPut(&api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"searches": string(b)}})
}

// DeleteLogSearches removes a record (a deleted project's or user's).
func (s *Store) DeleteLogSearches(path string) error {
	_, err := s.c.Variables().Delete(path, nil)
	return err
}
