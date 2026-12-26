package server

// The CLI versions a control plane asks for (#831): GET /api/system
// answers "cli" {min, recommended} so `flotila upgrade` knows which
// release to fetch and every CLI command can say once a day that it is
// older than the control plane's minor (cmd/flotila/upgrade.go).

import (
	"fmt"
	"regexp"
)

// cliVersions: the "cli" field of GET /api/system.
type cliVersions struct {
	// Min: the oldest CLI the control plane expects without a notice
	// (its own major.minor, patch 0).
	Min string `json:"min"`
	// Recommended: the release `flotila upgrade` installs (the control
	// plane's own).
	Recommended string `json:"recommended"`
}

var releaseVersionPat = regexp.MustCompile(`^v([0-9]{1,4})\.([0-9]{1,4})\.([0-9]{1,4})$`)

// cliVersionsFor answers nil for a build that is not a release
// ("dev", a pre-release): there is no CLI release to point at.
func cliVersionsFor(version string) *cliVersions {
	m := releaseVersionPat.FindStringSubmatch(version)
	if m == nil {
		return nil
	}
	return &cliVersions{Min: fmt.Sprintf("v%s.%s.0", m[1], m[2]), Recommended: version}
}
