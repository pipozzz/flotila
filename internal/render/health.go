package render

import (
	"net/http"
	"slices"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// healthCheck renders a service's own health check (app.HealthCheck) as a
// Consul check of its Nomad service. A command check is a script check run
// in the app task; failures restart the task through check_restart.
func healthCheck(sv *app.Service) api.ServiceCheck {
	h := sv.Check
	c := api.ServiceCheck{Interval: h.Every(), Timeout: h.Wait()}
	switch h.Kind() {
	case app.CheckHTTP:
		c.Type, c.Path = "http", h.Path
		// As the edge forwards it (see serviceGroup); the check's own
		// headers may replace it.
		c.Header = map[string][]string{"X-Forwarded-Proto": {"https"}}
		for k, v := range h.Headers {
			k = http.CanonicalHeaderKey(k)
			c.Header[k] = []string{v}
		}
		if h.Host != "" {
			c.Header["Host"] = []string{h.Host}
		}
	case app.CheckTCP:
		c.Type = "tcp"
	case app.CheckGRPC:
		c.Type, c.GRPCService = "grpc", h.GRPCService
	case app.CheckCommand:
		c.Type, c.TaskName = "script", "app"
		c.Command, c.Args = h.Command[0], slices.Clone(h.Command[1:])
	}
	if h.Failures > 0 {
		c.CheckRestart = &api.CheckRestart{Limit: h.Failures, Grace: ptr(h.GracePeriod())}
	}
	return c
}
