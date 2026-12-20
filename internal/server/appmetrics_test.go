package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestMetricQueryFrom(t *testing.T) {
	q, err := metricQueryFrom(url.Values{"metric": {"jobs_total"}, "func": {"rate"}, "window_seconds": {"120"}, "by": {"queue"},
		"label": {"status=failed", "env=a=b"}, "service": {"worker"}})
	if err != nil || q.Window != 120 || q.Labels["status"] != "failed" || q.Labels["env"] != "a=b" || q.Service != "worker" {
		t.Fatalf("%+v %v", q, err)
	}
	for _, v := range []url.Values{
		{"metric": {"x"}, "func": {"rate"}, "label": {"novalue"}},
		{"metric": {"x"}, "func": {"rate"}, "label": {"flotila_app=other--e--a"}},
		{"metric": {"x"}, "func": {"histogram_quantile"}, "quantile": {"high"}},
		{"metric": {`x{flotila_app="b"}`}, "func": {"rate"}},
		{"metric": {"x"}, "func": {`rate(y[1m])) or sum(z`}},
	} {
		if _, err := metricQueryFrom(v); err == nil {
			t.Errorf("%v accepted", v)
		}
	}
	a := &app.App{ID: "p--e--a", Services: []app.Service{{Name: "web"}}}
	if err := validMetricQuery(a, &app.MetricQuery{Metric: "x", Func: "rate", Service: "worker"}); err == nil {
		t.Fatal("unknown service accepted")
	}
	spec := metricChartSpec(a, "k", "t", "per_second", &app.MetricQuery{Metric: "x", Func: "rate", By: "code"}, time.Minute)
	if spec.queries[0].label != "code" || !strings.Contains(spec.queries[0].promQL, `flotila_app="p--e--a"`) {
		t.Fatalf("%+v", spec)
	}
}

// Metric rules against a fake Prometheus: each rule's query carries its
// app's label; above and below thresholds; a failing query is unknown.
func TestMetricObservations(t *testing.T) {
	var mu sync.Mutex
	var queries []string
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		switch {
		case strings.Contains(q, "broken"):
			w.Write([]byte(`{"status":"error","error":"bad"}`))
		case strings.Contains(q, "queue_depth"):
			w.Write([]byte(`{"status":"success","data":{"result":[
				{"metric":{"queue":"mail"},"value":[1,"120"]},{"metric":{"queue":"pdf"},"value":[1,"3"]}]}}`))
		default:
			w.Write([]byte(`{"status":"success","data":{"result":[{"metric":{},"value":[1,"0.5"]}]}}`))
		}
	}))
	defer prom.Close()
	PrometheusAddr = strings.TrimPrefix(prom.URL, "http://")
	defer func() { PrometheusAddr = "" }()

	rule := func(name, metric string, th float64, below bool, by string) *store.AlertRule {
		return &store.AlertRule{Name: name, Kind: "metric", Threshold: th, Project: "shop", Environment: "prod", App: "api",
			Metric: &store.MetricMatch{MetricQuery: app.MetricQuery{Metric: metric, Func: "max", By: by}, Below: below}}
	}
	rules := []*store.AlertRule{
		rule("deep", "queue_depth", 100, false, "queue"),
		rule("ratio", "hit_ratio", 0.9, true, ""),
		rule("fine", "hit_ratio", 0.2, true, ""),
		rule("bad", "broken", 1, false, ""),
		{Name: "other", Kind: "log_match"},
	}
	obs, unknown := (&Server{}).metricObservations(rules)
	if len(unknown) != 1 || unknown[0] != "metric/bad" {
		t.Fatalf("unknown %v", unknown)
	}
	if len(queries) != 4 {
		t.Fatalf("queries %v", queries)
	}
	for _, q := range queries {
		if !strings.Contains(q, `{flotila_app="shop--prod--api"}[300s]`) {
			t.Errorf("query without the app's label or window: %s", q)
		}
	}
	cs := conditions(rules, obs)
	if len(cs) != 2 {
		t.Fatalf("conditions %+v", cs)
	}
	if cs[0].Key != "metric/deep/mail#deep" || cs[0].Rule != "deep" || !strings.Contains(cs[0].Detail, "max of queue_depth by queue (queue=mail) of shop/prod/api is 120, at or above the threshold 100") {
		t.Errorf("deep: %+v", cs[0])
	}
	if cs[1].Key != "metric/ratio#ratio" || !strings.Contains(cs[1].Detail, "is 0.5, below the threshold 0.9") {
		t.Errorf("ratio: %+v", cs[1])
	}

	PrometheusAddr = ""
	if _, unknown := (&Server{}).metricObservations(nil); unknown != nil {
		t.Fatal("no rules: nothing unknown")
	}
}
