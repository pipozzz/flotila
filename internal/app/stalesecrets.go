package app

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// SecretAge is a project's stale secret policy (server/stalesecrets.go):
// env keys of its apps and env groups that match Patterns and last
// changed more than MaxAgeDays ago are stale: listed, shown with their
// age, alerted (secret_stale) and in the digest.
type SecretAge struct {
	MaxAgeDays int `json:"max_age_days"`
	// Patterns: globs of env key names (* any run, ? one character),
	// matched without regard to case; DefaultSecretPatterns when empty.
	Patterns []string `json:"patterns,omitempty"`
	// AutoRotate: scheduled rotation of generated values (autorotate.go).
	AutoRotate []AutoRotateRule `json:"auto_rotate,omitempty"`
}

// DefaultSecretPatterns are the keys taken for secrets without patterns.
var DefaultSecretPatterns = []string{"*_KEY", "*_SECRET", "*_TOKEN", "*PASSWORD*"}

// MaxSecretAgeDays bounds max_age_days (ten years).
const MaxSecretAgeDays = 3650

var secretPatternRe = regexp.MustCompile(`^[A-Za-z0-9_*?]{1,64}$`)

// Empty: no limit ({} removes the policy).
func (p *SecretAge) Empty() bool {
	return p == nil || (p.MaxAgeDays == 0 && len(p.Patterns) == 0 && len(p.AutoRotate) == 0)
}

// KeyPatterns are the patterns in force.
func (p *SecretAge) KeyPatterns() []string {
	if p == nil || len(p.Patterns) == 0 {
		return DefaultSecretPatterns
	}
	return p.Patterns
}

// Matches says whether an env key is a secret by the patterns.
func (p *SecretAge) Matches(key string) bool {
	k := strings.ToUpper(key)
	for _, pat := range p.KeyPatterns() {
		if ok, _ := path.Match(strings.ToUpper(pat), k); ok {
			return true
		}
	}
	return false
}

// Validate checks the limit and the patterns.
func (p *SecretAge) Validate() error {
	if p.Empty() { // {}: removes the policy
		return nil
	}
	var errs []error
	switch {
	case p.MaxAgeDays == 0 && len(p.AutoRotate) > 0: // rotation without reminders
	case p.MaxAgeDays < 1 || p.MaxAgeDays > MaxSecretAgeDays:
		errs = append(errs, fmt.Errorf("secrets.max_age_days: 1-%d", MaxSecretAgeDays))
	}
	if len(p.Patterns) > 20 {
		errs = append(errs, errors.New("secrets.patterns: at most 20"))
	}
	for i, pat := range p.Patterns {
		if !secretPatternRe.MatchString(pat) {
			errs = append(errs, fmt.Errorf("secrets.patterns: %q: letters, digits, _, * and ? only (1-64)", pat))
		} else if slices.Contains(p.Patterns[:i], pat) {
			errs = append(errs, fmt.Errorf("secrets.patterns: %q twice", pat))
		}
	}
	errs = append(errs, p.validateAutoRotate()...)
	return errors.Join(errs...)
}
