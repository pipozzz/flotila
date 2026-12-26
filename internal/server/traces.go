package server

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
)

// Tracing: apps send OpenTelemetry spans to the collector on their node
// (deploy/jobs/trace-collector.nomad.hcl; deployApp sets the OTEL_* env
// while it runs), the collector to VictoriaTraces
// (deploy/jobs/traces.nomad.hcl). Spans are rows with fields (name,
// trace_id, span_id, parent_span_id, duration in ns, status_code,
// resource_attr:*, span_attr:*) searched with LogsQL. As with logs, the
// control plane builds every query from the filters, and a project-limited
// user reads only spans whose flotila.project resource attribute is one of
// theirs. That attribute comes from the env flotila gives the app: an app
// can send spans claiming another project (it cannot read any).

// TracesService is the Nomad service of the store.
const TracesService = "flotila-traces"

// TraceCollectorJob runs the collectors; while it exists deploys add the
// OTEL_* env to every service.
const TraceCollectorJob = "flotila-trace-collector"

// TracesAddr (host:port, FLOTILA_TRACES) is a VictoriaTraces to use
// instead of the one found as the Nomad service.
var TracesAddr string

func (s *Server) traceStore() (string, error) {
	if TracesAddr != "" {
		return TracesAddr, nil
	}
	regs, _, err := s.nomad.Services().Get(TracesService, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	if err != nil {
		return "", err
	}
	if len(regs) == 0 {
		return "", errors.New("tracing is not running (job flotila-traces; install it on the Components page)")
	}
	return net.JoinHostPort(regs[0].Address, strconv.Itoa(regs[0].Port)), nil
}

// tracingOn: the trace collector job exists and is not stopped, so a
// deploy gives the services the OTEL_* env.
func (s *Server) tracingOn() bool {
	job, _, err := s.nomad.Jobs().Info(TraceCollectorJob, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	return err == nil && job != nil && (job.Stop == nil || !*job.Stop)
}

const (
	fProject     = `"resource_attr:flotila.project"`
	fEnvironment = `"resource_attr:flotila.environment"`
	fApp         = `"resource_attr:flotila.app"`
	fService     = `"resource_attr:flotila.service"`
	fServiceName = `"resource_attr:service.name"`
)

var traceIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

// traceScope: the spans the caller may read (limited users: their
// projects; the control plane's own spans only for admins, cptraces.go),
// as a LogsQL filter ("" = all).
func traceScope(id identity) string {
	if len(id.Projects) == 0 {
		if cpTraceAdmin(id) {
			return ""
		}
		return "-" + fComponent + ":=" + logQuote(cpComponent)
	}
	ps := make([]string, len(id.Projects))
	for i, p := range id.Projects {
		ps[i] = logQuote(p)
	}
	return fProject + ":in(" + strings.Join(ps, ",") + ")"
}

// traceFilter turns the request's filters into a LogsQL filter over spans
// (the caller's scope included, no time):
//
//	project, environment, app, service (flotila's resource attributes),
//	name (span name, words, any case), errors=true (spans with status
//	error), min_ms (spans at least this long), control_plane=true (the
//	control plane's own spans instead of the apps', admins only)
func traceFilter(id identity, q url.Values) (string, error) {
	parts := []string{"trace_id:*"}
	if sc := traceScope(id); sc != "" {
		parts = append(parts, sc)
	}
	if p := q.Get("project"); p != "" && len(id.Projects) > 0 && !id.sees(p) {
		return "", fmt.Errorf("project %q is not yours", p)
	}
	for _, f := range []struct{ param, field string }{{"project", fProject}, {"environment", fEnvironment}, {"app", fApp}, {"service", fService}} {
		if v := q.Get(f.param); v != "" {
			if !logFieldRe.MatchString(v) {
				return "", fmt.Errorf("%s: not a valid name", f.param)
			}
			parts = append(parts, f.field+":="+logQuote(v))
		}
	}
	if text := strings.TrimSpace(q.Get("name")); text != "" {
		if len(text) > 200 {
			return "", errors.New("name: at most 200 characters")
		}
		parts = append(parts, "name:i("+logQuote(text)+")")
	}
	switch q.Get("control_plane") {
	case "", "false":
		// The apps' traces: the control plane's own (sampled API requests and
		// loop runs) only when asked for.
		if cpTraceAdmin(id) {
			parts = append(parts, "-"+fComponent+":="+logQuote(cpComponent))
		}
	case "true":
		if !cpTraceAdmin(id) {
			return "", errors.New("control_plane: the control plane's traces are for admins")
		}
		parts = append(parts, fComponent+":="+logQuote(cpComponent))
	default:
		return "", errors.New("control_plane: true or false")
	}
	switch q.Get("errors") {
	case "", "false":
	case "true":
		parts = append(parts, "status_code:=2")
	default:
		return "", errors.New("errors: true or false")
	}
	if v := q.Get("min_ms"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil || ms < 0 || ms > 86_400_000 {
			return "", errors.New("min_ms: milliseconds, 0 to 86400000")
		}
		parts = append(parts, "duration:>="+strconv.FormatInt(int64(ms)*1e6, 10))
	}
	return strings.Join(parts, " "), nil
}

// traceQuery runs a LogsQL query on the store and decodes its rows.
func (s *Server) traceQuery(ctx context.Context, lq string) ([]map[string]string, error) {
	addr, err := s.traceStore()
	if err != nil {
		return nil, errUnavailable{err}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/select/logsql/query", strings.NewReader(url.Values{"query": {lq}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("trace store: %s", readSome(resp))
	}
	var out []map[string]string
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		var m map[string]string
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			out = append(out, m)
		}
	}
	return out, sc.Err()
}

type errUnavailable struct{ error }

func traceErr(w http.ResponseWriter, err error) {
	var u errUnavailable
	if errors.As(err, &u) {
		httpErr(w, 503, u.error)
		return
	}
	httpErr(w, 502, err)
}

type traceSummary struct {
	TraceID string `json:"trace_id"`
	Start   string `json:"start"`
	// DurationMS: from the first span's start to the last span's end.
	DurationMS float64 `json:"duration_ms"`
	Spans      int     `json:"spans"`
	Errors     int     `json:"errors"`
	Services   int     `json:"services"`
	// Root: the span without a parent (or the first one the caller sees).
	Root        string `json:"root"`
	RootService string `json:"root_service,omitempty"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	App         string `json:"app,omitempty"`
}

func nanoTime(s string) (time.Time, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}, false
	}
	return time.Unix(0, n), true
}

// searchTraces: GET /api/traces?range=1h&limit=50&... (filters:
// traceFilter), the traces with a matching span, newest first; or with
// before=<RFC 3339 time> the page before it. Each summary covers the whole
// trace (the spans the caller sees).
func (s *Server) searchTraces(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter, err := traceFilter(who(r), q)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	rng := cmp.Or(q.Get("range"), "1h")
	d, ok := logRanges[rng]
	if !ok {
		httpErr(w, 422, errors.New("range: 15m, 1h, 6h, 24h or 7d"))
		return
	}
	end := time.Now()
	if b := q.Get("before"); b != "" {
		t, err := time.Parse(time.RFC3339Nano, b)
		if err != nil {
			httpErr(w, 422, errors.New("before: an RFC 3339 time"))
			return
		}
		end = t
	}
	limit := 50
	if l := q.Get("limit"); l != "" {
		if limit, err = strconv.Atoi(l); err != nil || limit < 1 || limit > 200 {
			httpErr(w, 422, errors.New("limit: 1 to 200"))
			return
		}
	}
	start := end.Add(-d)
	tr := fmt.Sprintf("_time:[%s, %s)", start.UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano))
	// The whole traces may run past the window's end: their spans are read
	// up to a few minutes later.
	wide := fmt.Sprintf("_time:[%s, %s)", start.UTC().Format(time.RFC3339Nano), end.Add(5*time.Minute).UTC().Format(time.RFC3339Nano))
	scope := cmp.Or(traceScope(who(r)), "trace_id:*")
	lq := fmt.Sprintf(`%s %s trace_id:in(%s %s | stats by (trace_id) min(start_time_unix_nano) s | sort by (s desc) | limit %d | fields trace_id)`+
		` | stats by (trace_id) min(start_time_unix_nano) start, max(end_time_unix_nano) end, count() spans, count() if (status_code:=2) errors,`+
		` count_uniq(%s) services, row_min(start_time_unix_nano, name, %s, %s, %s, %s) if (parent_span_id:="") root,`+
		` row_min(start_time_unix_nano, name, %s, %s, %s, %s) first | sort by (start desc)`,
		scope, wide, filter, tr, limit, fServiceName,
		fServiceName, fProject, fEnvironment, fApp, fServiceName, fProject, fEnvironment, fApp)
	rows, err := s.traceQuery(r.Context(), lq)
	if err != nil {
		traceErr(w, err)
		return
	}
	out := []traceSummary{}
	for _, m := range rows {
		if !traceIDRe.MatchString(m["trace_id"]) {
			continue
		}
		t := traceSummary{TraceID: m["trace_id"]}
		st, ok1 := nanoTime(m["start"])
		en, ok2 := nanoTime(m["end"])
		if ok1 {
			t.Start = st.UTC().Format(time.RFC3339Nano)
		}
		if ok1 && ok2 {
			t.DurationMS = float64(en.Sub(st).Microseconds()) / 1000
		}
		t.Spans, _ = strconv.Atoi(m["spans"])
		t.Errors, _ = strconv.Atoi(m["errors"])
		t.Services, _ = strconv.Atoi(m["services"])
		var root map[string]string
		if json.Unmarshal([]byte(m["root"]), &root) != nil || root["name"] == "" {
			_ = json.Unmarshal([]byte(m["first"]), &root)
		}
		t.Root, t.RootService = root["name"], root["resource_attr:service.name"]
		t.Project, t.Environment, t.App = root["resource_attr:flotila.project"], root["resource_attr:flotila.environment"], root["resource_attr:flotila.app"]
		out = append(out, t)
	}
	writeJSON(w, map[string]any{"traces": out, "more": len(out) == limit})
}

type span struct {
	SpanID     string            `json:"span_id"`
	ParentID   string            `json:"parent_id,omitempty"`
	Name       string            `json:"name"`
	Service    string            `json:"service,omitempty"`
	Kind       string            `json:"kind,omitempty"`
	Start      string            `json:"start"`
	OffsetMS   float64           `json:"offset_ms"` // from the trace's first span
	DurationMS float64           `json:"duration_ms"`
	Error      bool              `json:"error,omitempty"`
	Status     string            `json:"status_message,omitempty"`
	Project    string            `json:"project,omitempty"`
	App        string            `json:"app,omitempty"`
	Attributes map[string]string `json:"attributes,omitempty"`
	Resource   map[string]string `json:"resource,omitempty"`
	start      time.Time
}

var spanKinds = map[string]string{"1": "internal", "2": "server", "3": "client", "4": "producer", "5": "consumer"}

// getTrace: GET /api/traces/{id}?start=<RFC 3339>, the spans of one trace
// the caller sees, in start order. start (the summary's) narrows the
// search to the hours around it; without it the last 7 days are read.
func (s *Server) getTrace(w http.ResponseWriter, r *http.Request) {
	tid := strings.ToLower(r.PathValue("id"))
	if !traceIDRe.MatchString(tid) {
		httpErr(w, 422, errors.New("a trace ID is 32 hex digits"))
		return
	}
	from, to := time.Now().Add(-7*24*time.Hour), time.Now().Add(time.Minute)
	if v := r.URL.Query().Get("start"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			httpErr(w, 422, errors.New("start: an RFC 3339 time"))
			return
		}
		from, to = t.Add(-time.Hour), t.Add(3*time.Hour)
	}
	lq := fmt.Sprintf("trace_id:=%s %s _time:[%s, %s) | sort by (start_time_unix_nano) | limit 5000", logQuote(tid),
		traceScope(who(r)), from.UTC().Format(time.RFC3339Nano), to.UTC().Format(time.RFC3339Nano))
	rows, err := s.traceQuery(r.Context(), lq)
	if err != nil {
		traceErr(w, err)
		return
	}
	if len(rows) == 0 {
		httpErr(w, 404, errors.New("no such trace (or none of its spans are yours)"))
		return
	}
	spans := make([]span, 0, len(rows))
	for _, m := range rows {
		sp := span{SpanID: m["span_id"], ParentID: m["parent_span_id"], Name: m["name"], Kind: spanKinds[m["kind"]],
			Error: m["status_code"] == "2", Status: m["status_message"],
			Service: m["resource_attr:service.name"], Project: m["resource_attr:flotila.project"], App: m["resource_attr:flotila.app"]}
		st, _ := nanoTime(m["start_time_unix_nano"])
		sp.start, sp.Start = st, st.UTC().Format(time.RFC3339Nano)
		if d, err := strconv.ParseInt(m["duration"], 10, 64); err == nil {
			sp.DurationMS = float64(d/1000) / 1000
		}
		for k, v := range m {
			if a, ok := strings.CutPrefix(k, "span_attr:"); ok {
				if sp.Attributes == nil {
					sp.Attributes = map[string]string{}
				}
				sp.Attributes[a] = v
			} else if a, ok := strings.CutPrefix(k, "resource_attr:"); ok {
				if sp.Resource == nil {
					sp.Resource = map[string]string{}
				}
				sp.Resource[a] = v
			} else if strings.HasPrefix(k, "event") || strings.HasPrefix(k, "link") {
				if sp.Attributes == nil {
					sp.Attributes = map[string]string{}
				}
				sp.Attributes[k] = v
			}
		}
		spans = append(spans, sp)
	}
	slices.SortStableFunc(spans, func(a, b span) int { return a.start.Compare(b.start) })
	first := spans[0].start
	var end time.Time
	for i := range spans {
		spans[i].OffsetMS = float64(spans[i].start.Sub(first).Microseconds()) / 1000
		if e := spans[i].start.Add(time.Duration(spans[i].DurationMS * 1e6)); e.After(end) {
			end = e
		}
	}
	writeJSON(w, map[string]any{"trace_id": tid, "start": first.UTC().Format(time.RFC3339Nano),
		"duration_ms": float64(end.Sub(first).Microseconds()) / 1000, "spans": spans, "truncated": len(rows) == 5000})
}

// tracesStatus: GET /api/traces/status, whether the store and the
// collectors run (for the UI); for admins also the control plane's own
// tracing (on, sampling rate, traces sent and dropped).
func (s *Server) tracesStatus(w http.ResponseWriter, r *http.Request) {
	_, err := s.traceStore()
	st := map[string]any{"available": err == nil, "collector": s.tracingOn()}
	if cpTraceAdmin(who(r)) {
		st["control_plane"] = cpTraceStatus()
	}
	if err != nil {
		st["reason"] = err.Error()
	}
	writeJSON(w, st)
}
