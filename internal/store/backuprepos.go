package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Backup repository checks and key rotation (server/backuprepos.go).
//
// flotila/backup-checks/<repo>: the check's settings (item "settings")
// and its recorded runs (item "runs", newest first). flotila/backup-keys/
// <repo>: the key rotation in progress or the last one; while one is in
// progress it holds the new and the old password (the control plane's own
// variables, like flotila/backup-copy).

const (
	repoCheckPrefix  = "flotila/backup-checks/"
	repoKeyPrefix    = "flotila/backup-keys/"
	backupReposLease = "flotila/backup-repos-lease"
)

// RepoCheckKeep is how many runs a repository keeps.
const RepoCheckKeep = 20

// RepoCheckSettings: when and how much of the data a check reads.
type RepoCheckSettings struct {
	Disabled bool   `json:"disabled,omitempty"`
	Schedule string `json:"schedule,omitempty"` // cron (UTC); "" the default (weekly)
	// ReadDataPercent: share of the pack files read and verified each run
	// (restic check --read-data-subset); 0 checks the structure only.
	ReadDataPercent *int `json:"read_data_percent,omitempty"`
}

// RepoCheckRun is one finished check.
type RepoCheckRun struct {
	Job      string    `json:"job"`    // the periodic child job ID
	Status   string    `json:"status"` // succeeded, failed
	Percent  int       `json:"read_data_percent"`
	Error    string    `json:"error,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
}

// RepoCheck is a repository's settings and runs, with the variable's
// index for check-and-set.
type RepoCheck struct {
	Repo     string
	Settings RepoCheckSettings
	Runs     []RepoCheckRun
	Index    uint64
}

// Has reports whether the run of job is recorded.
func (c *RepoCheck) Has(job string) bool {
	for _, r := range c.Runs {
		if r.Job == job {
			return true
		}
	}
	return false
}

// Add records a run (newest first, at most RepoCheckKeep).
func (c *RepoCheck) Add(r RepoCheckRun) {
	c.Runs = append([]RepoCheckRun{r}, c.Runs...)
	for i := 0; i+1 < len(c.Runs) && c.Runs[i+1].Finished.After(c.Runs[i].Finished); i++ {
		c.Runs[i], c.Runs[i+1] = c.Runs[i+1], c.Runs[i]
	}
	if len(c.Runs) > RepoCheckKeep {
		c.Runs = c.Runs[:RepoCheckKeep]
	}
}

// GetRepoCheck reads a repository's check record from the leader (none:
// an empty one).
func (s *Store) GetRepoCheck(repo string) (*RepoCheck, error) {
	v, _, err := s.c.Variables().Peek(repoCheckPrefix+repo, nil)
	if err != nil {
		return nil, err
	}
	c := &RepoCheck{Repo: repo, Runs: []RepoCheckRun{}}
	if v == nil {
		return c, nil
	}
	c.Index = v.ModifyIndex
	if s := v.Items["settings"]; s != "" {
		if err := json.Unmarshal([]byte(s), &c.Settings); err != nil {
			return nil, fmt.Errorf("decode the check settings of %s: %w", repo, err)
		}
	}
	if r := v.Items["runs"]; r != "" {
		if err := json.Unmarshal([]byte(r), &c.Runs); err != nil {
			return nil, fmt.Errorf("decode the checks of %s: %w", repo, err)
		}
	}
	return c, nil
}

// PutRepoCheck writes with check-and-set on Index (0: create).
func (s *Store) PutRepoCheck(c *RepoCheck) error {
	set, _ := json.Marshal(c.Settings)
	runs, _ := json.Marshal(c.Runs)
	v := &api.Variable{Path: repoCheckPrefix + c.Repo, ModifyIndex: c.Index, Items: api.VariableItems{"settings": string(set), "runs": string(runs)}}
	return s.checkedPut(v)
}

// KeyRotation is a repository's key rotation: the one in progress, or the
// last one. Steps: adding (the new key is added next to the old one),
// storing (the new password is written where the jobs read it), draining
// (tasks that started with the old password finish or restart), removing
// (the old key is removed), then done. A failure while adding stops it
// (failed: the stored password is still the old one); later steps retry.
type KeyRotation struct {
	Repo   string    `json:"repo"`
	ID     string    `json:"id"`
	Status string    `json:"status"`
	By     string    `json:"by,omitempty"`
	Start  time.Time `json:"started"`
	Update time.Time `json:"updated"`
	// Req: the request of the step's job now running (its meta flotila.req).
	Req string `json:"req,omitempty"`
	// Switched: when the new password was stored.
	Switched time.Time `json:"switched,omitzero"`
	Finished time.Time `json:"finished,omitzero"`
	OldKey   string    `json:"old_key,omitempty"` // restic key IDs
	NewKey   string    `json:"new_key,omitempty"`
	Error    string    `json:"error,omitempty"`
	Attempts int       `json:"attempts,omitempty"` // failed tries of the step now
	Waiting  []string  `json:"waiting,omitempty"`  // draining: jobs still on the old password
	// The passwords, only while the rotation is in progress.
	NewPassword string `json:"new_password,omitempty"`
	OldPassword string `json:"old_password,omitempty"`
	// Index of the variable (check-and-set).
	Index uint64 `json:"-"`
}

// Active: a rotation that has not finished.
func (k *KeyRotation) Active() bool {
	return k != nil && k.Status != "" && k.Status != "done" && k.Status != "failed"
}

// GetKeyRotation reads a repository's rotation from the leader (nil: none).
func (s *Store) GetKeyRotation(repo string) (*KeyRotation, error) {
	v, _, err := s.c.Variables().Peek(repoKeyPrefix+repo, nil)
	if err != nil || v == nil {
		return nil, err
	}
	k := &KeyRotation{}
	if err := json.Unmarshal([]byte(v.Items["rotation"]), k); err != nil {
		return nil, fmt.Errorf("decode the key rotation of %s: %w", repo, err)
	}
	k.Index = v.ModifyIndex
	return k, nil
}

// PutKeyRotation writes with check-and-set on Index (0: create).
func (s *Store) PutKeyRotation(k *KeyRotation) error {
	b, _ := json.Marshal(k)
	v := &api.Variable{Path: repoKeyPrefix + k.Repo, ModifyIndex: k.Index, Items: api.VariableItems{"rotation": string(b)}}
	var out *api.Variable
	var err error
	if k.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		k.Index = out.ModifyIndex
	}
	return err
}

// TakeBackupReposLease: one replica at a time moves key rotations on.
func (s *Store) TakeBackupReposLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(backupReposLease, owner, now, until)
}

// SetVarItems sets items of a variable, keeping the others, with
// check-and-set (retried). A variable that does not exist is created.
// Nothing is written when every item already has its value, unless touch:
// then the variable is written back as it is (a check that the control
// plane may write it).
func (s *Store) SetVarItems(ns, path string, items map[string]string, touch bool) error {
	return s.PatchVarItems(ns, path, items, nil, touch)
}

// PatchVarItems is SetVarItems that also removes the items named in drop.
// A variable left without items is deleted.
func (s *Store) PatchVarItems(ns, path string, items map[string]string, drop []string, touch bool) error {
	q := &api.QueryOptions{Namespace: ns}
	w := &api.WriteOptions{Namespace: ns}
	for range 5 {
		v, _, err := s.c.Variables().Peek(path, q)
		if err != nil {
			return err
		}
		if v == nil {
			v = &api.Variable{Namespace: ns, Path: path, Items: api.VariableItems{}}
		}
		changed := false
		for k, val := range items {
			if v.Items[k] != val {
				v.Items[k], changed = val, true
			}
		}
		for _, k := range drop {
			if _, ok := v.Items[k]; ok {
				delete(v.Items, k)
				changed = true
			}
		}
		if !changed && !touch {
			return nil
		}
		if len(v.Items) == 0 {
			if v.ModifyIndex == 0 {
				return nil
			}
			_, err = s.c.Variables().CheckedDelete(path, v.ModifyIndex, w)
		} else if v.ModifyIndex == 0 {
			_, _, err = s.c.Variables().CheckedCreate(v, w)
		} else {
			_, _, err = s.c.Variables().CheckedUpdate(v, w)
		}
		if err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return fmt.Errorf("the variable %s keeps changing; try again", path)
}
