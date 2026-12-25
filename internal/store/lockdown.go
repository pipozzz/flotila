package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Lockdown mode (server/lockdown.go), in flotila/lockdown: one switch an
// admin turns on while investigating a suspected compromise. The record
// stays after the lockdown is lifted (On false) so the last one can be
// shown.

const lockdownPath = "flotila/lockdown"

// Lockdown is the record.
type Lockdown struct {
	On     bool   `json:"on"`
	Reason string `json:"reason"`
	// Scope: "cluster" (everything) or the name of one project.
	Scope string    `json:"scope"`
	By    string    `json:"by"`
	At    time.Time `json:"at"`
	// AllowTokens: credentials of non-admins that keep working: API
	// tokens as "<user>/<token id>", CI trust rules as
	// "ci:<project>/<rule>".
	AllowTokens []string `json:"allow_tokens,omitempty"`
	// What the enable revoked (counts).
	RevokedSessions int `json:"revoked_sessions,omitempty"`
	RevokedTokens   int `json:"revoked_tokens,omitempty"`
	// The last lift.
	LiftedBy string    `json:"lifted_by,omitempty"`
	LiftedAt time.Time `json:"lifted_at,omitzero"`
}

// GetLockdown reads the record from the leader (an empty one when none).
func (s *Store) GetLockdown() (*Lockdown, error) { return s.peekLockdown(nil) }

// GetLockdownStale reads the record from any server (the per-request
// cache: it works without quorum).
func (s *Store) GetLockdownStale() (*Lockdown, error) { return s.peekLockdown(Stale) }

func (s *Store) peekLockdown(q *api.QueryOptions) (*Lockdown, error) {
	v, _, err := s.c.Variables().Peek(lockdownPath, q)
	if err != nil {
		return nil, err
	}
	l := &Lockdown{}
	if v == nil || v.Items["lockdown"] == "" {
		return l, nil
	}
	if err := json.Unmarshal([]byte(v.Items["lockdown"]), l); err != nil {
		return nil, fmt.Errorf("lockdown: %w", err)
	}
	return l, nil
}

// PutLockdown writes the record.
func (s *Store) PutLockdown(l *Lockdown) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: lockdownPath, Items: api.VariableItems{"lockdown": string(b)}}, nil)
	return err
}
