package app

// Project digest: a summary of a project sent weekly or daily to
// notification channels (server/digest.go).

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"
)

// Digest is when a project's summary goes out and where.
type Digest struct {
	Frequency string `json:"frequency"`           // weekly | daily
	Day       string `json:"day,omitempty"`       // weekly: monday..sunday (default monday)
	Hour      int    `json:"hour"`                // 0-23 in TimeZone
	TimeZone  string `json:"time_zone,omitempty"` // IANA name; default UTC
	// Channels: notification channel names (not PagerDuty).
	Channels []string `json:"channels"`
	// CostReport: also send each finished month's cost report to the
	// channels (email with the CSV attached), on the 1st.
	CostReport bool `json:"cost_report,omitempty"`
}

// DigestDays are the weekdays, as time.Weekday.
var DigestDays = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

var digestChannelRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// Validate checks the digest (channels exist: the server's job).
func (d *Digest) Validate() error {
	var errs []error
	if d.Frequency != "weekly" && d.Frequency != "daily" {
		errs = append(errs, errors.New("digest.frequency: weekly or daily"))
	}
	if d.Frequency == "weekly" && d.Day != "" && !slices.Contains(DigestDays, d.Day) {
		errs = append(errs, fmt.Errorf("digest.day %q: monday to sunday", d.Day))
	}
	if d.Frequency == "daily" && d.Day != "" {
		errs = append(errs, errors.New("digest.day: only for weekly"))
	}
	if d.Hour < 0 || d.Hour > 23 {
		errs = append(errs, errors.New("digest.hour: 0-23"))
	}
	if d.TimeZone != "" {
		if _, err := time.LoadLocation(d.TimeZone); err != nil {
			errs = append(errs, fmt.Errorf("digest.time_zone %q: an IANA time zone such as Europe/Bratislava", d.TimeZone))
		}
	}
	if len(d.Channels) == 0 || len(d.Channels) > 10 {
		errs = append(errs, errors.New("digest.channels: 1 to 10 channel names"))
	}
	for _, c := range d.Channels {
		if !digestChannelRe.MatchString(c) {
			errs = append(errs, fmt.Errorf("digest.channels: %q is not a channel name", c))
		}
	}
	return errors.Join(errs...)
}

func (d *Digest) location() *time.Location {
	if d.TimeZone == "" {
		return time.UTC
	}
	if l, err := time.LoadLocation(d.TimeZone); err == nil {
		return l
	}
	return time.UTC
}

// Period is how long one digest covers.
func (d *Digest) Period() time.Duration {
	if d.Frequency == "daily" {
		return 24 * time.Hour
	}
	return 7 * 24 * time.Hour
}

// LastDue is the latest time at or before now the digest was due (in
// its time zone): the hour on the day (weekly: on its weekday).
func (d *Digest) LastDue(now time.Time) time.Time {
	loc := d.location()
	n := now.In(loc)
	t := time.Date(n.Year(), n.Month(), n.Day(), d.Hour, 0, 0, 0, loc)
	if t.After(n) {
		t = t.AddDate(0, 0, -1)
	}
	if d.Frequency == "weekly" {
		day := d.Day
		if day == "" {
			day = "monday"
		}
		want := time.Weekday(slices.Index(DigestDays, day))
		for t.Weekday() != want {
			t = t.AddDate(0, 0, -1)
		}
	}
	return t.UTC()
}
