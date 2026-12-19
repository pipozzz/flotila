package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/cronexpr"
)

// Deploy freeze windows (server/freeze.go): times when deploys to some of
// a project's environments are frozen, e.g. Friday 16:00 to Monday 08:00
// or a holiday range. During a window a deployer's change there is
// refused (or, in a protected environment, waits for an approval); admins
// of the project override it explicitly.

// Freeze is one window: recurring (Cron is when it starts, Duration how
// long it lasts) or one-off (From and Until).
type Freeze struct {
	// Environments it applies to; empty: every environment of the project.
	Environments []string `json:"environments,omitempty"`
	Cron         string   `json:"cron,omitempty"`
	Duration     string   `json:"duration,omitempty"` // e.g. "64h", "90m"
	// TimeZone of Cron (IANA name, default UTC).
	TimeZone string    `json:"time_zone,omitempty"`
	From     time.Time `json:"from,omitzero"`
	Until    time.Time `json:"until,omitzero"`
	Reason   string    `json:"reason,omitempty"`
}

// FreezeState is the window in force (or the next one).
type FreezeState struct {
	Reason       string    `json:"reason,omitempty"`
	Start        time.Time `json:"start"`
	Until        time.Time `json:"until"`
	Environments []string  `json:"environments,omitempty"`
}

const (
	maxFreezes        = 20
	maxFreezeDuration = 31 * 24 * time.Hour
)

func (f *Freeze) applies(env string) bool {
	return len(f.Environments) == 0 || slices.Contains(f.Environments, env)
}

func (f *Freeze) loc() *time.Location {
	if f.TimeZone != "" {
		if l, err := time.LoadLocation(f.TimeZone); err == nil {
			return l
		}
	}
	return time.UTC
}

// window is the occurrence of f in force at now, or the next one.
func (f *Freeze) window(now time.Time) (cur, next *FreezeState) {
	st := func(start, until time.Time) *FreezeState {
		return &FreezeState{Reason: f.Reason, Start: start, Until: until, Environments: f.Environments}
	}
	if f.Cron == "" {
		switch {
		case f.From.IsZero() || !now.Before(f.Until):
		case now.Before(f.From):
			next = st(f.From, f.Until)
		default:
			cur = st(f.From, f.Until)
		}
		return cur, next
	}
	e, err := cronexpr.Parse(f.Cron)
	d, derr := time.ParseDuration(f.Duration)
	if err != nil || derr != nil || d <= 0 {
		return nil, nil
	}
	// Match on the wall clock (see ScheduledAt).
	loc := f.loc()
	local := wall(now, loc)
	if t := prevFire(e, local); !t.IsZero() {
		if start := unwall(t, loc); now.Before(start.Add(d)) {
			cur = st(start, start.Add(d))
		}
	}
	if t := e.Next(local); !t.IsZero() {
		start := unwall(t, loc)
		next = st(start, start.Add(d))
	}
	return cur, next
}

// FrozenAt is the freeze in force in env at now (nil: none). With
// overlapping windows, the one that lasts longest.
func (p *Project) FrozenAt(env string, now time.Time) *FreezeState {
	var out *FreezeState
	for i := range p.Freezes {
		f := &p.Freezes[i]
		if !f.applies(env) {
			continue
		}
		if cur, _ := f.window(now); cur != nil && (out == nil || cur.Until.After(out.Until)) {
			out = cur
		}
	}
	return out
}

// FrozenAny is the freeze in force in any of the project's environments.
func (p *Project) FrozenAny(now time.Time) *FreezeState {
	for _, e := range p.Environments {
		if f := p.FrozenAt(e, now); f != nil {
			return f
		}
	}
	return nil
}

// NextFreeze is the next window to start in env after now (nil: none).
func (p *Project) NextFreeze(env string, now time.Time) *FreezeState {
	var out *FreezeState
	for i := range p.Freezes {
		f := &p.Freezes[i]
		if !f.applies(env) {
			continue
		}
		if _, next := f.window(now); next != nil && (out == nil || next.Start.Before(out.Start)) {
			out = next
		}
	}
	return out
}

func (p *Project) validateFreezes() []error {
	var errs []error
	if len(p.Freezes) > maxFreezes {
		errs = append(errs, fmt.Errorf("freezes: at most %d", maxFreezes))
	}
	for i, f := range p.Freezes {
		pre := fmt.Sprintf("freezes[%d]: ", i)
		for _, e := range f.Environments {
			if !slices.Contains(p.Environments, e) {
				errs = append(errs, fmt.Errorf(pre+"no environment %q", e))
			}
		}
		if len(f.Reason) > 200 {
			errs = append(errs, errors.New(pre+"reason: at most 200 characters"))
		}
		switch {
		case f.Cron != "" && (!f.From.IsZero() || !f.Until.IsZero()):
			errs = append(errs, errors.New(pre+"either cron and duration (recurring) or from and until (once)"))
		case f.Cron != "":
			e, err := cronexpr.Parse(f.Cron)
			if err != nil || len(strings.Fields(f.Cron)) != 5 {
				errs = append(errs, fmt.Errorf(pre+"cron: five fields, e.g. \"0 16 * * 5\" (got %q)", f.Cron))
			} else if e.Next(time.Now()).IsZero() {
				errs = append(errs, fmt.Errorf(pre+"cron %q never matches", f.Cron))
			}
			if d, err := time.ParseDuration(f.Duration); err != nil || d < time.Minute || d > maxFreezeDuration {
				errs = append(errs, fmt.Errorf(pre+"duration: 1m to 744h, e.g. \"64h\" (got %q)", f.Duration))
			}
			if f.TimeZone != "" {
				if _, err := time.LoadLocation(f.TimeZone); err != nil || f.TimeZone == "Local" {
					errs = append(errs, fmt.Errorf(pre+"unknown time_zone %q (IANA name, e.g. Europe/Bratislava)", f.TimeZone))
				}
			}
		default:
			if f.From.IsZero() || f.Until.IsZero() || !f.Until.After(f.From) {
				errs = append(errs, errors.New(pre+"cron and duration, or from and until (until after from)"))
			}
			if f.Duration != "" || f.TimeZone != "" {
				errs = append(errs, errors.New(pre+"duration and time_zone go with cron"))
			}
		}
	}
	return errs
}

// DropFreezeEnv removes env from the windows; a window only for env goes.
func (p *Project) DropFreezeEnv(env string) {
	p.Freezes = slices.DeleteFunc(p.Freezes, func(f Freeze) bool {
		return len(f.Environments) == 1 && f.Environments[0] == env
	})
	for i := range p.Freezes {
		p.Freezes[i].Environments = slices.DeleteFunc(slices.Clone(p.Freezes[i].Environments), func(e string) bool { return e == env })
	}
}
