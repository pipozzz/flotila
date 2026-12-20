package app

import (
	"strings"
	"testing"
	"time"
)

func TestValidateMetrics(t *testing.T) {
	for _, c := range []struct {
		sv   Service
		want string // "" = valid
	}{
		{Service{Name: "web", Port: 8080, Metrics: &Metrics{}}, ""},
		{Service{Name: "web", Port: 8080, Metrics: &Metrics{Port: 9090, Path: "/prom/metrics", Interval: "15s"}}, ""},
		{Service{Name: "worker", Metrics: &Metrics{}}, "port: the service has none"},
		{Service{Name: "worker", Metrics: &Metrics{Port: 9100}}, ""},
		{Service{Name: "web", Port: 80, Metrics: &Metrics{Port: 70000}}, "port: 1-65535"},
		{Service{Name: "web", Port: 80, Metrics: &Metrics{Path: "metrics"}}, "path"},
		{Service{Name: "web", Port: 80, Metrics: &Metrics{Path: "/m etrics"}}, "path"},
		{Service{Name: "web", Port: 80, Metrics: &Metrics{Interval: "5s"}}, "interval"},
		{Service{Name: "web", Port: 80, Metrics: &Metrics{Interval: "10m"}}, "interval"},
		{Service{Name: "web", Port: 80, Metrics: &Metrics{Interval: "15.5s"}}, "interval"},
	} {
		errs := c.sv.validateMetrics("")
		switch {
		case c.want == "" && len(errs) > 0:
			t.Errorf("%+v: %v", c.sv.Metrics, errs)
		case c.want != "" && (len(errs) == 0 || !strings.Contains(errs[0].Error(), c.want)):
			t.Errorf("%+v: %v, want %q", c.sv.Metrics, errs, c.want)
		}
	}
	m := &Metrics{}
	sv := &Service{Port: 3000}
	if m.ScrapePort(sv) != 3000 || m.ScrapePath() != "/metrics" || m.ScrapeInterval() != 30*time.Second {
		t.Fatal("defaults")
	}
}

func TestMetricQuery(t *testing.T) {
	bad := []MetricQuery{
		{Metric: "1bad", Func: "rate"},
		{Metric: "x", Func: "irate"},
		{Metric: "x", Func: "histogram_quantile", Quantile: 0.9},
		{Metric: "x_bucket", Func: "histogram_quantile", Quantile: 1},
		{Metric: "x", Func: "avg", Quantile: 0.5},
		{Metric: "x", Func: "rate", Window: 30},
		{Metric: "x", Func: "rate", Labels: map[string]string{"flotila_app": "other"}},
		{Metric: "x", Func: "rate", Labels: map[string]string{"__name__": "y"}},
		{Metric: "x", Func: "rate", Labels: map[string]string{"a-b": "y"}},
		{Metric: "x", Func: "rate", By: "le"},
		{Metric: "x", Func: "rate", By: "flotila_app"},
		{Metric: "x", Func: "rate", Service: "Web"},
		{Metric: `x{flotila_app="b"}`, Func: "rate"},
	}
	for _, q := range bad {
		if q.Validate() == nil {
			t.Errorf("%+v accepted", q)
		}
	}
	for _, c := range []struct {
		q    MetricQuery
		want string
	}{
		{MetricQuery{Metric: "http_requests_total", Func: "rate"},
			`sum (rate(http_requests_total{flotila_app="p--e--a"}[60s]))`},
		{MetricQuery{Metric: "http_requests_total", Func: "rate", By: "code", Service: "web", Labels: map[string]string{"method": `G"ET`, "a": "1"}},
			`sum by (code) (rate(http_requests_total{flotila_app="p--e--a",flotila_service="web",a="1",method="G\"ET"}[60s]))`},
		{MetricQuery{Metric: "queue_depth", Func: "max", Window: 300},
			`max (max_over_time(queue_depth{flotila_app="p--e--a"}[300s]))`},
		{MetricQuery{Metric: "queue_depth", Func: "sum", By: "queue"},
			`sum by (queue) (avg_over_time(queue_depth{flotila_app="p--e--a"}[60s]))`},
		{MetricQuery{Metric: "req_seconds_bucket", Func: "histogram_quantile", Quantile: 0.95, By: "route"},
			`histogram_quantile(0.95, sum by (le, route) (rate(req_seconds_bucket{flotila_app="p--e--a"}[60s])))`},
	} {
		if err := c.q.Validate(); err != nil {
			t.Errorf("%+v: %v", c.q, err)
		}
		if got := c.q.PromQL("p--e--a", time.Minute); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
	q := MetricQuery{Metric: "req_seconds_bucket", Func: "histogram_quantile", Quantile: 0.99, Service: "web", By: "route"}
	if d := q.Describe(); d != "p99 of req_seconds {service=web} by route" {
		t.Fatal(d)
	}
}
