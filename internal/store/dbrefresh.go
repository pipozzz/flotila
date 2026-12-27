package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Database refreshes, flotila/db-refresh/<database id>: the refresh in
// progress (a restore of the source's latest backup into the database,
// server/dbrefresh.go), the last RefreshKeep finished ones and when the
// schedule last started one.
const refreshPrefix = "flotila/db-refresh/"

// RefreshKeep is how many finished runs a record keeps.
const RefreshKeep = 20

// DBRefresh is one database's refresh record.
type DBRefresh struct {
	DB      string       `json:"addon"`
	Running *RefreshRun  `json:"running,omitempty"`
	Runs    []RefreshRun `json:"runs,omitempty"` // finished, newest first
	// Schedule is the schedule LastScheduled belongs to (a changed one
	// starts over from now instead of catching up).
	Schedule      string    `json:"schedule,omitempty"`
	LastScheduled time.Time `json:"last_scheduled,omitzero"`

	Index uint64 `json:"-"`
}

// RefreshRun is one refresh.
type RefreshRun struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	By     string `json:"by"` // the user, or "schedule"
	Mask   bool   `json:"mask,omitempty"`
	// StopApps: the run pauses the linked apps; Paused are those it
	// paused (and resumes at the end).
	StopApps bool     `json:"stop_apps,omitempty"`
	Paused   []string `json:"paused,omitempty"`
	// Status: waiting (for the database, the source's backups), restoring,
	// masking; finished: succeeded or failed.
	Status       string    `json:"status"`
	Reason       string    `json:"reason,omitempty"` // why it waits, or why it failed
	Snapshot     string    `json:"snapshot,omitempty"`
	SnapshotTime time.Time `json:"snapshot_time,omitzero"`
	RestoreID    string    `json:"restore_id,omitempty"`
	// Restored: how the restore job ended (succeeded, failed), while the
	// masking runs.
	Restored string    `json:"restored,omitempty"`
	Masked   int       `json:"masked,omitempty"` // masking rules that ran
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Seconds  float64   `json:"seconds,omitempty"`
	// The replica advancing it holds the lease.
	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
}

// Finish moves the running refresh into Runs with its outcome.
func (m *DBRefresh) Finish(now time.Time, status, reason string) {
	r := m.Running
	if r == nil {
		return
	}
	m.Running = nil
	r.Status, r.Reason = status, reason
	r.Finished, r.Owner, r.LeaseUntil = now, "", time.Time{}
	r.Seconds = float64(now.Sub(r.Started).Milliseconds()) / 1000
	m.Runs = append([]RefreshRun{*r}, m.Runs...)
	if len(m.Runs) > RefreshKeep {
		m.Runs = m.Runs[:RefreshKeep]
	}
}

// GetRefresh reads a database's record from the leader (none: an empty one).
func (s *Store) GetRefresh(db string) (*DBRefresh, error) {
	v, _, err := s.c.Variables().Peek(refreshPrefix+db, nil)
	if err != nil {
		return nil, err
	}
	m := &DBRefresh{DB: db}
	if v == nil {
		return m, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), m); err != nil {
		return nil, fmt.Errorf("decode refresh of %s: %w", db, err)
	}
	m.DB, m.Index = db, v.ModifyIndex
	return m, nil
}

// PutRefresh writes with check-and-set on Index (0: create).
func (s *Store) PutRefresh(m *DBRefresh) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: refreshPrefix + m.DB, Items: api.VariableItems{"state": string(b)}, ModifyIndex: m.Index}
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

// UpdateRefresh reads the record, applies fn and writes it with
// check-and-set, again on a conflict. fn's error (other than ErrNoChange)
// is returned as is.
func (s *Store) UpdateRefresh(db string, fn func(*DBRefresh) error) (*DBRefresh, error) {
	var err error
	for range 5 {
		var m *DBRefresh
		if m, err = s.GetRefresh(db); err != nil {
			return nil, err
		}
		if err := fn(m); errors.Is(err, ErrNoChange) {
			return m, nil
		} else if err != nil {
			return m, err
		}
		if err = s.PutRefresh(m); err == nil {
			return m, nil
		}
	}
	return nil, err
}

// ListRefresh reads every database's record from any server (Index is
// not set).
func (s *Store) ListRefresh() ([]*DBRefresh, error) {
	metas, _, err := s.c.Variables().PrefixList(refreshPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*DBRefresh
	for _, meta := range metas {
		db := strings.TrimPrefix(meta.Path, refreshPrefix)
		v, _, err := s.c.Variables().Peek(meta.Path, &api.QueryOptions{AllowStale: true})
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue // deleted meanwhile
		}
		m := &DBRefresh{}
		if err := json.Unmarshal([]byte(v.Items["state"]), m); err != nil {
			return nil, fmt.Errorf("decode refresh of %s: %w", db, err)
		}
		m.DB = db
		out = append(out, m)
	}
	return out, nil
}

// DeleteRefresh removes a database's record.
func (s *Store) DeleteRefresh(db string) error {
	_, err := s.c.Variables().Delete(refreshPrefix+db, nil)
	return err
}
