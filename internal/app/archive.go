package app

import (
	"errors"
	"time"
)

// Archiving a project (server/archive.go): every app is paused (Pause
// origin PauseOriginArchive, cron suspended), the databases' jobs stop
// after a final backup (their volumes, passwords and backups stay), and
// the project turns read-only until it is unarchived. The record lives in
// the project (Project.Archived); a PUT of the project keeps it.

// PauseOriginArchive marks a pause made by archiving the project; the
// unarchive resumes only those.
const PauseOriginArchive = "archive"

// MaxArchiveReason bounds an archive's reason.
const MaxArchiveReason = 200

// Database states in an archive.
const (
	ArchiveDBBackingUp = "backing_up" // the final backup runs; the database stops after it
	ArchiveDBStopped   = "stopped"    // the job is off; volumes and backups stay
	ArchiveDBRunning   = "running"    // kept running with its scheduled backups (keep_backups)
)

// Archive is a project's archive (Project.Archived).
type Archive struct {
	At     time.Time `json:"at"`
	By     string    `json:"by,omitempty"`
	Reason string    `json:"reason,omitempty"`
	// KeepBackups: databases with scheduled backups keep running with
	// them (a stopped database cannot be backed up); the others stop.
	KeepBackups bool `json:"keep_backups,omitempty"`
	// Apps: the apps the archive paused (the unarchive resumes these).
	Apps []string `json:"apps,omitempty"`
	// Cron: apps paused before the archive, with the cron entries the
	// archive suspended in them (started again by the unarchive).
	Cron map[string][]string `json:"cron,omitempty"`
	// Databases: each database of the project and what the archive did.
	Databases []ArchivedDB `json:"databases,omitempty"`
	// Errors: what could not be stopped (shown; the rest is archived).
	Errors []string `json:"errors,omitempty"`
	// Phase: ArchivePhaseArchiving while the archive still pauses and
	// stops things (an unarchive waits for it), "" once done.
	Phase string `json:"phase,omitempty"`
}

// ArchivePhaseArchiving: the archive is still being carried out.
const ArchivePhaseArchiving = "archiving"

// ArchivingStale: an archive still "archiving" after this was cut off
// (its replica died); an unarchive may then go ahead.
const ArchivingStale = 15 * time.Minute

// InProgress reports whether the archive is still being carried out.
func (a *Archive) InProgress(now time.Time) bool {
	return a != nil && a.Phase == ArchivePhaseArchiving && now.Sub(a.At) < ArchivingStale
}

// ArchivedDB is a database of an archived project.
type ArchivedDB struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	// Since: when the status began (the final backup's start).
	Since time.Time `json:"since"`
	// Error: the final backup failed (the database stopped anyway; the
	// earlier backups stay).
	Error string `json:"error,omitempty"`
}

// Unarchive is the last archive that ended (Project.Unarchived).
type Unarchive struct {
	At         time.Time `json:"at"`
	By         string    `json:"by,omitempty"`
	ArchivedAt time.Time `json:"archived_at"`
	ArchivedBy string    `json:"archived_by,omitempty"`
	// Errors: what could not be started again.
	Errors []string `json:"errors,omitempty"`
}

// IsArchived reports whether the project is archived.
func (p *Project) IsArchived() bool { return p != nil && p.Archived != nil }

// DB is the archive's entry of database id (nil: none).
func (ar *Archive) DB(id string) *ArchivedDB {
	if ar == nil {
		return nil
	}
	for i := range ar.Databases {
		if ar.Databases[i].ID == id {
			return &ar.Databases[i]
		}
	}
	return nil
}

// DBStopped reports whether the archive stopped (or is stopping) the
// database: its backups, maintenance and health loops leave it alone.
func (ar *Archive) DBStopped(id string) bool {
	d := ar.DB(id)
	return d != nil && d.Status != ArchiveDBRunning
}

// ValidArchiveReason checks an archive's reason.
func ValidArchiveReason(r string) error {
	if len(r) > MaxArchiveReason {
		return errors.New("reason: at most 200 characters")
	}
	for _, c := range r {
		if c < 0x20 || c == 0x7f {
			return errors.New("reason: no control characters")
		}
	}
	return nil
}

// DBsIn are the archive's databases with the status.
func (ar *Archive) DBsIn(status string) []ArchivedDB {
	if ar == nil {
		return nil
	}
	var out []ArchivedDB
	for _, d := range ar.Databases {
		if d.Status == status {
			out = append(out, d)
		}
	}
	return out
}
