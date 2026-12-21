package store

import (
	"github.com/hashicorp/nomad/api"
)

const (
	// metricsTokenPath keeps the control plane's scrape token when none
	// is given in FLOTILA_METRICS_TOKEN.
	metricsTokenPath = "flotila/metrics-token"
	// MetricsScrapeVarPath is where the autoscaler's Prometheus task
	// (group autoscaler, task prometheus) reads the token to scrape the
	// control plane: its own job's variable, readable by workload identity.
	MetricsScrapeVarPath = "nomad/jobs/flotila-autoscaler/autoscaler/prometheus"
	// MetricsScrapeKey is the item holding the token there.
	MetricsScrapeKey = "FLOTILA_METRICS_TOKEN"
)

// MetricsToken reads the stored scrape token ("" when there is none).
func (s *Store) MetricsToken() (string, error) {
	v, _, err := s.c.Variables().Peek(metricsTokenPath, nil)
	if err != nil || v == nil {
		return "", err
	}
	return v.Items["token"], nil
}

// EnsureMetricsToken stores token when no token is stored and returns the
// token in force (another replica's, when it was first).
func (s *Store) EnsureMetricsToken(token string) (string, error) {
	if cur, err := s.MetricsToken(); err != nil || cur != "" {
		return cur, err
	}
	if err := s.checkedPut(&api.Variable{Path: metricsTokenPath, Items: api.VariableItems{"token": token}}); err != nil {
		return s.MetricsToken()
	}
	return token, nil
}

// MirrorMetricsToken writes token into the autoscaler's variable for its
// Prometheus when it is not there already; it reports whether it wrote.
func (s *Store) MirrorMetricsToken(token string) (bool, error) {
	q := &api.QueryOptions{Namespace: "flotila-system"}
	v, _, err := s.c.Variables().Peek(MetricsScrapeVarPath, q)
	if err != nil {
		return false, err
	}
	if v != nil && v.Items[MetricsScrapeKey] == token {
		return false, nil
	}
	w := &api.WriteOptions{Namespace: "flotila-system"}
	if v == nil {
		_, _, err = s.c.Variables().CheckedCreate(&api.Variable{Namespace: "flotila-system", Path: MetricsScrapeVarPath,
			Items: api.VariableItems{MetricsScrapeKey: token}}, w)
	} else {
		v.Items[MetricsScrapeKey] = token
		_, _, err = s.c.Variables().CheckedUpdate(v, w)
	}
	return err == nil, err
}
