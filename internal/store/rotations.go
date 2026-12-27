package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Password rotations, flotila/db-rotations/<database id>: the state of a
// database's rotation (app.Rotation) and its recent runs. While one runs
// the record holds the new password (Pending) and, where the engine
// accepts both for a while (MySQL, Redis), the old one until the grace
// period ends (Old): like the database's own variable it never leaves the
// server.
const rotationPrefix = "flotila/db-rotations/"

// RotationKeep is how many runs a record keeps.
const RotationKeep = 10

// DBRotation is one database's rotation state.
type DBRotation struct {
	DB string `json:"addon"`
	// Status: idle, rotating (Pending is being set), grace (the old
	// password still works until GraceUntil).
	Status     string        `json:"status"`
	Pending    string        `json:"pending,omitempty"`
	Old        string        `json:"old,omitempty"`
	Applied    bool          `json:"applied,omitempty"` // Pending is set in the database
	By         string        `json:"by,omitempty"`      // of the run in progress
	Started    time.Time     `json:"started,omitzero"`
	GraceUntil time.Time     `json:"grace_until,omitzero"`
	Last       time.Time     `json:"last,omitzero"` // the last rotation that finished (or the schedule's start)
	Error      string        `json:"error,omitempty"`
	Runs       []RotationRun `json:"runs,omitempty"`

	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

// RotationRun is one finished rotation.
type RotationRun struct {
	Time  time.Time `json:"time"`
	By    string    `json:"by"`
	OK    bool      `json:"ok"`
	Error string    `json:"error,omitempty"`
}

// AddRun records a finished run, newest first.
func (r *DBRotation) AddRun(run RotationRun) {
	r.Runs = append([]RotationRun{run}, r.Runs...)
	if len(r.Runs) > RotationKeep {
		r.Runs = r.Runs[:RotationKeep]
	}
}

func (s *Store) GetRotation(db string) (*DBRotation, error) {
	v, _, err := s.c.Variables().Peek(rotationPrefix+db, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var out DBRotation
	if err := json.Unmarshal([]byte(v.Items["state"]), &out); err != nil {
		return nil, fmt.Errorf("decode rotation of %s: %w", db, err)
	}
	out.DB, out.Index = db, v.ModifyIndex
	return &out, nil
}

// PutRotation writes it if nobody changed it since it was read (Index;
// 0: it must not exist yet).
func (s *Store) PutRotation(r *DBRotation) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	rec := &api.Variable{Path: rotationPrefix + r.DB, Items: api.VariableItems{"state": string(b)}, ModifyIndex: r.Index}
	var out *api.Variable
	if r.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	if err == nil {
		r.Index = out.ModifyIndex
	}
	return err
}

// ListRotations lists the databases with a rotation record.
func (s *Store) ListRotations() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(rotationPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		out = append(out, strings.TrimPrefix(m.Path, rotationPrefix))
	}
	return out, nil
}

func (s *Store) DeleteRotation(db string) error {
	_, err := s.c.Variables().Delete(rotationPrefix+db, nil)
	return err
}

// TakeRotationLease: one replica at a time runs scheduled rotations and
// ends grace periods.
func (s *Store) TakeRotationLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/db-rotations-lease", owner, now, until)
}
