package store

import (
	"encoding/json"
	"time"

	"github.com/hashicorp/nomad/api"
)

const storageCopyPath = "flotila/shared-storage-copy"

// StorageCopy is what is known of the copy of shared storage's files in the
// second bucket (server/storagecopy.go).
type StorageCopy struct {
	Since   time.Time `json:"since"` // when copying was turned on
	LastRun *CopyRun  `json:"last_run,omitempty"`
	LastOK  *CopyRun  `json:"last_ok,omitempty"`
	Restore *CopyRun  `json:"restore,omitempty"` // the last one

	Index uint64 `json:"-"`
}

// CopyRun is one run of the copy or of a restore.
type CopyRun struct {
	ID       string    `json:"id"`     // the job; a restore's own ID
	Status   string    `json:"status"` // running (a restore), succeeded, failed
	Error    string    `json:"error,omitempty"`
	By       string    `json:"by,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Files    int64     `json:"files"` // in the target afterwards
	Bytes    int64     `json:"bytes"`
}

// Restoring reports whether files are being brought back.
func (c *StorageCopy) Restoring() bool { return c.Restore != nil && c.Restore.Status == "running" }

// GetStorageCopy reads the record (none: an empty one).
func (s *Store) GetStorageCopy() (*StorageCopy, error) {
	v, _, err := s.c.Variables().Peek(storageCopyPath, nil)
	if err != nil {
		return nil, err
	}
	c := &StorageCopy{}
	if v == nil {
		return c, nil
	}
	c.Index = v.ModifyIndex
	return c, json.Unmarshal([]byte(v.Items["copy"]), c)
}

// PutStorageCopy writes it check-and-set.
func (s *Store) PutStorageCopy(c *StorageCopy) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.checkedPut(&api.Variable{Path: storageCopyPath, ModifyIndex: c.Index, Items: api.VariableItems{"copy": string(b)}})
}

// DeleteStorageCopy forgets it.
func (s *Store) DeleteStorageCopy() error {
	_, err := s.c.Variables().Delete(storageCopyPath, nil)
	return err
}
