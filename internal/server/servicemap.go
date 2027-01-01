package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// The service map: a project's apps, databases, the edge and external
// hosts, and what connects them, from what flotila already knows:
//
//   - route: the edge to a service with domains (or a TCP port);
//   - link: an app's database links (also those its env references make);
//   - reference: ${{name.KEY}} in an app's env or env groups, to another
//     app or a database of the environment;
//   - trace: client spans of the app's services over a window, by the
//     peer they call (an app or database when it can be told, else an
//     external host), with calls per minute and the error share.

type mapService struct {
	Name     string   `json:"name"`
	Domains  []string `json:"domains,omitempty"`
	TCPPort  int      `json:"tcp_port,omitempty"`
	UDPPort  int      `json:"udp_port,omitempty"`
	Count    int      `json:"count"`
	Running  int      `json:"running"`
	Internal bool     `json:"internal,omitempty"` // no domain: a worker or an internal service
}

type mapNode struct {
	ID          string       `json:"id"`   // app or database ID, "edge", "ext:<host>"
	Kind        string       `json:"kind"` // app, addon, edge, external
	Name        string       `json:"name"`
	Environment string       `json:"environment,omitempty"`
	Detail      string       `json:"detail,omitempty"` // a database's kind and version, an app's image
	Services    []mapService `json:"services,omitempty"`
	Status      string       `json:"status,omitempty"` // running, partial, stopped, sleeping, paused, awaiting build
}

type mapEdge struct {
	From      string   `json:"from"`
	To        string   `json:"to"`
	Kind      string   `json:"kind"`             // route, link, reference, trace
	Labels    []string `json:"labels,omitempty"` // domains, env names, keys, operations
	Service   string   `json:"service,omitempty"`
	PerMinute float64  `json:"per_minute,omitempty"` // trace: calls a minute
	ErrorPct  float64  `json:"error_pct,omitempty"`  // trace: share of calls with an error
}

type serviceMap struct {
	Project      string    `json:"project"`
	Environment  string    `json:"environment,omitempty"`
	Environments []string  `json:"environments"`
	Nodes        []mapNode `json:"nodes"`
	Edges        []mapEdge `json:"edges"`
	Traces       string    `json:"traces"` // on, off, error
	TracesError  string    `json:"traces_error,omitempty"`
	Range        string    `json:"range"`
}

// mapBuilder collects nodes and merges edges.
type mapBuilder struct {
	nodes map[string]*mapNode
	order []string
	edges map[string]*mapEdge
	keys  []string
}

func (b *mapBuilder) node(n mapNode) {
	if _, ok := b.nodes[n.ID]; !ok {
		b.nodes[n.ID] = &n
		b.order = append(b.order, n.ID)
	}
}

func (b *mapBuilder) edge(from, to, kind, label, service string) *mapEdge {
	k := from + "|" + to + "|" + kind + "|" + service
	e, ok := b.edges[k]
	if !ok {
		e = &mapEdge{From: from, To: to, Kind: kind, Service: service}
		b.edges[k] = e
		b.keys = append(b.keys, k)
	}
	if label != "" && !slices.Contains(e.Labels, label) {
		e.Labels = append(e.Labels, label)
	}
	return e
}

// GET /api/projects/{project}/map?environment=&range=1h
func (s *Server) getServiceMap(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	p, err := s.store.GetProject(project)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	env := r.URL.Query().Get("environment")
	if env != "" && !slices.Contains(p.Environments, env) {
		httpErr(w, 404, fmt.Errorf("project %s has no environment %q", project, env))
		return
	}
	rng := cmp.Or(r.URL.Query().Get("range"), "1h")
	window, ok := logRanges[rng]
	if !ok {
		httpErr(w, 422, errors.New("range: 15m, 1h, 6h, 24h or 7d"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	m, err := s.buildServiceMap(ctx, who(r), p, env, rng, window)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, m)
}

func (s *Server) buildServiceMap(ctx context.Context, id identity, p *app.Project, env, rng string, window time.Duration) (*serviceMap, error) {
	out := &serviceMap{Project: p.Name, Environment: env, Environments: p.Environments, Range: rng, Nodes: []mapNode{}, Edges: []mapEdge{}}
	b := &mapBuilder{nodes: map[string]*mapNode{}, edges: map[string]*mapEdge{}}
	apps, err := s.projectApps(p.Name)
	if err != nil {
		return nil, err
	}
	apps = slices.DeleteFunc(apps, func(a *app.App) bool { return env != "" && a.Environment != env })
	var dbs []*app.Database
	ids, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	for _, did := range ids {
		if d, err := s.store.GetDB(did); err == nil && d.Project == p.Name && (env == "" || d.Environment == env) {
			dbs = append(dbs, d)
		}
	}
	slices.SortFunc(apps, func(a, c *app.App) int { return strings.Compare(a.ID, c.ID) })
	slices.SortFunc(dbs, func(a, c *app.Database) int { return strings.Compare(a.ID, c.ID) })

	hostOf := map[string]string{} // domain → app ID
	for _, a := range apps {
		a.Defaults()
		running := s.runningByGroup(ctx, a.ID)
		n := mapNode{ID: a.ID, Kind: "app", Name: a.Name, Environment: a.Environment, Detail: a.Image}
		want, have := 0, 0
		for _, sv := range a.Services {
			ms := mapService{Name: sv.Name, Domains: sv.Domains, TCPPort: sv.TCPPort.Int(), UDPPort: sv.UDPPort.Int(), Count: sv.Count, Running: running[sv.Name],
				Internal: len(sv.Domains) == 0 && !sv.Layer4()}
			n.Services = append(n.Services, ms)
			if a.Sleeping[sv.Name].IsZero() {
				want += sv.Count
			}
			have += ms.Running
			for _, d := range sv.Domains {
				hostOf[strings.ToLower(d)] = a.ID
				b.node(mapNode{ID: "edge", Kind: "edge", Name: "Edge"})
				b.edge("edge", a.ID, "route", d, sv.Name)
			}
			for _, p := range sv.EdgePorts() {
				b.node(mapNode{ID: "edge", Kind: "edge", Name: "Edge"})
				b.edge("edge", a.ID, "route", p.Proto+" :"+strconv.Itoa(p.Port), sv.Name)
			}
		}
		n.Status = mapStatus(want, have)
		if have == 0 { // at rest, not broken
			switch {
			case a.IsPaused():
				n.Status = "paused"
			case a.Image == "":
				n.Status = "awaiting build"
			}
		}
		b.node(n)
	}
	for _, d := range dbs {
		d.Defaults()
		_, n := s.runningTotal(ctx, d.ID)
		st := "running"
		if n == 0 {
			st = "stopped"
		}
		b.node(mapNode{ID: d.ID, Kind: "addon", Name: d.Name, Environment: d.Environment, Detail: strings.TrimSpace(d.Kind + " " + d.Version), Status: st})
	}

	// Links and references.
	for _, a := range apps {
		for _, l := range a.Databases {
			label := l.Env
			if label == "" {
				label = app.Kinds[l.Kind].EnvVar
			}
			switch {
			case l.Pooled:
				label += " (pooled)"
			case l.Replica:
				label += " (replica)"
			}
			if l.Role != "" {
				label += " as " + l.Role
			}
			b.edge(a.ID, l.DB, "link", label, "")
		}
		refs, err := s.envRefTargets(a)
		if err != nil {
			continue // a broken reference shows on the app, not here
		}
		for _, rf := range refs {
			b.edge(a.ID, rf.to, "reference", rf.key+" = ${{"+rf.name+"."+rf.ref+"}}", "")
		}
	}

	// Traces.
	switch err := s.traceEdges(ctx, id, p.Name, env, window, apps, dbs, hostOf, b); {
	case err == nil:
		out.Traces = "on"
	case errors.As(err, new(errUnavailable)):
		out.Traces = "off"
	default:
		out.Traces, out.TracesError = "error", err.Error()
	}

	for _, k := range b.order {
		out.Nodes = append(out.Nodes, *b.nodes[k])
	}
	for _, k := range b.keys {
		e := b.edges[k]
		if _, ok := b.nodes[e.To]; !ok {
			continue // a link to a database of another environment
		}
		out.Edges = append(out.Edges, *e)
	}
	return out, nil
}

func mapStatus(want, have int) string {
	switch {
	case want == 0:
		return "sleeping"
	case have == 0:
		return "stopped"
	case have < want:
		return "partial"
	}
	return "running"
}

// runningByGroup: running instances per task group of a job.
func (s *Server) runningByGroup(ctx context.Context, job string) map[string]int {
	out, _ := s.runningTotal(ctx, job)
	return out
}

func (s *Server) runningTotal(ctx context.Context, job string) (map[string]int, int) {
	out, total := map[string]int{}, 0
	js, _, err := s.nomad.Jobs().Summary(job, store.Stale.WithContext(ctx))
	if err != nil {
		return out, 0
	}
	for g, sum := range js.Summary {
		out[g] = sum.Running
		total += sum.Running
	}
	return out, total
}

type envRefTarget struct{ key, name, ref, to string }

// envRefTargets: the apps and databases an app's env (its groups included)
// references.
func (s *Server) envRefTargets(a *app.App) ([]envRefTarget, error) {
	if a.Project == "" || app.Legacy(a.ID) {
		return nil, nil
	}
	r := &envResolver{s: s, top: a, groups: map[string]*app.EnvGroup{}, apps: map[string]*app.App{a.Name: a},
		dbs: map[string]*app.Database{}, merged: map[string]map[string]string{}}
	m, err := r.mergedEnv(a)
	if err != nil {
		return nil, err
	}
	var out []envRefTarget
	for _, k := range slices.Sorted(maps.Keys(m)) {
		for _, ref := range app.EnvRefs(m[k]) {
			if ref.Name == a.Name {
				continue
			}
			t := envRefTarget{key: k, name: ref.Name, ref: ref.Key}
			if o, err := r.app(ref.Name); err == nil && o != nil {
				t.to = o.ID
			} else if d, err := r.db(ref.Name); err == nil && d != nil {
				t.to = d.ID
			} else {
				continue
			}
			out = append(out, t)
		}
	}
	return out, nil
}

// dbSystems maps OpenTelemetry's db.system to flotila's database kinds
// (a redis client talks to valkey too: the RedisLike kinds match either).
var dbSystems = map[string]string{"postgresql": "postgres", "mysql": "mysql", "mariadb": "mariadb", "redis": "redis", "valkey": "valkey",
	"mongodb": "mongodb", "clickhouse": "clickhouse", "sqlite": "libsql"}

// traceEdges adds the edges the apps' client spans show.
func (s *Server) traceEdges(ctx context.Context, id identity, project, env string, window time.Duration,
	apps []*app.App, dbs []*app.Database, hostOf map[string]string, b *mapBuilder) error {
	if _, err := s.traceStore(); err != nil {
		return errUnavailable{err}
	}
	parts := []string{fProject + ":=" + logQuote(project), "kind:=3"}
	if sc := traceScope(id); sc != "" {
		parts = append(parts, sc)
	}
	if env != "" {
		parts = append(parts, fEnvironment+":="+logQuote(env))
	}
	now := time.Now()
	parts = append(parts, fmt.Sprintf("_time:[%s, %s)", now.Add(-window).UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano)))
	lq := strings.Join(parts, " ") + ` | stats by (` + fEnvironment + `, ` + fApp + `, "span_attr:peer.service", "span_attr:server.address", "span_attr:net.peer.name", "span_attr:db.system")` +
		` count() calls, count() if (status_code:=2) errors`
	rows, err := s.traceQuery(ctx, lq)
	if err != nil {
		return err
	}
	byName := map[string]*app.App{} // "env/name" and OTel service names
	for _, a := range apps {
		byName[a.Environment+"/"+a.Name] = a
		for _, sv := range a.Services {
			byName[a.Environment+"/"+a.Name+"-"+sv.Name] = a
		}
	}
	dbByID := map[string]*app.Database{}
	for _, d := range dbs {
		dbByID[d.ID] = d
	}
	minutes := window.Minutes()
	type acc struct{ calls, errs float64 }
	sums := map[[2]string]*acc{}
	var order [][2]string
	for _, m := range rows {
		e, name := m["resource_attr:flotila.environment"], m["resource_attr:flotila.app"]
		from := byName[e+"/"+name]
		if from == nil {
			continue
		}
		to := s.traceTarget(from, m, byName, dbByID, hostOf)
		if to == "" || to == from.ID {
			continue
		}
		if strings.HasPrefix(to, "ext:") {
			b.node(mapNode{ID: to, Kind: "external", Name: strings.TrimPrefix(to, "ext:")})
		}
		k := [2]string{from.ID, to}
		if sums[k] == nil {
			sums[k] = &acc{}
			order = append(order, k)
		}
		c, _ := strconv.ParseFloat(m["calls"], 64)
		x, _ := strconv.ParseFloat(m["errors"], 64)
		sums[k].calls += c
		sums[k].errs += x
	}
	for _, k := range order {
		a := sums[k]
		e := b.edge(k[0], k[1], "trace", "", "")
		e.PerMinute = math.Round(a.calls/minutes*100) / 100
		if a.calls > 0 {
			e.ErrorPct = math.Round(a.errs/a.calls*1000) / 10
		}
	}
	return nil
}

// traceTarget names the node a client span calls: an app (by domain, ID
// or OTel service name), a database (by ID in the address, or the only
// linked one of its db.system), else an external host.
func (s *Server) traceTarget(from *app.App, m map[string]string, byName map[string]*app.App, dbs map[string]*app.Database, hostOf map[string]string) string {
	host := strings.ToLower(cmp.Or(m["span_attr:server.address"], m["span_attr:net.peer.name"]))
	peer := strings.ToLower(m["span_attr:peer.service"])
	if a := byName[from.Environment+"/"+peer]; a != nil {
		return a.ID
	}
	if id, ok := hostOf[host]; ok {
		return id
	}
	for _, c := range []string{host, peer} {
		if c == "" {
			continue
		}
		for id := range dbs {
			if strings.Contains(c, id) {
				return id
			}
		}
		for _, a := range byName {
			if strings.Contains(c, a.ID) {
				return a.ID
			}
		}
	}
	if kind, ok := dbSystems[m["span_attr:db.system"]]; ok {
		var match string
		for _, l := range from.Databases {
			if d := dbs[l.DB]; d != nil && (d.Kind == kind || app.RedisLike(d.Kind) && app.RedisLike(kind)) {
				if match != "" {
					match = "" // two of a kind: cannot tell
					break
				}
				match = d.ID
			}
		}
		if match != "" {
			return match
		}
	}
	if host == "" || host == "localhost" || host == "127.0.0.1" {
		return ""
	}
	return "ext:" + host
}
