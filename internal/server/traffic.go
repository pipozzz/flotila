package server

// Traffic analytics per app from the edge's access log in central logs
// (GET /api/apps/{name}/traffic, GET /api/projects/{project}/traffic):
// LogsQL stats over the access lines of the app's domains; nothing new
// is stored. The edge writes the access log while ACCESS_LOG is on (or
// CrowdSec runs, which reads the same log).

import (
	"cmp"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
)

// accessLogItem turns on the edge's access log (edge variable).
const accessLogItem = "ACCESS_LOG"

var trafficRanges = map[string]struct{ span, step time.Duration }{
	"1h":  {time.Hour, time.Minute},
	"6h":  {6 * time.Hour, 5 * time.Minute},
	"24h": {24 * time.Hour, 15 * time.Minute},
	"7d":  {7 * 24 * time.Hour, 2 * time.Hour},
}

type trafficTotals struct {
	Requests int64   `json:"requests"`
	Status4x int64   `json:"status_4xx"`
	Status5x int64   `json:"status_5xx"`
	Bytes    int64   `json:"bytes"`
	P50ms    float64 `json:"p50_ms"`
	P95ms    float64 `json:"p95_ms"`
	P99ms    float64 `json:"p99_ms"`
	Bots     int64   `json:"bots"` // requests from user agents that look like bots
}

type trafficPoint struct {
	Time time.Time `json:"time"`
	S2xx int64     `json:"2xx"`
	S3xx int64     `json:"3xx"`
	S4xx int64     `json:"4xx"`
	S5xx int64     `json:"5xx"`
}

type trafficRow struct {
	Key    string `json:"key"`
	Count  int64  `json:"count"`
	Errors int64  `json:"errors,omitempty"` // 5xx
	Bot    bool   `json:"bot,omitempty"`
}

type trafficView struct {
	Range     string         `json:"range"`
	StepS     int            `json:"step_seconds"`
	Domains   []string       `json:"domains"`
	Available bool           `json:"available"`
	Reason    string         `json:"reason,omitempty"` // why not available
	Totals    trafficTotals  `json:"totals"`
	Series    []trafficPoint `json:"series"`
	Status    []trafficRow   `json:"status"`
	Paths     []trafficRow   `json:"paths"`
	Referrers []trafficRow   `json:"referrers"`
	Agents    []trafficRow   `json:"agents"`
	Clients   []trafficRow   `json:"clients,omitempty"` // admins of the project only
	Methods   []trafficRow   `json:"methods"`
	Errors    []string       `json:"errors,omitempty"` // queries that failed
	// RoutePaths: the services' domain + path prefixes (only those
	// requests count on those domains).
	RoutePaths []string    `json:"route_paths,omitempty"`
	routes     []app.Route // what the queries select
}

// trafficHostRe: a LogsQL regexp for the hosts of these domains (a
// wildcard matches one label; any port).
func trafficHostRe(domains []string) string {
	parts := make([]string, 0, len(domains))
	for _, d := range domains {
		d = strings.ToLower(d)
		if rest, ok := strings.CutPrefix(d, "*."); ok {
			parts = append(parts, `[^.]+\.`+regexp.QuoteMeta(rest))
		} else {
			parts = append(parts, regexp.QuoteMeta(d))
		}
	}
	return "^(" + strings.Join(parts, "|") + ")(:[0-9]+)?$"
}

// trafficBase is the LogsQL pipe up to the stats: the edge's access lines
// for these domains over the span, with the fields named.
func trafficBase(span time.Duration, domains []string) string {
	return trafficPipe(span, "request.host:~"+logQuote(trafficHostRe(domains)))
}

func trafficPipe(span time.Duration, filter string) string {
	return fmt.Sprintf(`_time:%ds job:="flotila-edge" "http.log.access" | unpack_json from _msg fields (request.host, request.uri, request.method, request.client_ip, "request.headers.User-Agent", "request.headers.Referer", status, duration, size) | filter %s`,
		int(span.Seconds()), filter)
}

// trafficFilter selects the access lines of these routes: a whole domain,
// or a domain's requests at a service's path (case-insensitive, like the
// edge's path matcher).
func trafficFilter(routes []app.Route) string {
	var whole []string
	for _, r := range routes {
		if r.Path == "" {
			whole = append(whole, r.Domain)
		}
	}
	var parts []string
	if len(whole) > 0 {
		parts = append(parts, "request.host:~"+logQuote(trafficHostRe(whole)))
	}
	for _, r := range routes {
		if r.Path != "" && !slices.Contains(whole, r.Domain) {
			parts = append(parts, "(request.host:~"+logQuote(trafficHostRe([]string{r.Domain}))+
				" request.uri:~"+logQuote("^(?i)"+regexp.QuoteMeta(r.Path)+"([/?]|$)")+")")
		}
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "(" + strings.Join(parts, " or ") + ")"
}

// appDomains: the domains of an app's web services (one service or all).
func appDomains(a *app.App, service string) []string {
	out := []string{}
	for _, sv := range a.Services {
		if service == "" || sv.Name == service {
			out = append(out, sv.Domains...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// appRoutes: the routes of an app's web services (one service or all).
func appRoutes(a *app.App, service string) []app.Route {
	var out []app.Route
	for _, sv := range a.Services {
		if service == "" || sv.Name == service {
			out = append(out, sv.Routes()...)
		}
	}
	return out
}

// getAppTraffic: GET /api/apps/{name}/traffic?range=1h|6h|24h|7d&service=.
func (s *Server) getAppTraffic(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	rg := cmp.Or(r.URL.Query().Get("range"), "24h")
	spec, ok := trafficRanges[rg]
	if !ok {
		httpErr(w, 400, fmt.Errorf("range: one of 1h, 6h, 24h, 7d"))
		return
	}
	service := r.URL.Query().Get("service")
	if service != "" && !slices.ContainsFunc(a.Services, func(sv app.Service) bool { return sv.Name == service }) {
		httpErr(w, 404, fmt.Errorf("no service %q", service))
		return
	}
	v := &trafficView{Range: rg, StepS: int(spec.step.Seconds()), Domains: appDomains(a, service), routes: appRoutes(a, service),
		Series: []trafficPoint{}, Status: []trafficRow{}, Paths: []trafficRow{}, Referrers: []trafficRow{}, Agents: []trafficRow{}, Methods: []trafficRow{}}
	for _, rt := range v.routes {
		if rt.Path != "" {
			v.RoutePaths = append(v.RoutePaths, rt.String())
		}
	}
	if len(v.Domains) == 0 {
		v.Reason = "the app has no domain: only traffic through the edge is counted"
		writeJSON(w, v)
		return
	}
	addr, err := s.logStore()
	if err != nil {
		v.Reason = "central logs are not running: install them on the Components page"
		writeJSON(w, v)
		return
	}
	if !s.accessLogOn() {
		v.Reason = "the edge does not write its access log: turn it on on the Edge page (Access log)"
		writeJSON(w, v)
		return
	}
	v.Available = true
	clients := who(r).roleIn(a.Project).Allows(auth.Admin)
	s.fillTraffic(addr, v, spec.span, spec.step, clients)
	writeJSON(w, v)
}

// accessLogOn: the edge writes access lines (ACCESS_LOG, or CrowdSec).
func (s *Server) accessLogOn() bool {
	items, err := s.store.EdgeVarItems()
	return err == nil && (items[accessLogItem] == "true" || items[crowdsecEdgeItem] != "")
}

// fillTraffic runs the queries in parallel; a failed one is reported in
// Errors and leaves its part empty.
func (s *Server) fillTraffic(addr string, v *trafficView, span, step time.Duration, clients bool) {
	base := trafficPipe(span, trafficFilter(v.routes))
	type part struct {
		name, query string
		use         func([]map[string]string)
	}
	parts := []part{
		{"totals", base + ` | stats count() n, count() if (status:>=400 status:<500) s4, count() if (status:>=500) s5, sum(size) bytes, quantile(0.5, duration) p50, quantile(0.95, duration) p95, quantile(0.99, duration) p99`,
			func(rows []map[string]string) {
				if len(rows) == 0 {
					return
				}
				m := rows[0]
				v.Totals.Requests, v.Totals.Status4x, v.Totals.Status5x, v.Totals.Bytes = num(m["n"]), num(m["s4"]), num(m["s5"]), num(m["bytes"])
				v.Totals.P50ms, v.Totals.P95ms, v.Totals.P99ms = ms(m["p50"]), ms(m["p95"]), ms(m["p99"])
			}},
		{"series", base + fmt.Sprintf(` | stats by (_time:%ds, status) count() n`, int(step.Seconds())),
			func(rows []map[string]string) {
				at := map[time.Time]*trafficPoint{}
				for _, m := range rows {
					t, err := time.Parse(time.RFC3339, m["_time"])
					if err != nil {
						continue
					}
					p := at[t]
					if p == nil {
						p = &trafficPoint{Time: t}
						at[t] = p
					}
					n := num(m["n"])
					switch st := strings.TrimSpace(m["status"]); {
					case st == "":
					case st[0] == '1' || st[0] == '2':
						p.S2xx += n
					case st[0] == '3':
						p.S3xx += n
					case st[0] == '4':
						p.S4xx += n
					case st[0] == '5':
						p.S5xx += n
					}
				}
				v.Series = fillSeries(at, time.Now().UTC().Add(-span), step)
			}},
		{"status", base + ` | stats by (status) count() n | sort by (n desc) | limit 20`,
			func(rows []map[string]string) { v.Status = rowsOf(rows, "status") }},
		{"methods", base + ` | stats by (request.method) count() n | sort by (n desc) | limit 10`,
			func(rows []map[string]string) { v.Methods = rowsOf(rows, "request.method") }},
		{"paths", base + ` | stats by (request.uri) count() n, count() if (status:>=500) e | sort by (n desc) | limit 500`,
			func(rows []map[string]string) { v.Paths = topPaths(rows, 20) }},
		{"referrers", base + ` | stats by ("request.headers.Referer") count() n | sort by (n desc) | limit 200`,
			func(rows []map[string]string) { v.Referrers = topReferrers(rows, v.Domains, 10) }},
		{"agents", base + ` | stats by ("request.headers.User-Agent") count() n | sort by (n desc) | limit 200`,
			func(rows []map[string]string) {
				all := rowsOf(rows, "request.headers.User-Agent")
				for i := range all {
					all[i].Key = headerValue(all[i].Key)
					all[i].Bot = isBot(all[i].Key)
					if all[i].Bot {
						v.Totals.Bots += all[i].Count
					}
				}
				v.Agents = all[:min(len(all), 10)]
			}},
	}
	if clients {
		parts = append(parts, part{"clients", base + ` | stats by (request.client_ip) count() n | sort by (n desc) | limit 10`,
			func(rows []map[string]string) { v.Clients = rowsOf(rows, "request.client_ip") }})
	}
	var wg sync.WaitGroup
	results := make([][]map[string]string, len(parts))
	errs := make([]error, len(parts))
	for i, p := range parts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = logQuery(addr, p.query)
		}()
	}
	wg.Wait()
	for i, p := range parts { // in order: agents add to the totals
		if errs[i] != nil {
			v.Errors = append(v.Errors, p.name+": "+errs[i].Error())
			continue
		}
		p.use(results[i])
	}
	if v.Clients == nil && clients {
		v.Clients = []trafficRow{}
	}
}

func num(s string) int64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) {
		return 0
	}
	return int64(f)
}

// ms: seconds (Caddy's duration) as milliseconds, one decimal.
func ms(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) {
		return 0
	}
	return math.Round(f*10000) / 10
}

func rowsOf(rows []map[string]string, key string) []trafficRow {
	out := make([]trafficRow, 0, len(rows))
	for _, m := range rows {
		out = append(out, trafficRow{Key: m[key], Count: num(m["n"]), Errors: num(m["e"])})
	}
	return out
}

// fillSeries: one point per step from the start, zeros where nothing came.
func fillSeries(at map[time.Time]*trafficPoint, from time.Time, step time.Duration) []trafficPoint {
	out := []trafficPoint{}
	for t := from.Truncate(step); !t.After(time.Now().UTC()); t = t.Add(step) {
		if p, ok := at[t]; ok {
			out = append(out, *p)
		} else {
			out = append(out, trafficPoint{Time: t})
		}
	}
	return out
}

// headerValue: Caddy logs header values as a JSON array (["v"]).
func headerValue(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `["`) && strings.HasSuffix(s, `"]`) {
		if u, err := strconv.Unquote(s[1 : len(s)-1]); err == nil {
			return u
		}
	}
	return s
}

var botRe = regexp.MustCompile(`(?i)bot|crawl|spider|slurp|curl/|wget/|python-|go-http-client|okhttp|java/|headless|scrapy|httpclient|uptime|monitor|facebookexternalhit|preview`)

func isBot(ua string) bool { return ua == "" || botRe.MatchString(ua) }

// idSegmentRe: path segments that are ids (numbers, UUIDs, long hex or
// mixed tokens) collapse into ":id" so /orders/7 and /orders/8 count as one.
var idSegmentRe = regexp.MustCompile(`^(\d+|[0-9a-fA-F-]{8,}|[A-Za-z0-9_-]{20,})$`)

func normalizePath(uri string) string {
	p, _, _ := strings.Cut(uri, "?")
	if p == "" {
		return "/"
	}
	segs := strings.Split(p, "/")
	for i, sg := range segs {
		if sg != "" && idSegmentRe.MatchString(sg) && strings.ContainsAny(sg, "0123456789") {
			segs[i] = ":id"
		}
	}
	return strings.Join(segs, "/")
}

func topPaths(rows []map[string]string, n int) []trafficRow {
	by := map[string]*trafficRow{}
	for _, m := range rows {
		k := normalizePath(m["request.uri"])
		r := by[k]
		if r == nil {
			r = &trafficRow{Key: k}
			by[k] = r
		}
		r.Count += num(m["n"])
		r.Errors += num(m["e"])
	}
	return topRows(by, n)
}

// topReferrers: other sites that link here, by host (the app's own
// domains are navigation, not referrers).
func topReferrers(rows []map[string]string, domains []string, n int) []trafficRow {
	own := regexp.MustCompile(trafficHostRe(domains))
	by := map[string]*trafficRow{}
	for _, m := range rows {
		ref := headerValue(m["request.headers.Referer"])
		u, err := url.Parse(ref)
		if ref == "" || err != nil || u.Host == "" || own.MatchString(strings.ToLower(u.Host)) {
			continue
		}
		k := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		r := by[k]
		if r == nil {
			r = &trafficRow{Key: k}
			by[k] = r
		}
		r.Count += num(m["n"])
	}
	return topRows(by, n)
}

func topRows(by map[string]*trafficRow, n int) []trafficRow {
	out := make([]trafficRow, 0, len(by))
	for _, r := range by {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	return out[:min(len(out), n)]
}

// projectTrafficApp is one app's line in a project's summary.
type projectTrafficApp struct {
	App      string  `json:"app"`
	Requests int64   `json:"requests"`
	Status5x int64   `json:"status_5xx"`
	P95ms    float64 `json:"p95_ms"`
	Bytes    int64   `json:"bytes"`
}

// getProjectTraffic: GET /api/projects/{project}/traffic?range=: requests,
// 5xx and p95 per app of the project (one query by host).
func (s *Server) getProjectTraffic(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	rg := cmp.Or(r.URL.Query().Get("range"), "24h")
	spec, ok := trafficRanges[rg]
	if !ok {
		httpErr(w, 400, fmt.Errorf("range: one of 1h, 6h, 24h, 7d"))
		return
	}
	out := map[string]any{"range": rg, "apps": []projectTrafficApp{}, "available": false}
	ids, err := s.store.List()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var mine []*app.App
	for _, id := range ids {
		if a, err := s.store.Get(id); err == nil && a.Project == project {
			mine = append(mine, a)
		}
	}
	hostApp, domains := trafficHostApps(mine)
	addr, err := s.logStore()
	switch {
	case len(domains) == 0:
		out["reason"] = "no app of the project has a domain"
	case err != nil:
		out["reason"] = "central logs are not running: install them on the Components page"
	case !s.accessLogOn():
		out["reason"] = "the edge does not write its access log: turn it on on the Edge page (Access log)"
	}
	if out["reason"] != nil {
		writeJSON(w, out)
		return
	}
	rows, err := logQuery(addr, trafficBase(spec.span, domains)+` | stats by (request.host) count() n, count() if (status:>=500) e, sum(size) bytes, quantile(0.95, duration) p95`)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	per := map[string]*projectTrafficApp{}
	for _, m := range rows {
		id := hostAppOf(hostApp, m["request.host"])
		if id == "" {
			continue
		}
		p := per[id]
		if p == nil {
			p = &projectTrafficApp{App: id}
			per[id] = p
		}
		p.Requests += num(m["n"])
		p.Status5x += num(m["e"])
		p.Bytes += num(m["bytes"])
		p.P95ms = max(p.P95ms, ms(m["p95"])) // the slowest host of the app
	}
	apps := []projectTrafficApp{}
	for _, p := range per {
		apps = append(apps, *p)
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Requests > apps[j].Requests })
	out["apps"], out["available"] = apps, true
	writeJSON(w, out)
}

// trafficHostApps maps the hosts of apps' routes to the app (lower case):
// a domain shared at paths counts for the app serving the rest of it
// (stats by host cannot tell the paths apart).
func trafficHostApps(apps []*app.App) (hostApp map[string]string, domains []string) {
	hostApp = map[string]string{}
	for _, a := range apps {
		for _, rt := range appRoutes(a, "") {
			if h := strings.ToLower(rt.Domain); rt.Path == "" || hostApp[h] == "" {
				hostApp[h] = a.ID
			}
			domains = append(domains, rt.Domain)
		}
	}
	return hostApp, domains
}

// hostAppOf is the app of an access line's host (any port; a wildcard
// domain covers one label).
func hostAppOf(hostApp map[string]string, host string) string {
	host, _, _ = strings.Cut(strings.ToLower(host), ":")
	if id := hostApp[host]; id != "" {
		return id
	}
	if _, rest, ok := strings.Cut(host, "."); ok {
		return hostApp["*."+rest]
	}
	return ""
}
