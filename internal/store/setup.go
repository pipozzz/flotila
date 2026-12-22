package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// First-run setup progress (server/setup.go), in flotila/setup: what an
// admin chose to skip and whether the Overview's checklist was dismissed.
// Whether a step is done is never stored: it is read from the cluster
// each time (an admin exists, a backup repository is set, ...).

const setupPath = "flotila/setup"

// SetupMark: a step skipped (or a dismissal), with who and when.
type SetupMark struct {
	At time.Time `json:"at"`
	By string    `json:"by"`
}

// Setup is the record.
type Setup struct {
	// Skipped: step ID -> when and by whom it was skipped.
	Skipped map[string]SetupMark `json:"skipped,omitempty"`
	// Dismissed: the Overview's checklist was hidden (nil: shown).
	Dismissed *SetupMark `json:"dismissed,omitempty"`
}

// GetSetup reads the record from the leader (an empty one when none).
func (s *Store) GetSetup() (*Setup, uint64, error) {
	v, _, err := s.c.Variables().Peek(setupPath, nil)
	if err != nil {
		return nil, 0, err
	}
	st := &Setup{}
	if v == nil {
		return st, 0, nil
	}
	if b := v.Items["setup"]; b != "" {
		if err := json.Unmarshal([]byte(b), st); err != nil {
			return nil, 0, fmt.Errorf("setup: %w", err)
		}
	}
	return st, v.ModifyIndex, nil
}

// UpdateSetup changes the record with fn and writes it check-and-set,
// reading it again (up to five times) when another replica wrote first.
func (s *Store) UpdateSetup(fn func(*Setup) error) (*Setup, error) {
	for range 5 {
		st, idx, err := s.GetSetup()
		if err != nil {
			return nil, err
		}
		if err := fn(st); err != nil {
			return nil, err
		}
		b, _ := json.Marshal(st)
		err = casErr(s.checkedPut(&api.Variable{Path: setupPath, ModifyIndex: idx, Items: api.VariableItems{"setup": string(b)}}))
		if errors.Is(err, ErrConflict) {
			continue
		}
		return st, err
	}
	return nil, ErrConflict
}
