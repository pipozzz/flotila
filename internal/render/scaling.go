package render

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// App autoscaling: a service's scaling block for the Nomad Autoscaler
// (deploy/jobs/autoscaler.nomad.hcl). CPU and memory come from Nomad
// (nomad-apm); requests per second from Prometheus, which scrapes the edge
// (Caddy, requests per host) and the Nomad clients (one memory series per
// running allocation, to count instances). target-value wants the metric
// per instance: count * metric / target is the new count.

// ScalingCheck names, for the UI and events.
const (
	CheckCPU    = "cpu"
	CheckMemory = "memory"
	CheckRPS    = "requests"
)

// RPSQuery is the requests per second per instance of a service: requests
// to its domains at the edge over the last minute (Caddy counts a site's
// requests once, under its top-level "subroute" handler), divided by its
// running instances.
func RPSQuery(a *app.App, sv *app.Service) string {
	hosts := make([]string, len(sv.Domains))
	for i, d := range sv.Domains {
		hosts[i] = regexp.QuoteMeta(strings.ToLower(d))
	}
	// PromQL string literals take Go-style escapes: "\." must be "\\.".
	re := strings.ReplaceAll(strings.Join(hosts, "|"), `\`, `\\`)
	return fmt.Sprintf(`(sum(rate(caddy_http_requests_total{host=~"%s"}[1m])) or vector(0))`+
		` / clamp_min(count(nomad_client_allocs_memory_usage{namespace="default",job=%s,task_group=%s,task="app"}), 1)`,
		re, strconv.Quote(a.ID), strconv.Quote(sv.Name))
}

func check(source, query string, target float64) map[string]any {
	return map[string]any{
		"source": source, "query": query,
		"strategy": []any{map[string]any{"target-value": []any{map[string]any{"target": target}}}},
	}
}

func scaling(a *app.App, sv *app.Service) *api.ScalingPolicy {
	as := sv.Autoscale
	var checks []any
	if as.CPU > 0 {
		checks = append(checks, map[string]any{CheckCPU: []any{check("nomad-apm", "avg_cpu-allocated", float64(as.CPU))}})
	}
	if as.Memory > 0 {
		checks = append(checks, map[string]any{CheckMemory: []any{check("nomad-apm", "avg_memory-allocated", float64(as.Memory))}})
	}
	if as.RPS > 0 && len(sv.Domains) > 0 {
		checks = append(checks, map[string]any{CheckRPS: []any{check("prometheus", RPSQuery(a, sv), as.RPS)}})
	}
	cooldown := as.Cooldown
	if cooldown == 0 {
		cooldown = 120
	}
	return &api.ScalingPolicy{
		Min:     ptr(int64(as.Min)),
		Max:     ptr(int64(as.Max)),
		Enabled: ptr(true),
		Policy: map[string]any{
			"cooldown":            fmt.Sprintf("%ds", cooldown),
			"evaluation_interval": "30s",
			"check":               checks,
		},
	}
}
