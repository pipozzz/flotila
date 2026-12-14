// Package deploy holds the job files of flotila's platform components, so
// the control plane installs them from the UI with the same specs
// install.sh runs.
package deploy

import (
	"embed"
	"strings"
)

// Jobs are the job files, jobs/*.nomad.hcl.
//
//go:embed jobs/*.nomad.hcl
var Jobs embed.FS

//go:embed caddy/VERSION
var edgeVersion string

// EdgeImage is the edge image install.sh runs for this release.
func EdgeImage() string {
	return "ghcr.io/pipozzz/flotila-caddy:" + strings.TrimSpace(edgeVersion)
}
