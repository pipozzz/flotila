package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Custom app metrics: what an app's services expose on their metrics
// endpoint (app.Metrics), scraped by the cluster's Prometheus with the
// labels flotila_app and flotila_service. Callers never write PromQL: they
// pick a metric name, a function, a window and labels (app.MetricQuery),
// and the control plane builds the query with flotila_app="<the app in the
// URL>", so project scoping holds like in the metrics history. Saved
// charts live in flotila/metric-charts/<app>; alert rules of kind metric
// run the same queries (metricObservations).

// metricAppSel selects every series of an app.
func metricAppSel(id string) string {
	return "{" + app.MetricLabelApp + "=" + strconv.Quote(id) + "}"
}

// hiddenMetric: series Prometheus adds to every target (shown as the
// targets' state instead).
func hiddenMetric(name string) bool { return name == "up" || strings.HasPrefix(name, "scrape_") }

// promGet runs a GET against Prometheus' API and decodes data into out.
func promGet(ctx context.Context, addr, path string, v url.Values, out any) error {
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+addr+path+"?"+v.Encode(), nil)
	resp, err := promHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var r struct {
		Status string          `json:"status"`
		Error  string          `json:"error"`
		Data   json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&r); err != nil {
		return err
	}
	if r.Status != "success" {
		return fmt.Errorf("prometheus: %s", r.Error)
	}
	return json.Unmarshal(r.Data, out)
}

type metricTarget struct {
	Service  string `json:"service"`
	Instance string `json:"instance"`
	Up       bool   `json:"up"`
}

// appMetricNames: GET /api/apps/{name}/metrics/custom/names, the metric
// names the app's series had in the last day, and its scrape targets.
func (s *Server) appMetricNames(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	prom, err := s.prometheus()
	if err != nil {
		httpErr(w, 503, fmt.Errorf("custom metrics need the Prometheus of app autoscaling: %w", err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var names []string
	v := url.Values{"match[]": {metricAppSel(a.ID)}, "start": {strconv.FormatInt(time.Now().Add(-24*time.Hour).Unix(), 10)}}
	if err := promGet(ctx, prom, "/api/v1/label/__name__/values", v, &names); err != nil {
		httpErr(w, 502, err)
		return
	}
	names = slices.DeleteFunc(names, hiddenMetric)
	sort.Strings(names)
	targets := []metricTarget{}
	if res, err := promQuery(ctx, prom, "up"+metricAppSel(a.ID)); err == nil {
		for _, x := range res {
			targets = append(targets, metricTarget{Service: x.Metric[app.MetricLabelService], Instance: x.Metric["instance"], Up: x.Value == 1})
		}
		sort.Slice(targets, func(i, j int) bool {
			return targets[i].Service+" "+targets[i].Instance < targets[j].Service+" "+targets[j].Instance
		})
	}
	var services []string
	for _, sv := range a.Services {
		if sv.Metrics != nil {
			services = append(services, sv.Name)
		}
	}
	writeJSON(w, map[string]any{"names": names, "targets": targets, "services": services})
}

// metricLabelValuesMax is how many values of a label the labels list keeps.
const metricLabelValuesMax = 50

// appMetricLabels: GET /api/apps/{name}/metrics/custom/labels?metric=x,
// the labels of the metric's series in the last hour with their values
// (flotila's own and Prometheus' left out), for the label and "by" pickers.
func (s *Server) appMetricLabels(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	metric := r.URL.Query().Get("metric")
	if err := (&app.MetricQuery{Metric: metric, Func: app.MetricAvg}).Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	prom, err := s.prometheus()
	if err != nil {
		httpErr(w, 503, fmt.Errorf("custom metrics need the Prometheus of app autoscaling: %w", err))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var series []map[string]string
	v := url.Values{"match[]": {metric + metricAppSel(a.ID)}, "start": {strconv.FormatInt(time.Now().Add(-time.Hour).Unix(), 10)}, "limit": {"2000"}}
	if err := promGet(ctx, prom, "/api/v1/series", v, &series); err != nil {
		httpErr(w, 502, err)
		return
	}
	values := map[string]map[string]bool{}
	for _, m := range series {
		for k, val := range m {
			if k == "__name__" || k == "job" || k == "instance" || strings.HasPrefix(k, "flotila_") {
				continue
			}
			if values[k] == nil {
				values[k] = map[string]bool{}
			}
			if len(values[k]) < metricLabelValuesMax {
				values[k][val] = true
			}
		}
	}
	type label struct {
		Name   string   `json:"name"`
		Values []string `json:"values"`
	}
	out := []label{}
	for k, vs := range values {
		l := label{Name: k, Values: []string{}}
		for v := range vs {
			l.Values = append(l.Values, v)
		}
		sort.Strings(l.Values)
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, map[string]any{"metric": metric, "series": len(series), "labels": out})
}

// metricQueryFrom reads a query from the URL: metric, func, quantile,
// window_seconds, service, by and label=name=value (repeated).
func metricQueryFrom(v url.Values) (*app.MetricQuery, error) {
	q := &app.MetricQuery{Metric: v.Get("metric"), Func: v.Get("func"), Service: v.Get("service"), By: v.Get("by")}
	if x := v.Get("quantile"); x != "" {
		f, err := strconv.ParseFloat(x, 64)
		if err != nil {
			return nil, errors.New("quantile: a number, e.g. 0.95")
		}
		q.Quantile = f
	}
	if x := v.Get("window_seconds"); x != "" {
		n, err := strconv.Atoi(x)
		if err != nil {
			return nil, errors.New("window_seconds: a number")
		}
		q.Window = n
	}
	for _, l := range v["label"] {
		k, val, ok := strings.Cut(l, "=")
		if !ok {
			return nil, fmt.Errorf("label %q: name=value", l)
		}
		if q.Labels == nil {
			q.Labels = map[string]string{}
		}
		q.Labels[k] = val
	}
	return q, q.Validate()
}

// validMetricQuery also checks that the service is one with metrics.
func validMetricQuery(a *app.App, q *app.MetricQuery) error {
	if err := q.Validate(); err != nil {
		return err
	}
	if q.Service != "" && !slices.ContainsFunc(a.Services, func(sv app.Service) bool { return sv.Name == q.Service }) {
		return fmt.Errorf("service %q: the app has no such service", q.Service)
	}
	return nil
}

// metricChartSpec is a query as a history chart: a series per value of
// its "by" label, or one named after the metric.
func metricChartSpec(a *app.App, key, title, unit string, q *app.MetricQuery, win time.Duration) chartSpec {
	cq := query{promQL: q.PromQL(a.ID, win), name: q.Metric}
	if q.By != "" {
		cq = query{promQL: cq.promQL, label: q.By}
	}
	return chartSpec{key: key, title: title, unit: unit, queries: []query{cq}}
}

// appMetricQuery: GET /api/apps/{name}/metrics/custom/query?range=1h&
// metric=…&func=…, one chart of the app's own series (unsaved).
func (s *Server) appMetricQuery(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	q, err := metricQueryFrom(r.URL.Query())
	if err == nil {
		err = validMetricQuery(a, q)
	}
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	unit := r.URL.Query().Get("unit")
	if !slices.Contains(metricUnits, unit) {
		httpErr(w, 422, fmt.Errorf("unit: one of %s or none", strings.Join(metricUnits[1:], ", ")))
		return
	}
	s.runHistory(w, r, func(_, win time.Duration) []chartSpec {
		return []chartSpec{metricChartSpec(a, "query", q.Describe(), unit, q, win)}
	})
}

// metricUnits are the units a chart may show its values in ("" = a plain
// number); the history charts' units.
var metricUnits = []string{"", "percent", "bytes", "bytes_per_second", "per_second", "seconds", "count"}

// appMetricCharts: GET /api/apps/{name}/metrics/custom?range=1h, the saved
// charts and their data (keys are the charts' IDs).
func (s *Server) appMetricCharts(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	saved, err := s.store.MetricCharts(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if len(saved) == 0 {
		_, rng, step, _, ok := historyWindow(r)
		if !ok {
			httpErr(w, 422, errors.New("range must be one of 1h, 6h, 24h, 7d, 15d"))
			return
		}
		end := time.Now().Truncate(time.Second)
		writeJSON(w, map[string]any{"saved": saved, "range": r.URL.Query().Get("range"), "start": end.Add(-rng).Unix(), "end": end.Unix(),
			"step": int(step.Seconds()), "charts": []chart{}})
		return
	}
	h, code, err := s.historyOf(r, func(_, win time.Duration) []chartSpec {
		out := make([]chartSpec, len(saved))
		for i, c := range saved {
			out[i] = metricChartSpec(a, c.ID, c.Title, c.Unit, &c.Query, win)
		}
		return out
	})
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, struct {
		Saved []store.MetricChart `json:"saved"`
		*history
	}{saved, h})
}

// putAppMetricCharts: PUT /api/apps/{name}/metrics/custom/charts
// {"charts": [{id, title, unit, query}]}, replaces the saved charts.
func (s *Server) putAppMetricCharts(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	var body struct {
		Charts []store.MetricChart `json:"charts"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if len(body.Charts) > store.MetricChartsMax {
		httpErr(w, 422, fmt.Errorf("at most %d charts", store.MetricChartsMax))
		return
	}
	now, by := time.Now().UTC(), who(r).Name
	seen := map[string]bool{}
	for i := range body.Charts {
		c := &body.Charts[i]
		c.Title = strings.TrimSpace(c.Title)
		if c.Title == "" {
			c.Title = c.Query.Describe()
		}
		if utf8.RuneCountInString(c.Title) > 80 {
			httpErr(w, 422, fmt.Errorf("chart %d: title: at most 80 characters", i+1))
			return
		}
		if !slices.Contains(metricUnits, c.Unit) {
			httpErr(w, 422, fmt.Errorf("chart %d: unit: one of %s or none", i+1, strings.Join(metricUnits[1:], ", ")))
			return
		}
		if err := validMetricQuery(a, &c.Query); err != nil {
			httpErr(w, 422, fmt.Errorf("chart %d: %w", i+1, err))
			return
		}
		if c.ID == "" || seen[c.ID] || len(c.ID) > 16 || strings.ContainsFunc(c.ID, func(r rune) bool { return !strings.ContainsRune("0123456789abcdef", r) }) {
			b := make([]byte, 4)
			rand.Read(b)
			c.ID = hex.EncodeToString(b)
		}
		seen[c.ID] = true
		c.Saved, c.By = now, by
	}
	if err := s.store.PutMetricCharts(a.ID, body.Charts); err != nil {
		httpErr(w, 500, err)
		return
	}
	if body.Charts == nil {
		body.Charts = []store.MetricChart{}
	}
	writeJSON(w, map[string]any{"saved": body.Charts})
}

// Alert rules of kind metric.

const metricAlertWindow = 5 * time.Minute

// validMetricRule: the rule's app (project, environment and app are
// needed: a rule reads one app's series) and its query.
func (s *Server) validMetricRule(r *store.AlertRule) error {
	if r.Metric == nil {
		return errors.New("metric: the query (metric, func, window_seconds, labels) and the threshold")
	}
	if r.Project == "" || r.Environment == "" || r.App == "" {
		return errors.New("a metric rule reads one app's metrics: set its project, environment and app")
	}
	if math.IsNaN(r.Threshold) || math.IsInf(r.Threshold, 0) {
		return errors.New("threshold: a number")
	}
	a, err := s.store.Get(app.MakeID(r.Project, r.Environment, r.App))
	if err != nil {
		return fmt.Errorf("app %s/%s/%s: %w", r.Project, r.Environment, r.App, err)
	}
	if err := validMetricQuery(a, &r.Metric.MetricQuery); err != nil {
		return fmt.Errorf("metric: %w", err)
	}
	return nil
}

// metricObservations runs the query of each metric rule; a value on the
// rule's side of the threshold is observed (one per series of its "by"
// label). unknown: the rules whose query failed (Prometheus away).
func (s *Server) metricObservations(rules []*store.AlertRule) (out []observation, unknown []string) {
	var todo []*store.AlertRule
	for _, r := range rules {
		if r.Kind == "metric" && !r.Disabled && r.Metric != nil {
			todo = append(todo, r)
		}
	}
	if len(todo) == 0 {
		return nil, nil
	}
	prom, err := s.prometheus()
	if err != nil {
		return nil, []string{"metric/"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, r := range todo {
		id := app.MakeID(r.Project, r.Environment, r.App)
		res, err := promQuery(ctx, prom, r.Metric.PromQL(id, metricAlertWindow))
		if err != nil {
			slog.Debug("alerts: metric query", "rule", r.Name, "err", err)
			unknown = append(unknown, "metric/"+r.Name)
			continue
		}
		for _, x := range res {
			v := x.Value
			if math.IsNaN(v) || (r.Metric.Below && v >= r.Threshold) || (!r.Metric.Below && v < r.Threshold) {
				continue
			}
			target, series := r.Name, ""
			if r.Metric.By != "" {
				series = x.Metric[r.Metric.By]
				target += "/" + series
			}
			rule, val := r, v
			out = append(out, observation{kind: "metric", target: target, rule: r.Name, name: r.Project + "/" + r.App + " metric rule " + r.Name,
				project: r.Project, env: r.Environment, ws: r.App, value: v,
				detail: func(th float64) string { return describeMetricAlert(rule, series, val, th) }})
		}
	}
	return out, unknown
}

// describeMetricAlert says what a metric rule saw.
func describeMetricAlert(r *store.AlertRule, series string, v, th float64) string {
	side := "at or above"
	if r.Metric.Below {
		side = "below"
	}
	d := r.Metric.Describe()
	if series != "" {
		d += " (" + r.Metric.By + "=" + series + ")"
	}
	win := metricAlertWindow
	if r.Metric.Window > 0 {
		win = time.Duration(r.Metric.Window) * time.Second
	}
	return fmt.Sprintf("%s of %s/%s/%s is %s, %s the threshold %s (over %s)", d, r.Project, r.Environment, r.App,
		strconv.FormatFloat(v, 'g', 6, 64), side, strconv.FormatFloat(th, 'g', 6, 64), win)
}
