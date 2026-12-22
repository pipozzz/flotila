package store

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Idempotency keys (server/idempotency.go): a POST that creates something
// sent with an Idempotency-Key keeps its first response here for a day,
// under a hash of the credential and the key, and a retry gets it again.
const (
	idemPrefix = "flotila/idempotency/"
	idemLease  = "flotila/idempotency-lease"
)

// Idem states: pending while the first request runs, done with its
// response.
const (
	IdemPending = "pending"
	IdemDone    = "done"
)

// IdemRecord is one key's request and response. Body is the response
// sealed with a key derived from the Idempotency-Key, which is never
// stored: the record alone does not give the response (a new token's
// secret) away.
type IdemRecord struct {
	State       string    `json:"state"`
	Request     string    `json:"request"` // hash of method, path, query and body
	Method      string    `json:"method"`
	Path        string    `json:"path"`
	Status      int       `json:"status,omitempty"`
	ContentType string    `json:"content_type,omitempty"`
	Location    string    `json:"location,omitempty"`
	Body        []byte    `json:"body,omitempty"`
	Created     time.Time `json:"created"`
	Expires     time.Time `json:"expires"`
}

// GetIdem reads a key's record from the leader (nil: none) and its modify
// index.
func (s *Store) GetIdem(name string) (*IdemRecord, uint64, error) {
	v, _, err := s.c.Variables().Peek(idemPrefix+name, nil)
	if err != nil || v == nil {
		return nil, 0, err
	}
	var rec IdemRecord
	if err := json.Unmarshal([]byte(v.Items["record"]), &rec); err != nil {
		return nil, v.ModifyIndex, nil // unreadable: replaced like an expired one
	}
	return &rec, v.ModifyIndex, nil
}

// PutIdem writes a key's record if nobody wrote it since index (0: it must
// not exist) and returns the new index. ErrConflict: somebody did.
func (s *Store) PutIdem(name string, rec *IdemRecord, index uint64) (uint64, error) {
	b, err := json.Marshal(rec)
	if err != nil {
		return 0, err
	}
	v := &api.Variable{Path: idemPrefix + name, ModifyIndex: index, Items: api.VariableItems{"record": string(b)}}
	var out *api.Variable
	if index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if errors.As(err, new(api.ErrCASConflict)) {
		return 0, ErrConflict
	}
	if err != nil {
		return 0, err
	}
	return out.ModifyIndex, nil
}

// DeleteIdem removes a key's record if it is still at index.
func (s *Store) DeleteIdem(name string, index uint64) error {
	_, err := s.c.Variables().CheckedDelete(idemPrefix+name, index, nil)
	if errors.As(err, new(api.ErrCASConflict)) {
		return nil
	}
	return err
}

// PurgeIdem removes the records expired before now and returns how many.
func (s *Store) PurgeIdem(now time.Time) (int, error) {
	metas, _, err := s.c.Variables().PrefixList(idemPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, m := range metas {
		name := strings.TrimPrefix(m.Path, idemPrefix)
		rec, idx, err := s.GetIdem(name)
		if err != nil || idx == 0 {
			continue
		}
		if rec != nil && now.Before(rec.Expires) {
			continue
		}
		if err := s.DeleteIdem(name, idx); err == nil {
			n++
		}
	}
	return n, nil
}

// TakeIdemLease makes owner the replica that purges expired keys.
func (s *Store) TakeIdemLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(idemLease, owner, now, until)
}
