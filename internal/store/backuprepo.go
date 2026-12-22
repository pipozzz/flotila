package store

import (
	"encoding/json"
	"fmt"
	"time"
)

// The primary backup repository's settings live where the jobs read them
// (nomad/jobs of the system namespace, server/backuprepo.go); the result
// of its latest test (a one-shot restic job) is kept here.
const repoTestPath = "flotila/backup-repo-test"

// RepoTest is the latest test of the primary backup repository.
type RepoTest struct {
	Req      string    `json:"req"`
	Status   string    `json:"status"` // running, ok, initialized, failed
	Init     bool      `json:"init,omitempty"`
	By       string    `json:"by,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Error    string    `json:"error,omitempty"`
}

// GetRepoTest reads the latest test (nil: none).
func (s *Store) GetRepoTest() (*RepoTest, error) {
	v, err := s.GetVar("default", repoTestPath)
	if err != nil || v["test"] == "" {
		return nil, err
	}
	var t RepoTest
	if err := json.Unmarshal([]byte(v["test"]), &t); err != nil {
		return nil, fmt.Errorf("decode the repository test: %w", err)
	}
	return &t, nil
}

// PutRepoTest records the latest test (nil removes it). The last writer
// wins: a test's outcome is read from its job again by any replica.
func (s *Store) PutRepoTest(t *RepoTest) error {
	if t == nil {
		return s.PutVar("default", repoTestPath, nil)
	}
	b, _ := json.Marshal(t)
	return s.PutVar("default", repoTestPath, map[string]string{"test": string(b)})
}
