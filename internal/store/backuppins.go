package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Pinned backups, flotila/backup-pins/<database or app id>: who pinned
// which snapshot and why (restic tags cannot hold free text safely), and
// the pinned backups asked for that have not finished yet. The snapshot
// itself carries the tag flotila-pinned, which retention keeps.
const pinsPrefix = "flotila/backup-pins/"

// BackupPins is one database's (or app's) record.
type BackupPins struct {
	Name    string       `json:"name"`
	Pins    []BackupPin  `json:"pins,omitempty"`
	Pending []PendingPin `json:"pending,omitempty"`
	// Error: why the last pinned backup could not be pinned.
	Error string `json:"error,omitempty"`

	Index uint64 `json:"-"`
}

// BackupPin is one pinned snapshot. Snapshot is the ID restic gave it
// first ("original" once its tags changed: restic rewrites the snapshot).
type BackupPin struct {
	Snapshot string    `json:"snapshot"`
	Repo     string    `json:"repo,omitempty"` // "" the first repository, "copy" the second
	Note     string    `json:"note,omitempty"`
	By       string    `json:"by"`
	At       time.Time `json:"at"`
}

// PendingPin is a backup started with pin: true. The reconcile loop pins
// its snapshots when the backup job (Job, the periodic job's child) ends.
type PendingPin struct {
	Job  string    `json:"job"`
	Note string    `json:"note,omitempty"`
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Copy bool      `json:"copy,omitempty"` // pin the copy in the second repository too
	// The replica pinning it holds it until ClaimUntil.
	Claim      string    `json:"claim,omitempty"`
	ClaimUntil time.Time `json:"claim_until,omitzero"`
}

// Count is the pins in a repository, pending backups included.
func (b *BackupPins) Count(repo string) int {
	n := len(b.Pending)
	for _, p := range b.Pins {
		if p.Repo == repo {
			n++
		}
	}
	return n
}

// Find returns the index of the pin of snapshot in repo, or -1.
func (b *BackupPins) Find(repo, snapshot string) int {
	for i, p := range b.Pins {
		if p.Repo == repo && p.Snapshot == snapshot {
			return i
		}
	}
	return -1
}

// GetPins reads a record from the leader (none: an empty one).
func (s *Store) GetPins(name string) (*BackupPins, error) {
	v, _, err := s.c.Variables().Peek(pinsPrefix+name, nil)
	if err != nil {
		return nil, err
	}
	b := &BackupPins{Name: name}
	if v == nil {
		return b, nil
	}
	if err := json.Unmarshal([]byte(v.Items["pins"]), b); err != nil {
		return nil, fmt.Errorf("decode pins of %s: %w", name, err)
	}
	b.Name, b.Index = name, v.ModifyIndex
	return b, nil
}

// PutPins writes with check-and-set on Index (0: create); an empty
// record is deleted.
func (s *Store) PutPins(b *BackupPins) error {
	if len(b.Pins) == 0 && len(b.Pending) == 0 && b.Error == "" {
		if b.Index == 0 {
			return nil
		}
		_, err := s.c.Variables().CheckedDelete(pinsPrefix+b.Name, b.Index, nil)
		if err == nil {
			b.Index = 0
		}
		return err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: pinsPrefix + b.Name, Items: api.VariableItems{"pins": string(raw)}, ModifyIndex: b.Index}
	var out *api.Variable
	if b.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		b.Index = out.ModifyIndex
	}
	return err
}

// UpdatePins reads the record, applies fn and writes it check-and-set,
// again on a conflict. fn's error (other than ErrNoChange) is returned
// as is.
func (s *Store) UpdatePins(name string, fn func(*BackupPins) error) (*BackupPins, error) {
	var err error
	for range 5 {
		var b *BackupPins
		if b, err = s.GetPins(name); err != nil {
			return nil, err
		}
		if err := fn(b); errors.Is(err, ErrNoChange) {
			return b, nil
		} else if err != nil {
			return b, err
		}
		if err = s.PutPins(b); err == nil {
			return b, nil
		}
	}
	return nil, err
}

// PinsWithPending lists the names whose record has pending backups (any
// server; the reconcile loop reads it every 10 s).
func (s *Store) PinsWithPending() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(pinsPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, meta := range metas {
		v, _, err := s.c.Variables().Peek(meta.Path, &api.QueryOptions{AllowStale: true})
		if err != nil || v == nil {
			continue
		}
		var b BackupPins
		if json.Unmarshal([]byte(v.Items["pins"]), &b) == nil && len(b.Pending) > 0 {
			out = append(out, strings.TrimPrefix(meta.Path, pinsPrefix))
		}
	}
	return out, nil
}

// DeletePins removes a record (its database or app was deleted).
func (s *Store) DeletePins(name string) error {
	_, err := s.c.Variables().Delete(pinsPrefix+name, nil)
	return err
}
