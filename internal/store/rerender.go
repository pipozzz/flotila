package store

import (
	"encoding/json"
	"time"
)

// Re-rendering platform jobs after an upgrade: what the last run did, in
// flotila/rerender. Version is the control-plane version it ran for: the
// loop runs once per version (again while something was skipped or
// failed, or when an admin asks).

const (
	rerenderPath  = "flotila/rerender"
	rerenderLease = "flotila/rerender-lease"
)

// RerenderRun is the record of one run.
type RerenderRun struct {
	Version string    `json:"version,omitempty"` // the control-plane version it ran for
	Last    time.Time `json:"last,omitzero"`
	By      string    `json:"by,omitempty"`    // "" the loop, else the admin who asked
	Jobs    int       `json:"jobs"`            // platform jobs looked at
	Current int       `json:"current"`         // already rendered as this version renders them
	Updated []string  `json:"updated"`         // re-registered
	Skipped []string  `json:"skipped"`         // a run in progress: tried again later
	Failed  []string  `json:"failed"`          // "<job>: <error>"
	Error   string    `json:"error,omitempty"` // the run itself could not list the records
	// Aliases: the nodes with the flotila-alias plugin when it ran (a
	// hash); a new one renders volume backups again.
	Aliases string `json:"aliases,omitempty"`
}

func (s *Store) RerenderRun() (*RerenderRun, error) {
	items, err := s.GetVar("default", rerenderPath)
	if err != nil {
		return nil, err
	}
	r := &RerenderRun{}
	if items != nil {
		json.Unmarshal([]byte(items["run"]), r)
	}
	return r, nil
}

func (s *Store) PutRerenderRun(r *RerenderRun) error {
	b, _ := json.Marshal(r)
	return s.PutVar("default", rerenderPath, map[string]string{"run": string(b)})
}

// TakeRerenderLease: one replica at a time re-renders.
func (s *Store) TakeRerenderLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(rerenderLease, owner, now, until)
}

// ReleaseRerenderLease ends the holder's lease with its run, so another
// replica (this one after a restart too) can run at once.
func (s *Store) ReleaseRerenderLease(owner string, now time.Time) {
	_, _ = s.takeLease(rerenderLease, owner, now, now)
}
