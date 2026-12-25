package server

import (
	"bufio"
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
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
)

// Central logs: search and live tail over the VictoriaLogs store
// (deploy/jobs/logs.nomad.hcl) that the collectors on every node fill
// (deploy/jobs/log-collector.nomad.hcl). The control plane builds every
// LogsQL query itself from the filters: callers never send LogsQL, so a
// project-limited user only ever reads lines of their projects, and only
// admins read the platform's own jobs (namespace flotila-system).

// LogsService is the Nomad service of the store.
const LogsService = "flotila-logs"

// LogsAddr (host:port, FLOTILA_LOGS) is a VictoriaLogs to use instead of
// the one found as the Nomad service.
var LogsAddr string

func (s *Server) logStore() (string, error) {
	if LogsAddr != "" {
		return LogsAddr, nil
	}
	regs, _, err := s.nomad.Services().Get(LogsService, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	if err != nil {
		return "", err
	}
	if len(regs) == 0 {
		return "", errors.New("central logs are not running (job flotila-logs; CENTRAL_LOGS=false?)")
	}
	return net.JoinHostPort(regs[0].Address, strconv.Itoa(regs[0].Port)), nil
}

var logRanges = map[string]time.Duration{
	"15m": 15 * time.Minute, "1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour,
}

var logLevels = map[string][]string{
	"error": {"error"},
	"warn":  {"warn", "error"},
	"info":  {"info", "warn", "error"},
}

var logFieldRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// logQuote is a LogsQL quoted string.
func logQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20:
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// logFilter turns the request's filters into a LogsQL filter (no time).
//
//	scope=apps (default: apps and databases) | platform (admins) | all (admins)
//	project, environment, app (app or database name), service (task group),
//	level (error | warn | info: that level and worse), q (text, any case),
//	trace (a trace ID: the lines that carry it)
func logFilter(id identity, q url.Values) (string, error) {
	var parts []string
	switch scope := q.Get("scope"); scope {
	case "", "apps":
		parts = append(parts, `namespace:="default"`)
	case "platform", "all":
		if !id.Role.Allows(auth.Admin) {
			return "", errors.New("platform logs are for admins")
		}
		if scope == "platform" {
			parts = append(parts, `namespace:=`+logQuote(render.SystemNamespace))
		} else {
			// Terminal recordings are played back, not searched.
			parts = append(parts, `!namespace:=`+logQuote(recordingNamespace))
		}
	default:
		return "", errors.New("scope: apps, platform or all")
	}
	project := q.Get("project")
	if len(id.Projects) > 0 {
		if project == "" {
			// A limited user sees the projects they have.
			ps := make([]string, len(id.Projects))
			for i, p := range id.Projects {
				ps[i] = logQuote(p)
			}
			parts = append(parts, "project:in("+strings.Join(ps, ",")+")")
		} else if !id.sees(project) {
			return "", fmt.Errorf("project %q is not yours", project)
		}
	}
	for _, f := range []struct{ param, field string }{{"project", "project"}, {"environment", "environment"}, {"app", "app"}, {"service", "group"}} {
		if v := q.Get(f.param); v != "" {
			if !logFieldRe.MatchString(v) {
				return "", fmt.Errorf("%s: not a valid name", f.param)
			}
			parts = append(parts, f.field+":="+logQuote(v))
		}
	}
	if t := strings.ToLower(q.Get("trace")); t != "" {
		if !traceIDRe.MatchString(t) {
			return "", errors.New("trace: 32 hex digits")
		}
		parts = append(parts, "trace_id:="+logQuote(t))
	}
	if lv := q.Get("level"); lv != "" {
		ls, ok := logLevels[lv]
		if !ok {
			return "", errors.New("level: error, warn or info")
		}
		qs := make([]string, len(ls))
		for i, l := range ls {
			qs[i] = logQuote(l)
		}
		parts = append(parts, "level:in("+strings.Join(qs, ",")+")")
	}
	if text := strings.TrimSpace(q.Get("q")); text != "" {
		if len(text) > 200 {
			return "", errors.New("q: at most 200 characters")
		}
		parts = append(parts, "i("+logQuote(text)+")")
	}
	if len(parts) == 0 {
		return "*", nil
	}
	return strings.Join(parts, " "), nil
}

type logEntry struct {
	Time        string `json:"time"`
	Message     string `json:"message"`
	Level       string `json:"level,omitempty"`
	Stream      string `json:"stream,omitempty"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	App         string `json:"app,omitempty"`
	Service     string `json:"service,omitempty"`
	Task        string `json:"task,omitempty"`
	Job         string `json:"job,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	Alloc       string `json:"alloc,omitempty"`
	Node        string `json:"node,omitempty"`
	TraceID     string `json:"trace_id,omitempty"`
}

func toEntry(m map[string]string) logEntry {
	return logEntry{Time: m["_time"], Message: m["_msg"], Level: m["level"], Stream: m["stream"], Project: m["project"],
		Environment: m["environment"], App: m["app"], Service: m["group"], Task: m["task"], Job: m["job"],
		Namespace: m["namespace"], Alloc: m["alloc"], Node: m["node"], TraceID: m["trace_id"]}
}

const logFields = "_time, _msg, level, stream, project, environment, app, group, task, job, namespace, alloc, node, trace_id"

// logWindow is the LogsQL of a search page: newest first ending at now or
// before=<time> (exclusive), or with after=<time> the lines from it
// (inclusive) on, oldest first: the newer half of a line's context. asc
// says the store answers oldest first (searchLogs turns it round).
func logWindow(filter string, q url.Values, now time.Time) (lq string, asc bool, limit int, err error) {
	rng := q.Get("range")
	if rng == "" {
		rng = "1h"
	}
	d, ok := logRanges[rng]
	if !ok {
		return "", false, 0, errors.New("range: 15m, 1h, 6h, 24h or 7d")
	}
	limit = 200
	if l := q.Get("limit"); l != "" {
		if limit, err = strconv.Atoi(l); err != nil || limit < 1 || limit > 1000 {
			return "", false, 0, errors.New("limit: 1 to 1000")
		}
	}
	at := func(name string) (time.Time, error) {
		t, err := time.Parse(time.RFC3339Nano, q.Get(name))
		if err != nil {
			return t, fmt.Errorf("%s: an RFC 3339 time", name)
		}
		return t, nil
	}
	start, end := now.Add(-d), now
	switch {
	case q.Get("before") != "" && q.Get("after") != "":
		return "", false, 0, errors.New("before and after: one of them")
	case q.Get("before") != "":
		if end, err = at("before"); err != nil {
			return "", false, 0, err
		}
		start = end.Add(-d)
	case q.Get("after") != "":
		if start, err = at("after"); err != nil {
			return "", false, 0, err
		}
		end, asc = start.Add(d), true
	}
	order := "desc"
	if asc {
		order = "asc"
	}
	// _time:[start, end) with the end exclusive: "before" pages on, and
	// "after" includes the line at its time.
	lq = fmt.Sprintf("%s _time:[%s, %s) | sort by (_time %s) | limit %d | fields %s", filter,
		start.UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano), order, limit, logFields)
	return lq, asc, limit, nil
}

// searchLogs: GET /api/logs?range=1h&limit=200&... (filters: logFilter),
// newest first; with before=<RFC 3339 time> the page before it, with
// after=<time> the page from it on (still answered newest first).
func (s *Server) searchLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filter, err := logFilter(who(r), q)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	lq, asc, limit, err := logWindow(filter, q, time.Now())
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	addr, err := s.logStore()
	if err != nil {
		httpErr(w, 503, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", "http://"+addr+"/select/logsql/query", strings.NewReader(url.Values{"query": {lq}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		httpErr(w, 502, fmt.Errorf("log store: %s", readSome(resp)))
		return
	}
	out := []logEntry{}
	lm := s.newLogMasker() // apps' secret values (masksecrets.go)
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	read := 0 // lines the store sent (some may be dropped: logMasker.entry)
	for sc.Scan() {
		var m map[string]string
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			read++
			if e := toEntry(m); lm.entry(&e, q.Get("q")) {
				out = append(out, e)
			}
		}
	}
	if asc {
		slices.Reverse(out)
	}
	writeJSON(w, map[string]any{"entries": out, "query": lq, "more": read == limit})
}

// tailLogs: GET /api/logs/tail?... (filters: logFilter), new lines as
// NDJSON (one logEntry a line) until the client goes away. The store sends
// lines a few seconds late (it waits for late arrivals).
func (s *Server) tailLogs(w http.ResponseWriter, r *http.Request) {
	filter, err := logFilter(who(r), r.URL.Query())
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	addr, err := s.logStore()
	if err != nil {
		httpErr(w, 503, err)
		return
	}
	lq := filter + " | fields " + logFields
	req, _ := http.NewRequestWithContext(r.Context(), "POST", "http://"+addr+"/select/logsql/tail", strings.NewReader(url.Values{"query": {lq}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		httpErr(w, 502, fmt.Errorf("log store: %s", readSome(resp)))
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}
	enc := json.NewEncoder(w)
	lm := s.newLogMasker()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var m map[string]string
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		e := toEntry(m)
		if !lm.entry(&e, r.URL.Query().Get("q")) {
			continue
		}
		if enc.Encode(e) != nil {
			return
		}
		if fl != nil {
			fl.Flush()
		}
	}
}

func readSome(resp *http.Response) string {
	b := make([]byte, 300)
	n, _ := resp.Body.Read(b)
	return strings.TrimSpace(string(b[:n]))
}

// logsStatus: GET /api/logs/status, whether the store runs (for the UI).
func (s *Server) logsStatus(w http.ResponseWriter, _ *http.Request) {
	_, err := s.logStore()
	st := map[string]any{"available": err == nil}
	if err != nil {
		st["reason"] = err.Error()
	}
	writeJSON(w, st)
}
