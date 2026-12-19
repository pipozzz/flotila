package app

import (
	"fmt"
	"time"
)

// UpgradeKinds can be upgraded to a new major version by copying into a
// new database (dump and restore with the newer client).
var UpgradeKinds = []string{"postgres", "mysql", "mariadb"}

// DBUpgrade is on the database a major version upgrade created: it was
// filled from From (FromVersion) by the copy job; apps switch over when it
// is ready, and From stays until it is removed.
type DBUpgrade struct {
	From        string `json:"from"` // the source database ID
	FromVersion string `json:"from_version"`
	RunID       string `json:"run_id"` // the copy job's meta flotila.upgrade
	// Status: backing_up (the source's pre-upgrade backup), starting (the
	// new database comes up), copying, ready, switched or failed.
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	// Backup: the source's backup job forced before the copy ("" when the
	// source has no backups: nothing to wait for).
	Backup string `json:"backup,omitempty"`
	// Switch: point the apps at the new database once the check passed.
	Switch   bool         `json:"switch,omitempty"`
	Tables   []TableCheck `json:"tables,omitempty"`
	Switched []string     `json:"switched,omitempty"` // apps moved over
	Created  time.Time    `json:"created"`
	Finished time.Time    `json:"finished,omitzero"`
	By       string       `json:"by,omitempty"`
}

// TableCheck is one table's row count in the source and in the copy (-1:
// the table is missing on that side).
type TableCheck struct {
	Name   string `json:"name"`
	Source int64  `json:"source"`
	Target int64  `json:"target"`
}

// Upgrading: the database is being filled by an upgrade; apps cannot
// link to it yet.
func (d *Database) Upgrading() bool {
	return d.Upgrade != nil && d.Upgrade.Status != "ready" && d.Upgrade.Status != "switched" && d.Upgrade.Status != "failed"
}

// MajorVersion is what counts as a major version of a kind's tag:
// Postgres 17, MySQL 8.4, MariaDB 11.4 (both of theirs: major.minor
// series). Unknown tags (latest, lts): nil.
func MajorVersion(kind, tag string) []int {
	v := versionParts(tag)
	if v[0] == 0 {
		return nil
	}
	if kind == "postgres" {
		return v[:1]
	}
	if len(v) < 2 {
		return []int{v[0], -1}
	}
	return v[:2]
}

// CompareMajor compares two majors (-1, 0, 1); -1 in a part (a tag
// without a minor) compares as unknown, equal to anything.
func CompareMajor(a, b []int) int {
	for i := range min(len(a), len(b)) {
		if a[i] < 0 || b[i] < 0 {
			return 0
		}
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// CheckUpgrade says why from cannot be upgraded to version.
func CheckUpgrade(from *Database, version string) error {
	ok := false
	for _, k := range UpgradeKinds {
		ok = ok || k == from.Kind
	}
	if !ok {
		return fmt.Errorf("%s: major version upgrades are for postgres, mysql and mariadb", from.Kind)
	}
	a, b := MajorVersion(from.Kind, from.Version), MajorVersion(from.Kind, version)
	if a == nil || b == nil {
		return fmt.Errorf("version: both tags must start with a version number (%q to %q)", from.Version, version)
	}
	if CompareMajor(a, b) >= 0 {
		return fmt.Errorf("version: %q is not a newer major version than %q", version, from.Version)
	}
	return nil
}
