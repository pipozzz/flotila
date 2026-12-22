package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/cronexpr"
)

// Environment schedules (server/envschedule.go): a whole environment
// paused and resumed at times given as cron expressions in a time zone,
// e.g. staging off at night and over the weekend. The entry whose time
// passed last is in force; the control plane applies it once to every app
// of the environment (apps added later included, Exclude left alone)
// through the same pause and resume as a person, so a resume by hand lasts
// until the next entry.

// EnvSchedule is the schedule of one environment.
type EnvSchedule struct {
	// Pause and Resume are cron expressions (five fields).
	Pause  []string `json:"pause"`
	Resume []string `json:"resume"`
	// TimeZone of the expressions (IANA name, default UTC).
	TimeZone string `json:"time_zone,omitempty"`
	// Exclude: names of apps the schedule leaves alone.
	Exclude []string `json:"exclude,omitempty"`
	// SuspendCron: a scheduled pause also suspends the apps' cron entries.
	SuspendCron bool `json:"suspend_cron,omitempty"`
}

// Env schedule actions.
const (
	EnvPause  = "pause"
	EnvResume = "resume"
)

// PauseOriginSchedule marks a pause the environment's schedule made
// (Pause.Origin): only those does a scheduled resume end.
const PauseOriginSchedule = "schedule"

// EnvScheduleEntry is an entry of the schedule: the one in force (Since:
// when its time passed) or the next one (Since: when it starts).
type EnvScheduleEntry struct {
	Action string    `json:"action"`
	Cron   string    `json:"cron"`
	Since  time.Time `json:"since"`
}

const maxEnvScheduleEntries = 20

func (s *EnvSchedule) loc() *time.Location {
	if s.TimeZone != "" {
		if l, err := time.LoadLocation(s.TimeZone); err == nil {
			return l
		}
	}
	return time.UTC
}

// At is the entry in force at now (nil: none of its times passed within a
// year) and the next one (nil: none).
func (s *EnvSchedule) At(now time.Time) (cur, next *EnvScheduleEntry) {
	if s == nil {
		return nil, nil
	}
	// Match on the wall clock (see ScheduledAt).
	loc := s.loc()
	local := wall(now, loc)
	each := func(action string, exprs []string) {
		for _, c := range exprs {
			e, err := cronexpr.Parse(c)
			if err != nil {
				continue
			}
			if t := prevFire(e, local); !t.IsZero() {
				// At the same minute a pause wins over a resume.
				if at := unwall(t, loc); cur == nil || at.After(cur.Since) || at.Equal(cur.Since) && action == EnvPause {
					cur = &EnvScheduleEntry{Action: action, Cron: c, Since: at}
				}
			}
			if t := e.Next(local); !t.IsZero() {
				if at := unwall(t, loc); next == nil || at.Before(next.Since) || at.Equal(next.Since) && action == EnvPause {
					next = &EnvScheduleEntry{Action: action, Cron: c, Since: at}
				}
			}
		}
	}
	each(EnvResume, s.Resume)
	each(EnvPause, s.Pause)
	return cur, next
}

// Excludes reports whether the schedule leaves the app (its name) alone.
func (s *EnvSchedule) Excludes(name string) bool { return slices.Contains(s.Exclude, name) }

// Validate checks the schedule.
func (s *EnvSchedule) Validate() error {
	var errs []error
	if len(s.Pause) == 0 || len(s.Resume) == 0 {
		errs = append(errs, errors.New("schedule: at least one pause and one resume entry"))
	}
	if len(s.Pause)+len(s.Resume) > maxEnvScheduleEntries {
		errs = append(errs, fmt.Errorf("schedule: at most %d entries", maxEnvScheduleEntries))
	}
	if s.TimeZone != "" {
		if _, err := time.LoadLocation(s.TimeZone); err != nil || s.TimeZone == "Local" {
			errs = append(errs, fmt.Errorf("unknown time_zone %q (IANA name, e.g. Europe/Bratislava)", s.TimeZone))
		}
	}
	seen := map[string]bool{}
	check := func(field string, exprs []string) {
		for i, c := range exprs {
			p := fmt.Sprintf("%s[%d]: ", field, i)
			e, err := cronexpr.Parse(c)
			if err != nil || len(strings.Fields(c)) != 5 {
				errs = append(errs, fmt.Errorf(p+"cron: five fields, e.g. \"0 20 * * 1-5\" (got %q)", c))
				continue
			}
			if e.Next(time.Now()).IsZero() {
				errs = append(errs, fmt.Errorf(p+"cron %q never matches", c))
			}
			if seen[c] {
				errs = append(errs, fmt.Errorf(p+"cron %q twice", c))
			}
			seen[c] = true
		}
	}
	check("pause", s.Pause)
	check("resume", s.Resume)
	if len(s.Exclude) > 100 {
		errs = append(errs, errors.New("exclude: at most 100 apps"))
	}
	for i, n := range s.Exclude {
		if !segRe.MatchString(n) || len(n) > 30 {
			errs = append(errs, fmt.Errorf("exclude[%d]: %q is not an app name", i, n))
		}
	}
	return errors.Join(errs...)
}
