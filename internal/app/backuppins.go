package app

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Pinned backups: a snapshot tagged flotila-pinned is kept by every
// scheduled forget. A project limits how many each database (or app with
// volume backups) may have, per repository.

// DefaultMaxPinned is the limit when the project sets none.
const DefaultMaxPinned = 10

// MaxPinnedLimit is the highest limit a project may set.
const MaxPinnedLimit = 100

// MaxPinNote is the longest note a pin keeps.
const MaxPinNote = 500

// BackupPolicy is a project's backup settings.
type BackupPolicy struct {
	// MaxPinned: pinned snapshots per database or app and repository
	// (0: DefaultMaxPinned).
	MaxPinned int `json:"max_pinned,omitempty"`
	// Anomaly: thresholds of the backup_anomaly alert (backupanomaly.go).
	Anomaly *BackupAnomaly `json:"anomaly,omitempty"`
}

// Validate checks the limit.
func (b *BackupPolicy) Validate() error {
	if b == nil {
		return nil
	}
	if b.MaxPinned < 0 || b.MaxPinned > MaxPinnedLimit {
		return fmt.Errorf("backups: max_pinned must be 0-%d (0: %d)", MaxPinnedLimit, DefaultMaxPinned)
	}
	return b.Anomaly.Validate("backups.anomaly")
}

// MaxPinned is how many pinned snapshots the project allows per database
// or app and repository.
func (p *Project) MaxPinned() int {
	if p == nil || p.Backups == nil || p.Backups.MaxPinned <= 0 {
		return DefaultMaxPinned
	}
	return p.Backups.MaxPinned
}

// CleanPinNote trims a pin's note and checks it: one paragraph of text,
// no control characters but newlines and tabs.
func CleanPinNote(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > MaxPinNote {
		return "", fmt.Errorf("note: at most %d characters", MaxPinNote)
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", errors.New("note: no control characters")
		}
	}
	return s, nil
}
