package store

// Platform health checks: the last statuses the hourly run saw, so it can
// tell when a check turns to fail, and those transitions for notifications.
//
//	flotila/health         item "state": HealthState
//	flotila/health-lease   the loop's lease

import (
	"encoding/json"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	healthPath  = "flotila/health"
	healthLease = "flotila/health-lease"
	// HealthKeep is how many transitions the state keeps.
	HealthKeep = 50
)

// HealthFailure is a check that turned to fail.
type HealthFailure struct {
	Check   string    `json:"check"`
	Title   string    `json:"title"`
	Finding string    `json:"finding"`
	Time    time.Time `json:"time"`
}

// HealthState is what the loop last saw.
type HealthState struct {
	Checked  time.Time         `json:"checked"`
	Statuses map[string]string `json:"statuses"` // check ID → ok | warn | fail
	// Notified: when a check's failure was last reported (at most daily).
	Notified map[string]time.Time `json:"notified,omitempty"`
	Failures []HealthFailure      `json:"failures,omitempty"` // newest first
	Index    uint64               `json:"-"`
}

func (s *Store) GetHealth() (*HealthState, error) {
	v, _, err := s.c.Variables().Peek(healthPath, nil)
	if err != nil {
		return nil, err
	}
	h := &HealthState{Statuses: map[string]string{}, Notified: map[string]time.Time{}}
	if v == nil {
		return h, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), h); err != nil {
		return nil, err
	}
	if h.Statuses == nil {
		h.Statuses = map[string]string{}
	}
	if h.Notified == nil {
		h.Notified = map[string]time.Time{}
	}
	h.Index = v.ModifyIndex
	return h, nil
}

// PutHealth writes the state with check-and-set.
func (s *Store) PutHealth(h *HealthState) error {
	if len(h.Failures) > HealthKeep {
		h.Failures = h.Failures[:HealthKeep]
	}
	b, _ := json.Marshal(h)
	return s.checkedPut(&api.Variable{Path: healthPath, ModifyIndex: h.Index, Items: api.VariableItems{"state": string(b)}})
}

func (s *Store) TakeHealthLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(healthLease, holder, now, until)
}
