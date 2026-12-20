package render

import (
	"strconv"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// MetricsTag marks the Consul services the cluster's Prometheus scrapes
// (app.Metrics, deploy/jobs/autoscaler.nomad.hcl). Not the edge's Tag: the
// edge never routes to them.
const MetricsTag = "flotila.metrics"

// MetricsServiceName is the Consul service of a service's metrics.
func MetricsServiceName(a *app.App, svc string) string { return a.ConsulName(svc) + "-metrics" }

// metricsPortLabel is the network port of the metrics when they are not on
// the service's own port.
const metricsPortLabel = "metrics"

// addMetrics registers the service's metrics endpoint for scraping: a
// Consul service on the metrics port (the service's own, or a port of its
// own) whose meta tells Prometheus the path, interval and labels. No check:
// a scrape that fails is Prometheus' "up 0", not a reason to stop routing.
func addMetrics(a *app.App, sv *app.Service, tg *api.TaskGroup, task *api.Task) {
	m := sv.Metrics
	if m == nil {
		return
	}
	port := m.ScrapePort(sv)
	label := "http"
	if sv.Port == 0 || port != sv.Port {
		label = metricsPortLabel
		if len(tg.Networks) == 0 {
			tg.Networks = []*api.NetworkResource{{}}
		}
		tg.Networks[0].DynamicPorts = append(tg.Networks[0].DynamicPorts, api.Port{Label: label, To: port})
		ports, _ := task.Config["ports"].([]string)
		task.SetConfig("ports", append(ports, label))
	}
	tg.Services = append(tg.Services, &api.Service{
		Name:      MetricsServiceName(a, sv.Name),
		PortLabel: label,
		Provider:  "consul",
		Tags:      []string{MetricsTag},
		Meta: map[string]string{
			"flotila_app":              a.ID,
			"flotila_project":          a.Project,
			"flotila_environment":      a.Environment,
			"flotila_service":          sv.Name,
			"flotila_metrics_path":     m.ScrapePath(),
			"flotila_metrics_interval": strconv.Itoa(int(m.ScrapeInterval().Seconds())) + "s",
		},
	})
}
