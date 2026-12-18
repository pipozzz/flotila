package app

import (
	"errors"
	"fmt"
	"time"
)

// Sleeping idle services (server/sleep.go): a service with SleepAfter
// and domains is scaled to 0 after that long without requests at the
// edge, and a request to one of its domains wakes it.

// MinSleepAfter and MaxSleepAfter bound a service's sleep_after.
const (
	MinSleepAfter = 5 * time.Minute
	MaxSleepAfter = 7 * 24 * time.Hour
)

// ParseSleepAfter reads a sleep_after value ("30m", "2h").
func ParseSleepAfter(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("sleep_after: a duration like 30m or 2h (got %q)", s)
	}
	if d < MinSleepAfter || d > MaxSleepAfter {
		return 0, fmt.Errorf("sleep_after: %s-%s", MinSleepAfter, "168h")
	}
	return d, nil
}

// SleepDuration is the service's sleep_after (0: it never sleeps).
func (sv *Service) SleepDuration() time.Duration {
	if sv.SleepAfter == "" {
		return 0
	}
	d, _ := ParseSleepAfter(sv.SleepAfter)
	return d
}

func (sv *Service) validateSleep(pre string) []error {
	if sv.SleepAfter == "" {
		return nil
	}
	var errs []error
	if _, err := ParseSleepAfter(sv.SleepAfter); err != nil {
		errs = append(errs, errors.New(pre+err.Error()))
	}
	if len(sv.Domains) == 0 || sv.TCPPort != 0 {
		errs = append(errs, errors.New(pre+"sleep_after needs domains (a request to one wakes the service)"))
	}
	return errs
}

// Asleep reports whether the app's service is sleeping.
func (a *App) Asleep(svc string) bool {
	_, ok := a.Sleeping[svc]
	return ok
}

// KeepSleep carries the platform's sleep state over from the stored
// record into a new version of the app: services that still sleep are
// those that still exist with sleep_after.
func (a *App) KeepSleep(old *App) {
	a.Sleeping, a.Woken, a.Slept = nil, nil, nil
	if old == nil {
		return
	}
	for svc, t := range old.Sleeping {
		if sv := a.Service(svc); sv != nil && sv.SleepAfter != "" {
			if a.Sleeping == nil {
				a.Sleeping = map[string]time.Time{}
			}
			a.Sleeping[svc] = t
		}
	}
	a.Woken = keepServices(a, old.Woken)
	a.Slept = keepServices(a, old.Slept)
}

// keepServices copies the entries of services the app still has.
func keepServices(a *App, m map[string]time.Time) map[string]time.Time {
	var out map[string]time.Time
	for svc, t := range m {
		if a.Service(svc) != nil {
			if out == nil {
				out = map[string]time.Time{}
			}
			out[svc] = t
		}
	}
	return out
}
