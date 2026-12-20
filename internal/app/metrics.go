package app

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Custom app metrics: a service's Metrics registers its instances for
// scraping by the cluster's Prometheus (the app autoscaling job,
// deploy/jobs/autoscaler.nomad.hcl): a Consul service tagged
// flotila.metrics whose meta names the app, project, environment and
// service (render/render.go). Prometheus sets those as the labels
// flotila_app, flotila_project, flotila_environment and flotila_service;
// the app's own labels of those names are renamed (honor_labels off), so
// an app can't pass its series off as another app's.
//
// MetricQuery is how callers ask for an app's series: a metric name, a
// function from a short list, a window and label matchers. The control
// plane writes the PromQL itself with flotila_app="<id>" in the selector,
// so a chart or an alert rule only ever reads its own app's series.

// Metrics is where a service exposes Prometheus metrics.
type Metrics struct {
	// Port the metrics listen on in the container; 0 = the service's port.
	Port int `json:"port,omitempty"`
	// Path of the metrics; default /metrics.
	Path string `json:"path,omitempty"`
	// Interval between scrapes ("30s"; 10s-5m, default 30s).
	Interval string `json:"interval,omitempty"`
}

// Metrics defaults and bounds.
const (
	MetricsDefaultPath     = "/metrics"
	MetricsDefaultInterval = 30 * time.Second
	MetricsMinInterval     = 10 * time.Second
	MetricsMaxInterval     = 5 * time.Minute
)

// ScrapePort is the container port of the metrics.
func (m *Metrics) ScrapePort(sv *Service) int {
	if m.Port > 0 {
		return m.Port
	}
	return sv.Port
}

// ScrapePath is the metrics' path.
func (m *Metrics) ScrapePath() string {
	if m.Path == "" {
		return MetricsDefaultPath
	}
	return m.Path
}

// ScrapeInterval is the time between scrapes.
func (m *Metrics) ScrapeInterval() time.Duration { return durOr(m.Interval, MetricsDefaultInterval) }

var metricsPathRe = regexp.MustCompile(`^/[A-Za-z0-9._~/%-]{0,200}$`)

func (sv *Service) validateMetrics(pre string) []error {
	m := sv.Metrics
	if m == nil {
		return nil
	}
	pre += "metrics: "
	var errs []error
	if m.Port < 0 || m.Port > 65535 {
		errs = append(errs, errors.New(pre+"port: 1-65535"))
	}
	if m.ScrapePort(sv) == 0 {
		errs = append(errs, errors.New(pre+"port: the service has none of its own (a worker): say where the metrics listen"))
	}
	if m.Path != "" && !metricsPathRe.MatchString(m.Path) {
		errs = append(errs, errors.New(pre+"path: an absolute path like /metrics (letters, digits, . _ ~ / % -)"))
	}
	if m.Interval != "" {
		d, err := time.ParseDuration(m.Interval)
		if err != nil || d < MetricsMinInterval || d > MetricsMaxInterval || d%time.Second != 0 {
			errs = append(errs, errors.New(pre+"interval: whole seconds from 10s to 5m, e.g. 30s"))
		}
	}
	return errs
}

// ScrapesMetrics: some service of the app exposes metrics.
func (a *App) ScrapesMetrics() bool {
	return slices.ContainsFunc(a.Services, func(sv Service) bool { return sv.Metrics != nil })
}

// Metric functions of a MetricQuery.
const (
	MetricRate     = "rate"               // per second, summed over the series (counters)
	MetricAvg      = "avg"                // average over the window and the series (gauges)
	MetricSum      = "sum"                // the series' averages over the window, added up
	MetricMax      = "max"                // highest value in the window
	MetricMin      = "min"                // lowest value in the window
	MetricQuantile = "histogram_quantile" // a quantile of a histogram (<name>_bucket)
)

// MetricFuncs are the functions a MetricQuery takes.
var MetricFuncs = []string{MetricRate, MetricAvg, MetricSum, MetricMax, MetricMin, MetricQuantile}

// MetricQuery is a query over one app's own series.
type MetricQuery struct {
	Metric string `json:"metric"`
	Func   string `json:"func"`
	// Quantile (histogram_quantile): above 0 and below 1, e.g. 0.95.
	Quantile float64 `json:"quantile,omitempty"`
	// Window of rate and the *_over_time functions in seconds (60-86400);
	// 0: a chart's step (at least a minute), an alert's 5 minutes.
	Window int `json:"window_seconds,omitempty"`
	// Service: only this service's instances.
	Service string `json:"service,omitempty"`
	// Labels the series must have (exact values).
	Labels map[string]string `json:"labels,omitempty"`
	// By: a series per value of this label (none: one series).
	By string `json:"by,omitempty"`
}

var (
	metricNameRe = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]{0,199}$`)
	labelNameRe  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,99}$`)
)

// Label names flotila sets on scraped series.
const (
	MetricLabelApp     = "flotila_app"
	MetricLabelService = "flotila_service"
)

// MetricLabelsMax is how many label matchers a query takes.
const MetricLabelsMax = 10

// ownLabel: a label flotila sets (or Prometheus keeps to itself).
func ownLabel(name string) bool {
	return strings.HasPrefix(name, "__") || strings.HasPrefix(name, "flotila_")
}

// Validate checks the query's parts; the PromQL is built from them only.
func (q *MetricQuery) Validate() error {
	switch {
	case !metricNameRe.MatchString(q.Metric):
		return errors.New("metric: a Prometheus metric name (letters, digits, _ and :)")
	case !slices.Contains(MetricFuncs, q.Func):
		return fmt.Errorf("func: one of %s", strings.Join(MetricFuncs, ", "))
	case q.Func == MetricQuantile && (q.Quantile <= 0 || q.Quantile >= 1):
		return errors.New("quantile: above 0 and below 1, e.g. 0.95")
	case q.Func != MetricQuantile && q.Quantile != 0:
		return errors.New("quantile is for histogram_quantile")
	case q.Func == MetricQuantile && !strings.HasSuffix(q.Metric, "_bucket"):
		return errors.New("histogram_quantile reads a histogram's buckets: a metric named <name>_bucket")
	case q.Window != 0 && (q.Window < 60 || q.Window > 86400):
		return errors.New("window_seconds: 60 to 86400")
	case q.Service != "" && !nameRe.MatchString(q.Service):
		return fmt.Errorf("service %q: not a service name", q.Service)
	case len(q.Labels) > MetricLabelsMax:
		return fmt.Errorf("labels: at most %d", MetricLabelsMax)
	case q.By != "" && (!labelNameRe.MatchString(q.By) || q.By == "le" || (ownLabel(q.By) && q.By != MetricLabelService)):
		return errors.New("by: a label name of the app's series (not le or __*)")
	}
	for k, v := range q.Labels {
		if !labelNameRe.MatchString(k) || ownLabel(k) {
			return fmt.Errorf("labels: %q is not a label of the app's own (flotila_* and __* are set by flotila; use service)", k)
		}
		if len(v) > 200 {
			return fmt.Errorf("labels: %s: at most 200 characters", k)
		}
	}
	return nil
}

// PromQL is the query for the app appID; win is the window when the
// query has none of its own.
func (q *MetricQuery) PromQL(appID string, win time.Duration) string {
	sel := []string{MetricLabelApp + "=" + strconv.Quote(appID)}
	if q.Service != "" {
		sel = append(sel, MetricLabelService+"="+strconv.Quote(q.Service))
	}
	for _, k := range slices.Sorted(maps.Keys(q.Labels)) {
		sel = append(sel, k+"="+strconv.Quote(q.Labels[k]))
	}
	if q.Window > 0 {
		win = time.Duration(q.Window) * time.Second
	}
	rng := fmt.Sprintf("%s{%s}[%ds]", q.Metric, strings.Join(sel, ","), int(win.Seconds()))
	by := ""
	if q.By != "" {
		by = " by (" + q.By + ")"
	}
	switch q.Func {
	case MetricRate:
		return fmt.Sprintf("sum%s (rate(%s))", by, rng)
	case MetricQuantile:
		le := "le"
		if q.By != "" {
			le += ", " + q.By
		}
		return fmt.Sprintf("histogram_quantile(%s, sum by (%s) (rate(%s)))", strconv.FormatFloat(q.Quantile, 'f', -1, 64), le, rng)
	case MetricSum:
		return fmt.Sprintf("sum%s (avg_over_time(%s))", by, rng)
	default: // avg, max, min
		return fmt.Sprintf("%s%s (%s_over_time(%s))", q.Func, by, q.Func, rng)
	}
}

// Describe says in words what the query reads.
func (q *MetricQuery) Describe() string {
	var s string
	switch q.Func {
	case MetricRate:
		s = "rate of " + q.Metric
	case MetricQuantile:
		s = fmt.Sprintf("p%s of %s", strconv.FormatFloat(q.Quantile*100, 'f', -1, 64), strings.TrimSuffix(q.Metric, "_bucket"))
	default:
		s = q.Func + " of " + q.Metric
	}
	var parts []string
	if q.Service != "" {
		parts = append(parts, "service="+q.Service)
	}
	for _, k := range slices.Sorted(maps.Keys(q.Labels)) {
		parts = append(parts, k+"="+q.Labels[k])
	}
	if len(parts) > 0 {
		s += " {" + strings.Join(parts, ", ") + "}"
	}
	if q.By != "" {
		s += " by " + q.By
	}
	return s
}
