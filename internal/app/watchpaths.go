package app

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// Watch paths (source.watch_paths): glob patterns relative to the
// repository root that decide whether a push builds a git app. A push
// builds when one of its changed files matches an include pattern and no
// exclude pattern ("!" in front). Only excludes: everything else counts.
//
// Patterns: "*", "?" and "[...]" match within one path segment (like
// path.Match), "**" matches any number of segments (none included). A
// pattern that matches a directory covers the files under it, so
// "services/api" is "services/api/**".

// MaxWatchPaths bounds source.watch_paths.
const MaxWatchPaths = 50

func validateWatchPaths(ps []string) []error {
	var errs []error
	if len(ps) > MaxWatchPaths {
		errs = append(errs, fmt.Errorf("source.watch_paths: at most %d patterns", MaxWatchPaths))
	}
	for _, p := range ps {
		if err := checkWatchPattern(p); err != nil {
			errs = append(errs, fmt.Errorf("source.watch_paths: %q: %w", p, err))
		}
	}
	return errs
}

func checkWatchPattern(p string) error {
	g := strings.TrimPrefix(p, "!")
	g = strings.TrimPrefix(g, "/")
	switch {
	case g == "":
		return errors.New("empty pattern")
	case len(p) > 256:
		return errors.New("longer than 256 characters")
	case strings.ContainsAny(p, "\x00\n\r\\"):
		return errors.New("invalid characters")
	}
	for seg := range strings.SplitSeq(strings.TrimSuffix(g, "/"), "/") {
		switch seg {
		case "":
			return errors.New("empty path segment (//)")
		case ".", "..":
			return errors.New("relative segments (. or ..) are not allowed")
		case "**":
			continue
		}
		if strings.Contains(seg, "**") {
			return errors.New(`"**" must be a whole path segment`)
		}
		if _, err := path.Match(seg, ""); err != nil {
			return errors.New("bad pattern syntax")
		}
	}
	return nil
}

// WatchMatch reports whether a push that changed files builds, and the
// first file that decided it.
func WatchMatch(patterns, files []string) (string, bool) {
	var inc, exc [][]string
	for _, p := range patterns {
		if g, ok := strings.CutPrefix(p, "!"); ok {
			exc = append(exc, globSegs(g))
		} else {
			inc = append(inc, globSegs(p))
		}
	}
	if len(inc) == 0 {
		inc = [][]string{{"**"}}
	}
	for _, f := range files {
		fs := strings.Split(strings.Trim(f, "/"), "/")
		if anyGlob(inc, fs) && !anyGlob(exc, fs) {
			return f, true
		}
	}
	return "", false
}

func globSegs(p string) []string {
	return strings.Split(strings.Trim(p, "/"), "/")
}

// anyGlob: one of the patterns matches the file or a directory above it.
func anyGlob(globs [][]string, file []string) bool {
	for _, g := range globs {
		for n := len(file); n > 0; n-- {
			if globMatch(g, file[:n]) {
				return true
			}
		}
	}
	return false
}

// globMatch matches path segments against pattern segments; "**" takes
// any number of segments.
func globMatch(g, f []string) bool {
	for len(g) > 0 {
		if g[0] == "**" {
			for len(g) > 0 && g[0] == "**" {
				g = g[1:]
			}
			if len(g) == 0 {
				return true
			}
			for i := 0; i <= len(f); i++ {
				if globMatch(g, f[i:]) {
					return true
				}
			}
			return false
		}
		if len(f) == 0 {
			return false
		}
		if ok, _ := path.Match(g[0], f[0]); !ok {
			return false
		}
		g, f = g[1:], f[1:]
	}
	return len(f) == 0
}
