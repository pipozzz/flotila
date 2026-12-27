package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// DBRefresh keeps a database a recent copy of another database of the
// project (staging refreshed from production): on its schedule, or on
// demand (POST /api/addons/{id}/refresh), the control plane restores the
// source's latest backup into this database (server/dbrefresh.go), runs
// the source's masking rules on it with Mask, and with StopApps pauses
// the apps linked to it while it runs. Each run is recorded in
// flotila/db-refresh/<db>.
type DBRefresh struct {
	// From: the source database's ID, in the same project and of the same
	// kind (another environment's, usually).
	From string `json:"from"`
	// Schedule: a cron expression in UTC, at most once an hour; empty:
	// only on demand.
	Schedule string `json:"schedule,omitempty"`
	// Mask: run the source's masking rules on the copy (postgres, mysql,
	// mariadb; the source needs rules).
	Mask bool `json:"mask,omitempty"`
	// StopApps: pause the apps linked to this database for the refresh
	// and resume them after it (otherwise they keep running and see the
	// data change under them).
	StopApps bool `json:"stop_apps,omitempty"`
}

func (d *Database) normalizeRefresh() {
	if r := d.Refresh; r != nil {
		r.From = strings.TrimSpace(r.From)
		r.Schedule = strings.Join(strings.Fields(r.Schedule), " ")
	}
}

func (d *Database) validateRefresh() []error {
	r := d.Refresh
	if r == nil {
		return nil
	}
	var errs []error
	if k, ok := Kinds[d.Kind]; ok && k.NoBackup {
		errs = append(errs, fmt.Errorf("refresh: %s has no backups to refresh from", d.Kind))
	}
	switch {
	case r.From == "":
		errs = append(errs, errors.New("refresh.from: the source database's ID (<project>--<environment>--<name>)"))
	case r.From == d.ID:
		errs = append(errs, errors.New("refresh.from: another database than this one"))
	case d.Project != "" && !strings.HasPrefix(r.From, d.Project+Sep):
		errs = append(errs, fmt.Errorf("refresh.from: a database of project %s (%s--<environment>--<name>)", d.Project, d.Project))
	}
	if r.Schedule != "" {
		if err := hourlyCron("refresh.schedule", r.Schedule, "0 4 * * *"); err != nil {
			errs = append(errs, err)
		}
	}
	if r.Mask && !slices.Contains(MaskingKinds, d.Kind) {
		errs = append(errs, fmt.Errorf("refresh.mask: masking is for %s, not %s", strings.Join(MaskingKinds, ", "), d.Kind))
	}
	return errs
}

// Due is the scheduled time that passed after last and is still to run
// (zero: none, or no schedule).
func (r *DBRefresh) Due(last, now time.Time) time.Time {
	if r == nil || r.Schedule == "" {
		return time.Time{}
	}
	return cronDue(r.Schedule, last, now)
}

// Next is the next scheduled run after now (zero: none).
func (r *DBRefresh) Next(now time.Time) time.Time {
	if r == nil || r.Schedule == "" {
		return time.Time{}
	}
	return cronNext(r.Schedule, now)
}

// ScheduleOf is the refresh's schedule ("" for none).
func (r *DBRefresh) ScheduleOf() string {
	if r == nil {
		return ""
	}
	return r.Schedule
}
