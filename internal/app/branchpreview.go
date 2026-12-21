package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Branch previews (Previews.Branches): a push to a branch matching one of
// the patterns copies the preview source environment to br-<slug>, like a
// pull request's pr-<n>, and deleting the branch removes it.

// BranchEnvPrefix starts the environment of every branch preview.
const BranchEnvPrefix = "br-"

// MaxBranchPatterns bounds previews.branches; DefaultMaxBranches is
// previews.max_branches when unset.
const (
	MaxBranchPatterns  = 20
	DefaultMaxBranches = 5
)

var prEnvRe = regexp.MustCompile(`^pr-[0-9]+$`)

// IsPRPreviewEnv: the environment of a pull request preview.
func IsPRPreviewEnv(env string) bool { return prEnvRe.MatchString(env) }

// IsBranchPreviewEnv: the environment of a branch preview.
func IsBranchPreviewEnv(env string) bool { return strings.HasPrefix(env, BranchEnvPrefix) }

// IsPreviewEnv: a preview of either kind, made and removed by webhooks.
func IsPreviewEnv(env string) bool { return IsPRPreviewEnv(env) || IsBranchPreviewEnv(env) }

// maxSlug keeps br-<slug> within an environment name's 30 characters.
const maxSlug = 30 - len(BranchEnvPrefix)

// BranchSlug turns a branch into the environment segment's alphabet:
// lowercase letters and digits, single dashes, at most 27 characters.
func BranchSlug(branch string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(branch) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
	}
	s := b.String()
	if len(s) > maxSlug {
		s = strings.TrimRight(s[:maxSlug], "-")
	}
	if s == "" {
		s = "branch"
	}
	return s
}

// shortHash: 6 hex characters of s.
func shortHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:3])
}

// BranchEnvs are the environment names a branch's preview may take, in
// order: br-<slug>, then br-<slug>-<hash> for when another branch (or an
// environment of the same name) has the first one.
func BranchEnvs(branch string) []string {
	slug := BranchSlug(branch)
	short := slug
	if len(short) > maxSlug-7 {
		short = strings.TrimRight(short[:maxSlug-7], "-")
	}
	return []string{BranchEnvPrefix + slug, BranchEnvPrefix + short + "-" + shortHash(branch)}
}

// BranchMatch reports whether previews.branches covers branch: one of the
// patterns matches it and no exclude ("!" in front) does. Patterns are
// globs over the branch's "/" segments like source.watch_paths: "*" stays
// within a segment, "**" spans any number of them.
func (pv *Previews) BranchMatch(branch string) bool {
	if pv == nil || branch == "" {
		return false
	}
	segs := strings.Split(branch, "/")
	in := false
	for _, p := range pv.Branches {
		if g, ok := strings.CutPrefix(p, "!"); ok {
			if globMatch(globSegs(g), segs) {
				return false
			}
		} else if globMatch(globSegs(p), segs) {
			in = true
		}
	}
	return in
}

// BranchLimit is previews.max_branches with its default.
func (pv *Previews) BranchLimit() int {
	if pv == nil || pv.MaxBranches <= 0 {
		return DefaultMaxBranches
	}
	return pv.MaxBranches
}

// EnvDomain is a service's domain in the preview environment env: one
// label below Domain (<env>-<app>[-<service>]), shortened with a hash to
// fit a DNS label's 63 characters.
func (pv *Previews) EnvDomain(env, app, svc string) string {
	l := env + "-" + app
	if svc != "web" {
		l += "-" + svc
	}
	if len(l) > 63 {
		l = strings.TrimRight(l[:56], "-") + "-" + shortHash(l)
	}
	return l + "." + pv.Domain
}

func validateBranchPatterns(ps []string, maxBranches int) []error {
	var errs []error
	if len(ps) > MaxBranchPatterns {
		errs = append(errs, fmt.Errorf("previews.branches: at most %d patterns", MaxBranchPatterns))
	}
	includes := 0
	for _, p := range ps {
		if err := checkWatchPattern(p); err != nil {
			errs = append(errs, fmt.Errorf("previews.branches: %q: %w", p, err))
		}
		if !strings.HasPrefix(p, "!") {
			includes++
		}
	}
	if len(ps) > 0 && includes == 0 {
		errs = append(errs, errors.New("previews.branches: at least one pattern that is not an exclude"))
	}
	if maxBranches < 0 || maxBranches > 50 {
		errs = append(errs, errors.New("previews.max_branches: 0-50"))
	}
	return errs
}
