package app

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Rotation lets the platform change a database's password (on demand, and
// every Every when set): the new one is set in the running database,
// stored, and handed to the linked apps; the old one keeps working for a
// grace period where the engine allows two (MySQL, Redis). Turning it on
// renders the password template so a change does not restart the database
// (one restart, when the setting is saved).
type Rotation struct {
	// Every: rotate on this schedule ("30d", "720h"); empty: on demand only.
	Every string `json:"every,omitempty"`
}

// RotationKinds can rotate their password.
var RotationKinds = []string{"postgres", "mysql", "mariadb", "redis", "valkey"}

// MinRotateEvery and MaxRotateEvery bound a schedule.
const (
	MinRotateEvery = 24 * time.Hour
	MaxRotateEvery = 365 * 24 * time.Hour
)

// ParseEvery reads a rotation interval: a Go duration or days ("30d").
func ParseEvery(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		d, err := strconv.Atoi(n)
		if err != nil || d <= 0 {
			return 0, fmt.Errorf("%q: days as a positive number, e.g. 30d", s)
		}
		return time.Duration(d) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q: a duration like 720h or 30d", s)
	}
	return d, nil
}

// Interval is Every parsed (0: on demand only).
func (r *Rotation) Interval() time.Duration {
	if r == nil || r.Every == "" {
		return 0
	}
	d, _ := ParseEvery(r.Every)
	return d
}

func (d *Database) validateRotation() []error {
	r := d.Rotate
	if r == nil {
		return nil
	}
	var errs []error
	if !slices.Contains(RotationKinds, d.Kind) {
		errs = append(errs, fmt.Errorf("rotate: only for %s", strings.Join(RotationKinds, ", ")))
	}
	if d.Kind == "mysql" && strings.HasPrefix(d.Version, "5.") {
		errs = append(errs, errors.New("rotate: MySQL 8 or newer (two passwords during the switch)"))
	}
	if d.Replicas > 0 {
		errs = append(errs, errors.New("rotate: not for databases with replicas yet"))
	}
	if r.Every != "" {
		if e, err := ParseEvery(r.Every); err != nil {
			errs = append(errs, errors.New("rotate.every: "+err.Error()))
		} else if e < MinRotateEvery || e > MaxRotateEvery {
			errs = append(errs, errors.New("rotate.every: 1d to 365d"))
		}
	}
	return errs
}
