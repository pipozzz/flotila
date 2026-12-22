package app

import (
	"errors"
	"strings"
	"time"

	"github.com/hashicorp/cronexpr"
)

// DBMaintenance (postgres) schedules a VACUUM (ANALYZE) of the whole
// database. The control plane runs it through exec in the primary
// (server/pgmaint.go) and records each run in
// flotila/db-maintenance/<db>; on demand runs of a table or an index go
// to the same record.
type DBMaintenance struct {
	// Schedule: a cron expression in UTC, at most once an hour.
	Schedule string `json:"schedule"`
}

// MinMaintenanceGap is the shortest time between two scheduled runs.
const MinMaintenanceGap = time.Hour

func (d *Database) normalizeMaintenance() {
	if m := d.Maintenance; m != nil {
		m.Schedule = strings.Join(strings.Fields(m.Schedule), " ")
		if m.Schedule == "" {
			d.Maintenance = nil
		}
	}
}

func (d *Database) validateMaintenance() []error {
	m := d.Maintenance
	if m == nil {
		return nil
	}
	if d.Kind != "postgres" {
		return []error{errors.New("maintenance: only for postgres databases")}
	}
	if err := hourlyCron("maintenance.schedule", m.Schedule, "0 3 * * *"); err != nil {
		return []error{err}
	}
	return nil
}

// hourlyCron checks a cron expression (UTC) that may fire at most once an
// hour; example goes into the error.
func hourlyCron(field, expr, example string) error {
	e, err := cronexpr.Parse(expr)
	if err != nil {
		return errors.New(field + ": " + err.Error())
	}
	// Two fires closer than an hour (e.g. every minute) would run
	// without pause.
	t := e.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if t.IsZero() {
		return errors.New(field + ": never runs")
	}
	for range 50 {
		n := e.Next(t)
		if n.IsZero() {
			break
		}
		if n.Sub(t) < MinMaintenanceGap {
			return errors.New(field + ": at most once an hour (e.g. \"" + example + "\")")
		}
		t = n
	}
	return nil
}

// cronDue is the scheduled time of expr that passed after last and is
// still to run (zero: none).
func cronDue(expr string, last, now time.Time) time.Time {
	e, err := cronexpr.Parse(expr)
	if err != nil {
		return time.Time{}
	}
	if t := prevFire(e, now.UTC()); t.After(last) {
		return t
	}
	return time.Time{}
}

// cronNext is the next time of expr after now (zero: none).
func cronNext(expr string, now time.Time) time.Time {
	e, err := cronexpr.Parse(expr)
	if err != nil {
		return time.Time{}
	}
	return e.Next(now.UTC())
}

// MaintenanceDue is the scheduled time that passed after last and is
// still to run (zero: none).
func (m *DBMaintenance) Due(last, now time.Time) time.Time {
	if m == nil {
		return time.Time{}
	}
	return cronDue(m.Schedule, last, now)
}

// Next is the next scheduled run after now (zero: none).
func (m *DBMaintenance) Next(now time.Time) time.Time {
	if m == nil {
		return time.Time{}
	}
	return cronNext(m.Schedule, now)
}
