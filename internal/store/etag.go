package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Optimistic concurrency (server/etag.go): an app, database or project
// record has an ETag, a hash of what is stored; a write with If-Match
// checks it and then writes the record's variable check-and-set on the
// modify index it saw (the record's Expect).

// ErrConflict: the record changed between the If-Match check and the
// write (another writer came in between).
var ErrConflict = errors.New("the record changed since it was read")

// RecordVersion is a record's ETag (quoted, as sent in the header) and the
// modify index of its variable at that read (0: no record).
type RecordVersion struct {
	ETag  string
	Index uint64
}

// etagOf hashes the parts into a strong ETag.
func etagOf(kind string, parts ...string) string {
	h := sha256.New()
	h.Write([]byte(kind))
	for _, p := range parts {
		h.Write([]byte{0})
		h.Write([]byte(p))
	}
	return `"` + hex.EncodeToString(h.Sum(nil)[:12]) + `"`
}

func modIndex(v *api.Variable) string {
	if v == nil {
		return "0"
	}
	return strconv.FormatUint(v.ModifyIndex, 10)
}

// AppVersion is the app's ETag: its spec and the versions of its env and
// service env (indexes, never values: viewers see the ETag). q nil reads
// from the leader (the If-Match check), Stale for a GET. ErrNotFound when
// there is no app.
func (s *Store) AppVersion(id string, q *api.QueryOptions) (RecordVersion, error) {
	v, _, err := s.c.Variables().Peek(appPrefix+id, q)
	if err != nil {
		return RecordVersion{}, err
	}
	if v == nil {
		return RecordVersion{}, ErrNotFound
	}
	env, _, err := s.c.Variables().Peek(EnvPath(id), q)
	if err != nil {
		return RecordVersion{}, err
	}
	svc, _, err := s.c.Variables().Peek(app.ServiceEnvPath(id), q)
	if err != nil {
		return RecordVersion{}, err
	}
	return RecordVersion{ETag: etagOf("app", v.Items["spec"], modIndex(env), modIndex(svc)), Index: v.ModifyIndex}, nil
}

// DBVersion is the database's ETag: its spec.
func (s *Store) DBVersion(id string, q *api.QueryOptions) (RecordVersion, error) {
	v, _, err := s.c.Variables().Peek(dbPrefix+id, q)
	if err != nil {
		return RecordVersion{}, err
	}
	if v == nil {
		return RecordVersion{}, ErrNotFound
	}
	return RecordVersion{ETag: etagOf("db", v.Items["spec"]), Index: v.ModifyIndex}, nil
}

// ProjectVersion is the project's ETag: its record.
func (s *Store) ProjectVersion(name string, q *api.QueryOptions) (RecordVersion, error) {
	v, _, err := s.c.Variables().Peek(projectPrefix+name, q)
	if err != nil {
		return RecordVersion{}, err
	}
	if v == nil {
		return RecordVersion{}, ErrNotFound
	}
	return RecordVersion{ETag: etagOf("project", v.Items["project"]), Index: v.ModifyIndex}, nil
}

// expectIndex checks that the variable at path is still at index (0: no
// check) before a write that starts with other variables.
func (s *Store) expectIndex(path string, index uint64) error {
	if index == 0 {
		return nil
	}
	v, _, err := s.c.Variables().Peek(path, nil)
	if err != nil {
		return err
	}
	if v == nil || v.ModifyIndex != index {
		return ErrConflict
	}
	return nil
}

// writeRecord writes a record's variable, check-and-set on index when it
// is not 0.
func (s *Store) writeRecord(v *api.Variable, index uint64) error {
	if index == 0 {
		_, _, err := s.c.Variables().Create(v, nil)
		return err
	}
	v.ModifyIndex = index
	_, _, err := s.c.Variables().CheckedUpdate(v, nil)
	if errors.As(err, new(api.ErrCASConflict)) {
		return ErrConflict
	}
	return err
}
