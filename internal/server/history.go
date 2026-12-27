package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

// Metrics history: range queries against the Prometheus of the autoscaler
// job (deploy/jobs/autoscaler.nomad.hcl), which scrapes the Nomad agents
// (per node and per allocation) and the edge (requests, latency, status
// codes and bytes per host). The control plane builds every query itself:
// callers pick a chart and a time range, never PromQL, so project scoping
// holds (a query only ever names the app or database in the URL).

// historyRanges are the time ranges the UI offers. A chart has about 240
// points whatever the range.
var historyRanges = map[string]time.Duration{
	"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "15d": 15 * 24 * time.Hour,
}

const historyPoints = 240

// chart is one chart: a series per service, node or kind of value.
type chart struct {
	Key    string   `json:"key"`
	Title  string   `json:"title"`
	Unit   string   `json:"unit"` // percent, bytes, bytes_per_second, per_second, seconds, count
	Series []series `json:"series"`
	Error  string   `json:"error,omitempty"`
}

type series struct {
	Name   string       `json:"name"`
	Points [][2]float64 `json:"points"` // [unix seconds, value]
}

type history struct {
	Range  string  `json:"range"`
	Start  int64   `json:"start"`
	End    int64   `json:"end"`
	Step   int     `json:"step"` // seconds
	Charts []chart `json:"charts"`
}

// query is one PromQL query of a chart; label names the series by the
// value of that label, or name names its only series.
type query struct {
	promQL string
	label  string
	name   string
}

type chartSpec struct {
	key, title, unit string
	queries          []query
}

// historyWindow parses ?range= and returns the range, step and the window
// for rate() and friends (at least a minute: four scrapes).
func historyWindow(r *http.Request) (name string, rng, step, win time.Duration, ok bool) {
	name = r.URL.Query().Get("range")
	if name == "" {
		name = "1h"
	}
	rng, ok = historyRanges[name]
	if !ok {
		return "", 0, 0, 0, false
	}
	step = max(15*time.Second, (rng / historyPoints).Round(time.Second))
	win = max(step, time.Minute)
	return name, rng, step, win, true
}

func promDur(d time.Duration) string { return strconv.Itoa(int(d.Seconds())) + "s" }

// allocSel selects the allocation metrics of a job (and task: the main one).
func allocSel(job, task string) string {
	return fmt.Sprintf(`namespace="default",job=%s,task=%s`, strconv.Quote(job), strconv.Quote(task))
}

// workloadCharts are the charts of an app or database from the Nomad
// client metrics: one series per task group (service).
func workloadCharts(job, task string, step time.Duration) []chartSpec {
	sel := allocSel(job, task)
	by := "task_group"
	return []chartSpec{
		{"cpu", "CPU (of reserved)", "percent", []query{{promQL: fmt.Sprintf(
			`100 * sum by (%[1]s) (nomad_client_allocs_cpu_total_ticks{%[2]s}) / sum by (%[1]s) (nomad_client_allocs_cpu_allocated{%[2]s})`, by, sel), label: by}}},
		{"memory", "Memory", "bytes", []query{{promQL: fmt.Sprintf(
			`sum by (%s) (nomad_client_allocs_memory_usage{%s})`, by, sel), label: by}}},
		{"instances", "Running instances", "count", []query{{promQL: fmt.Sprintf(
			`count by (%s) (nomad_client_allocs_memory_usage{%s})`, by, sel), label: by}}},
		// Restarts in each step. Nomad keeps the counter per allocation; a
		// new allocation's first restarts count in full.
		{"restarts", "Restarts", "count", []query{{promQL: fmt.Sprintf(
			`sum by (%[1]s) (clamp_min(nomad_client_allocs_restart{%[2]s} - nomad_client_allocs_restart{%[2]s} offset %[3]s, 0) or nomad_client_allocs_restart{%[2]s})`,
			by, sel, promDur(step)), label: by}}},
	}
}

// hostRegex matches a service's domains in the edge metrics (host label).
func hostRegex(domains []string) string {
	hosts := make([]string, len(domains))
	for i, d := range domains {
		hosts[i] = regexp.QuoteMeta(strings.ToLower(d))
	}
	return strconv.Quote(strings.Join(hosts, "|"))
}

// edgeCharts are the charts of an app's web services from the edge:
// Caddy counts each request once under its top-level "subroute" handler.
func edgeCharts(a *app.App, win time.Duration) []chartSpec {
	var rps, errs, lat, out, in []query
	w := promDur(win)
	for _, sv := range a.Services {
		if len(sv.Domains) == 0 {
			continue
		}
		h := `handler="subroute",host=~` + hostRegex(sv.Domains)
		rps = append(rps, query{promQL: fmt.Sprintf(`sum(rate(caddy_http_requests_total{%s}[%s]))`, h, w), name: sv.Name})
		errs = append(errs, query{promQL: fmt.Sprintf(`sum(rate(caddy_http_request_duration_seconds_count{%s,code=~"5.."}[%s])) or (sum(rate(caddy_http_requests_total{%s}[%s])) * 0)`, h, w, h, w), name: sv.Name})
		lat = append(lat, query{promQL: fmt.Sprintf(`histogram_quantile(0.95, sum by (le) (rate(caddy_http_request_duration_seconds_bucket{%s}[%s])))`, h, w), name: sv.Name})
		out = append(out, query{promQL: fmt.Sprintf(`sum(rate(caddy_http_response_size_bytes_sum{%s}[%s]))`, h, w), name: sv.Name})
		in = append(in, query{promQL: fmt.Sprintf(`sum(rate(caddy_http_request_size_bytes_sum{%s}[%s]))`, h, w), name: sv.Name})
	}
	if len(rps) == 0 {
		return nil
	}
	return []chartSpec{
		{"requests", "Requests", "per_second", rps},
		{"errors", "Server errors (5xx)", "per_second", errs},
		{"latency", "Latency (p95)", "seconds", lat},
		{"traffic_out", "Traffic out", "bytes_per_second", out},
		{"traffic_in", "Traffic in", "bytes_per_second", in},
	}
}

// clusterCharts are the per-node charts (Nomad client host metrics) and the
// edge totals. Nomad keeps a gauge's old series for a while when a node's
// status label changes, so values are taken per host and cpu with max.
func clusterCharts(win time.Duration) []chartSpec {
	w := promDur(win)
	return []chartSpec{
		{"node_cpu", "CPU", "percent", []query{{promQL: `avg by (host) (max by (host, cpu) (nomad_client_host_cpu_total_percent))`, label: "host"}}},
		{"node_memory", "Memory", "percent", []query{{promQL: `100 * max by (host) (nomad_client_host_memory_used) / max by (host) (nomad_client_host_memory_total)`, label: "host"}}},
		{"node_disk", "Disk", "percent", []query{{promQL: `max by (host) (nomad_client_host_disk_used_percent)`, label: "host"}}},
		{"edge_requests", "Edge requests", "per_second", []query{
			{promQL: fmt.Sprintf(`sum(rate(caddy_http_requests_total{handler="subroute"}[%s]))`, w), name: "all"},
			{promQL: fmt.Sprintf(`sum(rate(caddy_http_request_duration_seconds_count{handler="subroute",code=~"5.."}[%s]))`, w), name: "5xx"},
		}},
		{"edge_traffic", "Edge traffic", "bytes_per_second", []query{
			{promQL: fmt.Sprintf(`sum(rate(caddy_http_response_size_bytes_sum{handler="subroute"}[%s]))`, w), name: "out"},
			{promQL: fmt.Sprintf(`sum(rate(caddy_http_request_size_bytes_sum{handler="subroute"}[%s]))`, w), name: "in"},
		}},
	}
}

// runHistory runs every query of the charts over the range, in parallel.
// A failing query marks its chart; Prometheus being away is a 503.
func (s *Server) runHistory(w http.ResponseWriter, r *http.Request, specs func(step, win time.Duration) []chartSpec) {
	h, code, err := s.historyOf(r, specs)
	if err != nil {
		httpErr(w, code, err)
		return
	}
	writeJSON(w, h)
}

// historyOf runs the charts' queries; an error comes with its status.
func (s *Server) historyOf(r *http.Request, specs func(step, win time.Duration) []chartSpec) (*history, int, error) {
	name, rng, step, win, ok := historyWindow(r)
	if !ok {
		return nil, 422, fmt.Errorf("range must be one of 1h, 6h, 24h, 7d, 15d")
	}
	prom, err := s.prometheus()
	if err != nil {
		return nil, 503, fmt.Errorf("metrics history needs the Prometheus of app autoscaling: %w", err)
	}
	end := time.Now().Truncate(time.Second)
	start := end.Add(-rng)
	cs := specs(step, win)
	out := history{Range: name, Start: start.Unix(), End: end.Unix(), Step: int(step.Seconds()), Charts: make([]chart, len(cs))}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i, c := range cs {
		out.Charts[i] = chart{Key: c.key, Title: c.title, Unit: c.unit, Series: []series{}}
		for _, q := range c.queries {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, err := promRange(ctx, prom, q.promQL, start, end, step)
				mu.Lock()
				defer mu.Unlock()
				ch := &out.Charts[i]
				if err != nil {
					ch.Error = err.Error()
					return
				}
				for _, m := range res {
					n := q.name
					if q.label != "" {
						n = m.Metric[q.label]
					}
					ch.Series = append(ch.Series, series{Name: n, Points: m.Points})
				}
			}()
		}
	}
	wg.Wait()
	for i := range out.Charts {
		sort.Slice(out.Charts[i].Series, func(a, b int) bool { return out.Charts[i].Series[a].Name < out.Charts[i].Series[b].Name })
	}
	return &out, 0, nil
}

// appHistory: GET /api/apps/{name}/metrics/history?range=1h.
func (s *Server) appHistory(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	s.runHistory(w, r, func(step, win time.Duration) []chartSpec {
		return append(workloadCharts(a.ID, "app", step), edgeCharts(a, win)...)
	})
}

// dbHistory: GET /api/addons/{name}/metrics/history?range=1h.
func (s *Server) dbHistory(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDB(w, r.PathValue("name"))
	if !ok {
		return
	}
	s.runHistory(w, r, func(step, _ time.Duration) []chartSpec {
		cs := workloadCharts(d.ID, d.Kind, step)
		return []chartSpec{cs[0], cs[1], cs[3]} // one instance: no instances chart
	})
}

// clusterHistory: GET /api/cluster/metrics?range=1h.
func (s *Server) clusterHistory(w http.ResponseWriter, r *http.Request) {
	s.runHistory(w, r, func(_, win time.Duration) []chartSpec { return clusterCharts(win) })
}

type promSeries struct {
	Metric map[string]string
	Points [][2]float64
}

// promRange runs a range query and returns its matrix. NaN points (a
// quantile without requests) are left out.
func promRange(ctx context.Context, addr, q string, start, end time.Time, step time.Duration) ([]promSeries, error) {
	v := url.Values{"query": {q}, "start": {strconv.FormatInt(start.Unix(), 10)}, "end": {strconv.FormatInt(end.Unix(), 10)},
		"step": {strconv.Itoa(int(step.Seconds()))}}
	req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/api/v1/query_range?"+v.Encode(), nil)
	resp, err := promHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Values [][2]any          `json:"values"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	if r.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s", r.Error)
	}
	out := make([]promSeries, 0, len(r.Data.Result))
	for _, x := range r.Data.Result {
		ps := promSeries{Metric: x.Metric, Points: make([][2]float64, 0, len(x.Values))}
		for _, p := range x.Values {
			t, _ := p[0].(float64)
			sv, _ := p[1].(string)
			f, err := strconv.ParseFloat(sv, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				continue
			}
			ps.Points = append(ps.Points, [2]float64{t, f})
		}
		out = append(out, ps)
	}
	return out, nil
}
