package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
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

// FinishRepoTest records the outcome of test t check-and-set, only while
// the stored test is still t (same Req) and running. Not written: the
// stored test (nil: none) is returned.
func (s *Store) FinishRepoTest(t *RepoTest) (cur *RepoTest, written bool, err error) {
	for range 5 {
		v, _, err := s.c.Variables().Peek(repoTestPath, &api.QueryOptions{Namespace: "default"})
		if err != nil {
			return nil, false, err
		}
		if v == nil || v.Items["test"] == "" {
			return nil, false, nil // removed meanwhile (the repository was removed)
		}
		var stored RepoTest
		if err := json.Unmarshal([]byte(v.Items["test"]), &stored); err != nil {
			return nil, false, fmt.Errorf("decode the repository test: %w", err)
		}
		if stored.Req != t.Req || stored.Status != "running" {
			return &stored, false, nil
		}
		b, _ := json.Marshal(t)
		v.Items = api.VariableItems{"test": string(b)}
		if _, _, err = s.c.Variables().CheckedUpdate(v, &api.WriteOptions{Namespace: "default"}); err == nil {
			return t, true, nil
		} else if !errors.As(err, new(api.ErrCASConflict)) {
			return nil, false, err
		}
	}
	return nil, false, errors.New("the repository test kept changing")
}
