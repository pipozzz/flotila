package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Database minor updates, flotila/db-updates/<database id>: the last look
// at the registry (the newest tag of the database's series), the update in
// progress and the last UpdateKeep finished ones (server/dbupdates.go).
const updatePrefix = "flotila/db-updates/"

// UpdateKeep is how many finished updates a record keeps.
const UpdateKeep = 20

// DBUpdate is one database's update record.
type DBUpdate struct {
	DB string `json:"addon"`
	// Checked: when the registry was last asked, for the tag Current.
	Checked time.Time `json:"checked,omitzero"`
	Current string    `json:"current,omitempty"`
	// Available: the newest tag of the series ("" none); Found when it
	// was first seen. Detail: why there is none, or the registry's error.
	Available string    `json:"available,omitempty"`
	Found     time.Time `json:"found,omitzero"`
	Detail    string    `json:"detail,omitempty"`
	Error     bool      `json:"error,omitempty"`
	// Notified: the tag db_update_available went out for (at Found).
	Notified string      `json:"notified,omitempty"`
	Running  *UpdateRun  `json:"running,omitempty"`
	Runs     []UpdateRun `json:"runs,omitempty"` // finished, newest first

	Index uint64 `json:"-"`
}

// UpdateRun is one minor update.
type UpdateRun struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	By   string `json:"by"` // the user, or "window"
	// Status: waiting (for the database to be healthy), backing_up (the
	// pre-update backup), replicas (the replicas move first), updating
	// (the primary, or the only member); finished: succeeded or failed.
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"` // why it waits, or why it failed
	Backup string `json:"backup,omitempty"` // the backup job forced
	// JobVersion: the database job's version the current step waits for.
	JobVersion  uint64    `json:"job_version,omitempty"`
	Reverted    bool      `json:"reverted,omitempty"` // a failed step put From back
	Started     time.Time `json:"started"`
	StepStarted time.Time `json:"step_started,omitzero"`
	Finished    time.Time `json:"finished,omitzero"`
	Seconds     float64   `json:"seconds,omitempty"`
	// The replica advancing it holds the lease.
	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
}

// Finish moves the running update into Runs with its outcome.
func (m *DBUpdate) Finish(now time.Time, status, reason string) {
	r := m.Running
	if r == nil {
		return
	}
	m.Running = nil
	r.Status, r.Reason = status, reason
	r.Finished, r.Owner, r.LeaseUntil = now, "", time.Time{}
	r.Seconds = float64(now.Sub(r.Started).Milliseconds()) / 1000
	m.Runs = append([]UpdateRun{*r}, m.Runs...)
	if len(m.Runs) > UpdateKeep {
		m.Runs = m.Runs[:UpdateKeep]
	}
}

// FailedTo reports whether the last finished update to tag failed (an
// update in the window is not retried for that tag).
func (m *DBUpdate) FailedTo(tag string) bool {
	for _, r := range m.Runs {
		if r.To == tag {
			return r.Status == "failed"
		}
	}
	return false
}

// GetDBUpdate reads a database's record from the leader (none: an empty one).
func (s *Store) GetDBUpdate(db string) (*DBUpdate, error) {
	v, _, err := s.c.Variables().Peek(updatePrefix+db, nil)
	if err != nil {
		return nil, err
	}
	m := &DBUpdate{DB: db}
	if v == nil {
		return m, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), m); err != nil {
		return nil, fmt.Errorf("decode update of %s: %w", db, err)
	}
	m.DB, m.Index = db, v.ModifyIndex
	return m, nil
}

// PutDBUpdate writes with check-and-set on Index (0: create).
func (s *Store) PutDBUpdate(m *DBUpdate) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: updatePrefix + m.DB, Items: api.VariableItems{"state": string(b)}, ModifyIndex: m.Index}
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

// UpdateDBUpdate reads the record, applies fn and writes it with
// check-and-set, again on a conflict. fn's error (other than ErrNoChange)
// is returned as is.
func (s *Store) UpdateDBUpdate(db string, fn func(*DBUpdate) error) (*DBUpdate, error) {
	var err error
	for range 5 {
		var m *DBUpdate
		if m, err = s.GetDBUpdate(db); err != nil {
			return nil, err
		}
		if err := fn(m); errors.Is(err, ErrNoChange) {
			return m, nil
		} else if err != nil {
			return m, err
		}
		if err = s.PutDBUpdate(m); err == nil {
			return m, nil
		}
	}
	return nil, err
}

// ListDBUpdates reads every database's record from any server (Index is
// not set).
func (s *Store) ListDBUpdates() ([]*DBUpdate, error) {
	metas, _, err := s.c.Variables().PrefixList(updatePrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*DBUpdate
	for _, meta := range metas {
		db := strings.TrimPrefix(meta.Path, updatePrefix)
		v, _, err := s.c.Variables().Peek(meta.Path, &api.QueryOptions{AllowStale: true})
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue // deleted meanwhile
		}
		m := &DBUpdate{}
		if err := json.Unmarshal([]byte(v.Items["state"]), m); err != nil {
			return nil, fmt.Errorf("decode update of %s: %w", db, err)
		}
		m.DB = db
		out = append(out, m)
	}
	return out, nil
}

// DeleteDBUpdate removes a database's record.
func (s *Store) DeleteDBUpdate(db string) error {
	_, err := s.c.Variables().Delete(updatePrefix+db, nil)
	return err
}
