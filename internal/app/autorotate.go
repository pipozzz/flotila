package app

import (
	"fmt"
	"slices"
	"time"
)

// Scheduled secret rotation (#863): a project's secrets.auto_rotate rules
// name env keys of its apps (patterns as the secrets policy's, optionally
// only in some environments) that get a new generated value every
// EveryDays (app/rotate.go makes it, server/secretrotations.go sends it as
// the same gated PATCH env_rotate a person would). Only values a new one
// can be generated for rotate: references, sealed and external secrets,
// keys and certificates and a provider's credentials (without a format)
// are skipped with the reason RotateFormat gives.

// AutoRotateRule is one rule of a project's scheduled rotation.
type AutoRotateRule struct {
	// Patterns: globs of env key names like the secrets policy's
	// patterns; empty: the policy's (or DefaultSecretPatterns).
	Patterns []string `json:"patterns,omitempty"`
	// EveryDays: how long a key keeps a value (1-365): it rotates when
	// it has not changed for this long.
	EveryDays int `json:"every_days"`
	// Environments: only apps in these environments (empty: all).
	Environments []string `json:"environments,omitempty"`
	// Format: app.ParseSecretFormat for the new values (empty: the
	// current value's shape).
	Format string `json:"format,omitempty"`
}

const (
	MaxAutoRotateDays  = 365
	MaxAutoRotateRules = 10
)

// RotateRule is the first rule that covers an env key (bare, without a
// service) of an app in env, with its index; -1 and nil when none.
func (p *SecretAge) RotateRule(env, key string) (int, *AutoRotateRule) {
	if p == nil {
		return -1, nil
	}
	for i := range p.AutoRotate {
		r := &p.AutoRotate[i]
		if len(r.Environments) > 0 && !slices.Contains(r.Environments, env) {
			continue
		}
		pats := r.Patterns
		if len(pats) == 0 {
			pats = p.KeyPatterns()
		}
		if (&SecretAge{Patterns: pats}).Matches(key) {
			return i, r
		}
	}
	return -1, nil
}

// NextRotation is when a key rotates next: EveryDays after its last
// change or the loop's last rotation of it, whichever is later; a failed
// attempt waits until retry.
func NextRotation(changed, last, retry time.Time, everyDays int) time.Time {
	base := changed
	if last.After(base) {
		base = last
	}
	next := base.Add(time.Duration(everyDays) * 24 * time.Hour)
	if retry.After(next) {
		next = retry
	}
	return next
}

// RotationDue says whether a key rotates now.
func RotationDue(changed, last, retry time.Time, everyDays int, now time.Time) bool {
	return !now.Before(NextRotation(changed, last, retry, everyDays))
}

// RotateSkip says why an app's env key a rule covers is not rotated by
// the schedule ("" when it is): the app's not_secret_keys, or a value a
// new one cannot be generated for (RotateFormat's reason).
func (a *App) RotateSkip(service, key, value, format string) string {
	if secret, ok := a.SecretOverride(service, key); ok && !secret {
		return "listed in the app's not_secret_keys"
	}
	if _, err := RotateFormat(value, format); err != nil {
		return err.Error()
	}
	return ""
}

func (p *SecretAge) validateAutoRotate() []error {
	var errs []error
	if len(p.AutoRotate) > MaxAutoRotateRules {
		errs = append(errs, fmt.Errorf("secrets.auto_rotate: at most %d rules", MaxAutoRotateRules))
	}
	for i, r := range p.AutoRotate {
		at := fmt.Sprintf("secrets.auto_rotate[%d]", i)
		if r.EveryDays < 1 || r.EveryDays > MaxAutoRotateDays {
			errs = append(errs, fmt.Errorf("%s.every_days: 1-%d", at, MaxAutoRotateDays))
		}
		if len(r.Patterns) > 20 {
			errs = append(errs, fmt.Errorf("%s.patterns: at most 20", at))
		}
		for j, pat := range r.Patterns {
			if !secretPatternRe.MatchString(pat) {
				errs = append(errs, fmt.Errorf("%s.patterns: %q: letters, digits, _, * and ? only (1-64)", at, pat))
			} else if slices.Contains(r.Patterns[:j], pat) {
				errs = append(errs, fmt.Errorf("%s.patterns: %q twice", at, pat))
			}
		}
		if len(r.Environments) > 20 {
			errs = append(errs, fmt.Errorf("%s.environments: at most 20", at))
		}
		for j, e := range r.Environments {
			if err := ValidSegment("environment", e); err != nil {
				errs = append(errs, fmt.Errorf("%s.environments: %w", at, err))
			} else if slices.Contains(r.Environments[:j], e) {
				errs = append(errs, fmt.Errorf("%s.environments: %q twice", at, e))
			}
		}
		if r.Format != "" {
			if _, err := ParseSecretFormat(r.Format); err != nil {
				errs = append(errs, fmt.Errorf("%s.%w", at, err))
			}
		}
	}
	return errs
}
