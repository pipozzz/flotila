package app

import (
	"errors"
	"fmt"
	"strings"
)

// BuildSettings are a project's build settings (Project.Builds).
type BuildSettings struct {
	// Pool: the node pool the project's builds run in, instead of the
	// cluster's (store.BuildConfig).
	Pool string `json:"pool,omitempty"`
}

// Empty reports whether the settings change nothing.
func (b *BuildSettings) Empty() bool { return b == nil || b.Pool == "" }

// Validate checks the settings.
func (b *BuildSettings) Validate() error {
	if b == nil || b.Pool == "" {
		return nil
	}
	if !ValidPool(b.Pool) {
		return fmt.Errorf("builds.pool %q: letters, digits, - and _ (not \"all\")", b.Pool)
	}
	return nil
}

// ValidPool: a name of one node pool.
func ValidPool(s string) bool { return (&Placement{Pool: s}).validate("", true) == nil }

// CheckBuildPool is what the policies that cover env say against a
// project's own build pool (nil: nothing). Only policies that deny refuse
// it; the cluster's pool is an admin's choice and is not checked.
func CheckBuildPool(ps []Policy, env, pool string) error {
	v := Evaluate(ps, env, func(p *Policy) []string {
		if len(p.NodePools) == 0 || p.allowsPool(pool) {
			return nil
		}
		return []string{fmt.Sprintf("builds run in node pool %s, allowed: %s", pool, strings.Join(p.NodePools, ", "))}
	})
	if len(v.Deny) == 0 {
		return nil
	}
	return errors.New(strings.Join(v.Deny, "; "))
}
