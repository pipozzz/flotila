package render

import (
	"fmt"

	"github.com/pipozzz/flotila/internal/app"
)

// ProfileName is the Pyroscope application name (its service_name label)
// of an app's service: the app's ID and the service joined by "--".
// Project, environment, app and service names have single dashes only, so
// the name splits back into one (app, service) pair, and the control plane selects one service's
// profiles by this exact label value (server/profiles.go).
func ProfileName(appID, service string) string {
	return appID + "--" + service
}

// ProfilingEnv is the continuous profiling env of a service while the
// cluster runs Pyroscope (deploy/jobs/profiles.nomad.hcl) at addr
// (http://host:port). The Pyroscope SDKs and agents read
// PYROSCOPE_SERVER_ADDRESS, PYROSCOPE_APPLICATION_NAME and
// PYROSCOPE_LABELS (Java, .NET, Python, Ruby, Node; a Go program passes
// them to pyroscope.Start itself). As with OTelEnv, the app's own env
// wins: an app can send elsewhere or turn profiling off.
func ProfilingEnv(a *app.App, service string) map[string]string {
	return map[string]string{
		"PYROSCOPE_SERVER_ADDRESS":   a.Profiling,
		"PYROSCOPE_APPLICATION_NAME": ProfileName(a.ID, service),
		"PYROSCOPE_LABELS": fmt.Sprintf("flotila_project=%s,flotila_environment=%s,flotila_app=%s,flotila_service=%s",
			a.Project, a.Environment, a.Name, service),
	}
}
