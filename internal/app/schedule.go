package app

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/cronexpr"
)

// Scheduled scaling (server/schedule.go): a service's Schedule changes
// its instance count at times given as cron expressions, e.g. staging
// workers at 0 at night. The entry whose time passed last is in force;
// the control plane records it in App.Scheduled (so a missed minute or a
// replica change does not matter) and every render uses it: deploys keep
// the scheduled count. With autoscale an entry sets min and max instead
// (or count 0: no instance, the autoscaler off).

// ScaleEntry is one entry of a service's schedule.
type ScaleEntry struct {
	Cron string `json:"cron"`
	// Count is the instance count (without autoscale; with it only 0).
	Count *int `json:"count,omitempty"`
	// Min and Max replace the autoscale bounds (with autoscale).
	Min int `json:"min,omitempty"`
	Max int `json:"max,omitempty"`
}

// Scheduled is the schedule entry in force for a service.
type Scheduled struct {
	Cron  string    `json:"cron"`
	Count int       `json:"count"`
	Min   int       `json:"min,omitempty"`
	Max   int       `json:"max,omitempty"`
	Since time.Time `json:"since"` // when the entry's time passed
}

// Off reports whether the entry leaves the service with no instance.
func (s Scheduled) Off() bool { return s.Count == 0 && s.Max == 0 }

const maxScheduleEntries = 20

func (sv *Service) scheduleLoc() *time.Location {
	if sv.ScheduleTZ != "" {
		if l, err := time.LoadLocation(sv.ScheduleTZ); err == nil {
			return l
		}
	}
	return time.UTC
}

func wall(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), l.Nanosecond(), time.UTC)
}

func unwall(w time.Time, loc *time.Location) time.Time {
	return time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), w.Nanosecond(), loc).UTC()
}

// prevFire is the last time at or before now the expression matched
// (zero: none in the last 366 days).
func prevFire(e *cronexpr.Expression, now time.Time) time.Time {
	for _, back := range []time.Duration{time.Hour, 25 * time.Hour, 8 * 24 * time.Hour, 32 * 24 * time.Hour, 366 * 24 * time.Hour} {
		var last time.Time
		for t := e.Next(now.Add(-back)); !t.IsZero() && !t.After(now); t = e.Next(t) {
			last = t
		}
		if !last.IsZero() {
			return last
		}
	}
	return time.Time{}
}

// ScheduledAt is the entry in force at now (nil: no schedule, or none of
// its times passed within a year) and when the next entry starts.
func (sv *Service) ScheduledAt(now time.Time) (*Scheduled, *Scheduled) {
	if len(sv.Schedule) == 0 {
		return nil, nil
	}
	// cronexpr mishandles some zones (DST): match on the wall clock as if
	// it were UTC, then read the result in the zone.
	loc := sv.scheduleLoc()
	local := wall(now, loc)
	var cur, next *Scheduled
	for _, en := range sv.Schedule {
		e, err := cronexpr.Parse(en.Cron)
		if err != nil {
			continue
		}
		s := Scheduled{Cron: en.Cron, Min: en.Min, Max: en.Max}
		if en.Count != nil {
			s.Count = *en.Count
		}
		if sv.Autoscale != nil && en.Count == nil {
			s.Count = en.Min
		}
		if t := prevFire(e, local); !t.IsZero() && (cur == nil || t.After(cur.Since)) {
			c := s
			c.Since = unwall(t, loc)
			cur = &c
		}
		if t := e.Next(local); !t.IsZero() && (next == nil || t.Before(next.Since)) {
			n := s
			n.Since = unwall(t, loc)
			next = &n
		}
	}
	return cur, next
}

func (sv *Service) validateSchedule(pre string) []error {
	if len(sv.Schedule) == 0 {
		if sv.ScheduleTZ != "" {
			return []error{errors.New(pre + "schedule_time_zone without a schedule")}
		}
		return nil
	}
	var errs []error
	if sv.ScheduleTZ != "" {
		if _, err := time.LoadLocation(sv.ScheduleTZ); err != nil || sv.ScheduleTZ == "Local" {
			errs = append(errs, fmt.Errorf(pre+"unknown schedule_time_zone %q (IANA name, e.g. Europe/Bratislava)", sv.ScheduleTZ))
		}
	}
	if len(sv.Schedule) > maxScheduleEntries {
		errs = append(errs, fmt.Errorf(pre+"schedule: at most %d entries", maxScheduleEntries))
	}
	if sv.OneWriter() {
		errs = append(errs, errors.New(pre+"schedule: not for a service with volumes"+concurrentHint))
	}
	seen := map[string]bool{}
	for i, en := range sv.Schedule {
		p := fmt.Sprintf("%sschedule[%d]: ", pre, i)
		e, err := cronexpr.Parse(en.Cron)
		if err != nil || len(strings.Fields(en.Cron)) != 5 {
			errs = append(errs, fmt.Errorf(p+"cron: five fields, e.g. \"0 20 * * 1-5\" (got %q)", en.Cron))
		} else if e.Next(time.Now()).IsZero() {
			errs = append(errs, fmt.Errorf(p+"cron %q never matches", en.Cron))
		}
		if seen[en.Cron] {
			errs = append(errs, fmt.Errorf(p+"cron %q twice", en.Cron))
		}
		seen[en.Cron] = true
		if sv.Autoscale == nil {
			if en.Count == nil || *en.Count < 0 || *en.Count > 100 {
				errs = append(errs, errors.New(p+"count: 0-100"))
			}
			if en.Min != 0 || en.Max != 0 {
				errs = append(errs, errors.New(p+"min and max are for a service with autoscale"))
			}
			continue
		}
		switch {
		case en.Count != nil && (*en.Count != 0 || en.Min != 0 || en.Max != 0):
			errs = append(errs, errors.New(p+"with autoscale: min and max, or count 0 (no instance)"))
		case en.Count == nil && (en.Min < 1 || en.Max < en.Min || en.Max > 100):
			errs = append(errs, errors.New(p+"with autoscale: 1 <= min <= max <= 100, or count 0"))
		}
	}
	return errs
}

// ApplySchedule records the entry in force for each scheduled service
// and reports whether that changed anything. Services without a schedule
// lose their record.
func (a *App) ApplySchedule(now time.Time) bool {
	changed := false
	want := map[string]Scheduled{}
	for i := range a.Services {
		if cur, _ := a.Services[i].ScheduledAt(now); cur != nil {
			want[a.Services[i].Name] = *cur
		}
	}
	for k, v := range want {
		if old, ok := a.Scheduled[k]; !ok || old.Cron != v.Cron || old.Count != v.Count || old.Min != v.Min || old.Max != v.Max {
			changed = true
		}
	}
	for k := range a.Scheduled {
		if _, ok := want[k]; !ok {
			changed = true
		}
	}
	if !changed {
		return false
	}
	if len(want) == 0 {
		want = nil
	}
	a.Scheduled = want
	return true
}

// HasSchedule reports whether a service of the app has a schedule.
func (a *App) HasSchedule() bool {
	for i := range a.Services {
		if len(a.Services[i].Schedule) > 0 {
			return true
		}
	}
	return false
}

// NextScheduled is the next schedule entry per scheduled service.
func (a *App) NextScheduled(now time.Time) map[string]Scheduled {
	var out map[string]Scheduled
	for i := range a.Services {
		if _, next := a.Services[i].ScheduledAt(now); next != nil {
			if out == nil {
				out = map[string]Scheduled{}
			}
			out[a.Services[i].Name] = *next
		}
	}
	return out
}
