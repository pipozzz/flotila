package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Imports of external databases, flotila/db-imports/<database id>: the
// import in progress (server/dbimport.go) and the last ImportKeep
// finished ones. The source's password is never here: only the import
// job's own variable holds it, while the import runs.
const importPrefix = "flotila/db-imports/"

// ImportKeep is how many finished imports a record keeps.
const ImportKeep = 10

// DBImports is one database's import record.
type DBImports struct {
	DB      string      `json:"addon"`
	Running *ImportRun  `json:"running,omitempty"`
	Runs    []ImportRun `json:"runs,omitempty"` // finished, newest first

	Index uint64 `json:"-"`
}

// ImportRun is one import.
type ImportRun struct {
	ID string `json:"id"`
	// Source is the external URL without its password.
	Source string `json:"source"`
	// Database: the one inside the add-on it fills; "": its main one.
	Database string `json:"database,omitempty"`
	By       string `json:"by"`
	// Status: backing_up (the pre-import backup), waiting (for the
	// database), importing; finished: succeeded, failed or cancelled.
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"` // why it waits, or why it failed
	// Backup is the database's backup job forced before the import.
	Backup string `json:"backup,omitempty"`
	// Tables: SQL kinds' row counts per table, in the source (right after
	// the dump) and in the database after the load.
	Tables []app.TableCheck `json:"tables,omitempty"`
	// Mismatched counts the tables whose counts differ (the source
	// changed during the dump, or rows were refused).
	Mismatched int `json:"mismatched,omitempty"`
	// Log: the last lines of the job's output, with the passwords
	// replaced.
	Log      string    `json:"log,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Seconds  float64   `json:"seconds,omitempty"`
	// The replica advancing it holds the lease.
	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
}

// Finish moves the running import into Runs with its outcome.
func (m *DBImports) Finish(now time.Time, status, reason string) {
	r := m.Running
	if r == nil {
		return
	}
	m.Running = nil
	r.Status, r.Reason = status, reason
	r.Finished, r.Owner, r.LeaseUntil = now, "", time.Time{}
	r.Seconds = float64(now.Sub(r.Started).Milliseconds()) / 1000
	m.Runs = append([]ImportRun{*r}, m.Runs...)
	if len(m.Runs) > ImportKeep {
		m.Runs = m.Runs[:ImportKeep]
	}
}

// GetImports reads a database's record from the leader (none: an empty one).
func (s *Store) GetImports(db string) (*DBImports, error) {
	v, _, err := s.c.Variables().Peek(importPrefix+db, nil)
	if err != nil {
		return nil, err
	}
	m := &DBImports{DB: db}
	if v == nil {
		return m, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), m); err != nil {
		return nil, fmt.Errorf("decode imports of %s: %w", db, err)
	}
	m.DB, m.Index = db, v.ModifyIndex
	return m, nil
}

// PutImports writes with check-and-set on Index (0: create).
func (s *Store) PutImports(m *DBImports) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: importPrefix + m.DB, Items: api.VariableItems{"state": string(b)}, ModifyIndex: m.Index}
	var out *api.Variable
	if m.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		m.Index = out.ModifyIndex
	}
	return err
}

// UpdateImports reads the record, applies fn and writes it with
// check-and-set, again on a conflict. fn's error (other than ErrNoChange)
// is returned as is.
func (s *Store) UpdateImports(db string, fn func(*DBImports) error) (*DBImports, error) {
	var err error
	for range 5 {
		var m *DBImports
		if m, err = s.GetImports(db); err != nil {
			return nil, err
		}
		if err := fn(m); errors.Is(err, ErrNoChange) {
			return m, nil
		} else if err != nil {
			return m, err
		}
		if err = s.PutImports(m); err == nil {
			return m, nil
		}
	}
	return nil, err
}

// ListImports reads every database's record from any server (Index is
// not set).
func (s *Store) ListImports() ([]*DBImports, error) {
	metas, _, err := s.c.Variables().PrefixList(importPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*DBImports
	for _, meta := range metas {
		db := strings.TrimPrefix(meta.Path, importPrefix)
		v, _, err := s.c.Variables().Peek(meta.Path, &api.QueryOptions{AllowStale: true})
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue // deleted meanwhile
		}
		m := &DBImports{}
		if err := json.Unmarshal([]byte(v.Items["state"]), m); err != nil {
			return nil, fmt.Errorf("decode imports of %s: %w", db, err)
		}
		m.DB = db
		out = append(out, m)
	}
	return out, nil
}

// DeleteImports removes a database's record.
func (s *Store) DeleteImports(db string) error {
	_, err := s.c.Variables().Delete(importPrefix+db, nil)
	return err
}
