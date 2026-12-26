package app

import (
	"errors"
	"fmt"
	"slices"

	"github.com/pipozzz/flotila/internal/secretscan"
)

// Secret scanning of git builds (source.secret_scan, #829): a step of the
// build job scans the checked-out tree for credentials (the rules of
// internal/secretscan) before BuildKit runs; findings go to the build's
// log as hashes, the control plane records them (server/secretscan.go).
const (
	SecretScanOff   = "off"
	SecretScanWarn  = "warn"
	SecretScanBlock = "block"
)

// SecretScanModes are the values of source.secret_scan.mode ("" = warn).
var SecretScanModes = []string{SecretScanOff, SecretScanWarn, SecretScanBlock}

// MaxSecretScanIgnore bounds source.secret_scan.ignore.
const MaxSecretScanIgnore = 100

// SecretScan is a git source's secret scan.
type SecretScan struct {
	// Mode: "warn" (default: findings reported, the build goes on),
	// "block" (a finding fails the build before it builds) or "off".
	Mode string `json:"mode,omitempty"`
	// Ignore: paths (globs: "**", "*", "?"; without "/" in any
	// directory, "dir/" a directory) left out of the scan, and findings'
	// hashes (16 hex digits) that are not reported.
	Ignore []string `json:"ignore,omitempty"`
}

// SecretScanMode is the source's mode: off for followers (their source
// app's builds are scanned) and apps without a source, warn by default.
func (g *GitSource) SecretScanMode() string {
	if g == nil || g.FromApp != "" {
		return SecretScanOff
	}
	if g.SecretScan == nil || g.SecretScan.Mode == "" {
		return SecretScanWarn
	}
	return g.SecretScan.Mode
}

// SecretScanIgnore splits the ignore list into path globs and hashes.
func (g *GitSource) SecretScanIgnore() (globs, hashes []string) {
	if g == nil || g.SecretScan == nil {
		return nil, nil
	}
	for _, e := range g.SecretScan.Ignore {
		if secretscan.IsHash(e) {
			hashes = append(hashes, e)
		} else {
			globs = append(globs, e)
		}
	}
	return globs, hashes
}

// SecretScanConfig identifies the rules and the ignore list a scan ran
// with (secretscan.ConfigHash).
func (g *GitSource) SecretScanConfig() string {
	var ign []string
	if g != nil && g.SecretScan != nil {
		ign = g.SecretScan.Ignore
	}
	return secretscan.ConfigHash(ign)
}

func (g *GitSource) validateSecretScan() []error {
	s := g.SecretScan
	if s == nil {
		return nil
	}
	var errs []error
	if s.Mode != "" && !slices.Contains(SecretScanModes, s.Mode) {
		errs = append(errs, errors.New("source.secret_scan.mode: off, warn or block"))
	}
	if len(s.Ignore) > MaxSecretScanIgnore {
		errs = append(errs, fmt.Errorf("source.secret_scan.ignore: at most %d entries", MaxSecretScanIgnore))
	}
	for _, e := range s.Ignore {
		if !secretscan.IsHash(e) && !secretscan.ValidGlob(e) {
			errs = append(errs, fmt.Errorf("source.secret_scan.ignore %q: a finding's hash (16 hex digits) or a relative path glob of letters, digits, . _ - + @ / * ? and spaces", e))
		}
	}
	return errs
}

// secretScanRank orders modes for policies: off < warn < block.
func secretScanRank(m string) int { return slices.Index(SecretScanModes, m) }
