package store

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// Backup run statistics, flotila/backup-stats/<database or app id> (item
// "stats"): the size, file count and duration of each backup run, oldest
// first, the last MaxBackupStats, recorded by the backup-stats loop
// (server/backupstats.go) for the backup_anomaly alert. Reset is when a
// restore, refresh or import last changed the data: runs before it are no
// baseline.

const backupStatsPrefix = "flotila/backup-stats/"

// MaxBackupStats is how many runs a record keeps.
const MaxBackupStats = 60

// BackupStats is one database's (or app's) record.
type BackupStats struct {
	Runs        []app.BackupRun `json:"runs"`
	Reset       time.Time       `json:"reset,omitzero"`
	ResetReason string          `json:"reset_reason,omitempty"`
}

// Find returns the run of a job (nil: not recorded).
func (b *BackupStats) Find(job string) *app.BackupRun {
	for i := range b.Runs {
		if b.Runs[i].Job == job {
			return &b.Runs[i]
		}
	}
	return nil
}

// Put records r (replacing the run of the same job), oldest first, at
// most MaxBackupStats.
func (b *BackupStats) Put(r app.BackupRun) {
	if old := b.Find(r.Job); old != nil {
		*old = r
	} else {
		b.Runs = append(b.Runs, r)
	}
	slices.SortStableFunc(b.Runs, func(x, y app.BackupRun) int { return x.At.Compare(y.At) })
	if len(b.Runs) > MaxBackupStats {
		b.Runs = b.Runs[len(b.Runs)-MaxBackupStats:]
	}
}

// BackupStatsOf reads a record from any server (none: an empty one).
func (s *Store) BackupStatsOf(id string) (*BackupStats, error) {
	b, _, err := s.backupStats(id, Stale)
	return b, err
}

func (s *Store) backupStats(id string, q *api.QueryOptions) (*BackupStats, uint64, error) {
	var opts *api.QueryOptions
	if q != nil {
		c := *q
		opts = &c
	}
	v, _, err := s.c.Variables().Peek(backupStatsPrefix+id, opts)
	b := &BackupStats{}
	if err != nil || v == nil {
		return b, 0, err
	}
	if err := json.Unmarshal([]byte(v.Items["stats"]), b); err != nil {
		return &BackupStats{}, v.ModifyIndex, nil // unreadable: start over
	}
	return b, v.ModifyIndex, nil
}

// UpdateBackupStats changes a record with check-and-set, retrying on a
// concurrent write. fn returns false to write nothing.
func (s *Store) UpdateBackupStats(id string, fn func(*BackupStats) bool) error {
	for range 5 {
		b, idx, err := s.backupStats(id, nil)
		if err != nil {
			return err
		}
		if !fn(b) {
			return nil
		}
		raw, _ := json.Marshal(b)
		err = s.checkedPut(&api.Variable{Path: backupStatsPrefix + id, ModifyIndex: idx, Items: api.VariableItems{"stats": string(raw)}})
		if err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return errors.New("backup stats: too many concurrent writes")
}

// ResetBackupStats marks that a restore, refresh or import changed the
// data now: the runs before are no baseline.
func (s *Store) ResetBackupStats(id, reason string, now time.Time) error {
	return s.UpdateBackupStats(id, func(b *BackupStats) bool {
		b.Reset, b.ResetReason = now, reason
		return true
	})
}

// BackupStatsIDs lists the records (any server).
func (s *Store) BackupStatsIDs() ([]string, error) {
	metas, _, err := s.c.Variables().PrefixList(backupStatsPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(metas))
	for _, m := range metas {
		out = append(out, strings.TrimPrefix(m.Path, backupStatsPrefix))
	}
	return out, nil
}

// DeleteBackupStats removes a record (its database or app was removed).
func (s *Store) DeleteBackupStats(id string) error {
	_, err := s.c.Variables().Delete(backupStatsPrefix+id, nil)
	return err
}

// TakeBackupStatsLease is the lease of the loop that records backup runs.
func (s *Store) TakeBackupStatsLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/backup-stats-lease", owner, now, until)
}
