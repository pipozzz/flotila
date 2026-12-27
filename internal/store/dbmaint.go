package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Postgres maintenance, flotila/db-maintenance/<database id>: the run in
// progress (VACUUM, ANALYZE or REINDEX through exec in the primary, one
// at a time per database), the last MaintKeep finished runs, when the
// schedule last started one, the latest transaction ID age measured
// (read by the db_wraparound alert and health check) and which
// pg_extensions were created.
const maintPrefix = "flotila/db-maintenance/"

// MaintKeep is how many finished runs a record keeps.
const MaintKeep = 20

// DBMaint is one database's maintenance record.
type DBMaint struct {
	DB      string     `json:"addon"`
	Running *MaintRun  `json:"running,omitempty"`
	Runs    []MaintRun `json:"runs,omitempty"` // finished, newest first
	// Schedule is the schedule LastScheduled belongs to (a changed
	// schedule starts over from now instead of catching up).
	Schedule      string    `json:"schedule,omitempty"`
	LastScheduled time.Time `json:"last_scheduled,omitzero"`
	// XIDAge: the oldest unfrozen transaction ID's age of the postgres
	// cluster (max over its databases), measured every few minutes.
	// Checked is the last try, Measured the last success.
	XIDAge       int64     `json:"xid_age,omitempty"`
	Measured     time.Time `json:"measured,omitzero"`
	Checked      time.Time `json:"checked,omitzero"`
	MeasureError string    `json:"measure_error,omitempty"`
	// The database's pg_extensions (server/pgext.go): ExtApplied are the
	// names last created (sorted), ExtTried the last try, ExtError its
	// error. The loop retries while a wanted one is not applied.
	ExtApplied []string  `json:"ext_applied,omitempty"`
	ExtTried   time.Time `json:"ext_tried,omitzero"`
	ExtError   string    `json:"ext_error,omitempty"`

	Index uint64 `json:"-"`
}

// MaintRun is one maintenance run.
type MaintRun struct {
	ID     string `json:"id"`
	Action string `json:"action"`           // vacuum, analyze, reindex
	Target string `json:"target,omitempty"` // schema.table or schema.index; empty: the whole database
	By     string `json:"by"`               // the user, or "schedule"
	Status string `json:"status"`           // running, succeeded, failed
	// Started and Finished; Seconds is the duration of a finished run.
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Seconds  float64   `json:"seconds,omitempty"`
	Error    string    `json:"error,omitempty"`
	// The replica running it renews the lease; a run whose lease ran out
	// was interrupted (the replica stopped).
	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
}

// Finish moves the running run into Runs with its outcome.
func (m *DBMaint) Finish(now time.Time, err error) {
	r := m.Running
	if r == nil {
		return
	}
	m.Running = nil
	r.Finished, r.Owner, r.LeaseUntil = now, "", time.Time{}
	r.Seconds = float64(now.Sub(r.Started).Milliseconds()) / 1000
	r.Status = "succeeded"
	if err != nil {
		r.Status, r.Error = "failed", err.Error()
	}
	m.Runs = append([]MaintRun{*r}, m.Runs...)
	if len(m.Runs) > MaintKeep {
		m.Runs = m.Runs[:MaintKeep]
	}
}

// GetMaint reads a database's record from the leader (none: an empty one).
func (s *Store) GetMaint(db string) (*DBMaint, error) {
	v, _, err := s.c.Variables().Peek(maintPrefix+db, nil)
	if err != nil {
		return nil, err
	}
	m := &DBMaint{DB: db}
	if v == nil {
		return m, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), m); err != nil {
		return nil, fmt.Errorf("decode maintenance of %s: %w", db, err)
	}
	m.DB, m.Index = db, v.ModifyIndex
	return m, nil
}

// PutMaint writes with check-and-set on Index (0: create).
func (s *Store) PutMaint(m *DBMaint) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: maintPrefix + m.DB, Items: api.VariableItems{"state": string(b)}, ModifyIndex: m.Index}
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

// ErrNoChange: an UpdateMaint function changed nothing (nothing written).
var ErrNoChange = errors.New("no change")

// UpdateMaint reads the record, applies fn and writes it with
// check-and-set, again on a conflict. fn's error (other than ErrNoChange)
// is returned as is.
func (s *Store) UpdateMaint(db string, fn func(*DBMaint) error) (*DBMaint, error) {
	var err error
	for range 5 {
		var m *DBMaint
		if m, err = s.GetMaint(db); err != nil {
			return nil, err
		}
		if err := fn(m); errors.Is(err, ErrNoChange) {
			return m, nil
		} else if err != nil {
			return m, err
		}
		if err = s.PutMaint(m); err == nil {
			return m, nil
		}
	}
	return nil, err
}

// ListMaint reads every database's record from any server (the alert
// loop reads them every 20 s; Index is not set).
func (s *Store) ListMaint() ([]*DBMaint, error) {
	metas, _, err := s.c.Variables().PrefixList(maintPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*DBMaint
	for _, meta := range metas {
		db := strings.TrimPrefix(meta.Path, maintPrefix)
		v, _, err := s.c.Variables().Peek(meta.Path, &api.QueryOptions{AllowStale: true})
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue // deleted meanwhile
		}
		m := &DBMaint{}
		if err := json.Unmarshal([]byte(v.Items["state"]), m); err != nil {
			return nil, fmt.Errorf("decode maintenance of %s: %w", db, err)
		}
		m.DB = db
		out = append(out, m)
	}
	return out, nil
}

// DeleteMaint removes a database's record.
func (s *Store) DeleteMaint(db string) error {
	_, err := s.c.Variables().Delete(maintPrefix+db, nil)
	return err
}

// TakeMaintLease: one replica at a time runs the schedules and measures.
func (s *Store) TakeMaintLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/db-maintenance-lease", owner, now, until)
}
