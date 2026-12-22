package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// fakeRefs holds apps, databases, checks and searches of two projects.
type fakeRefs struct {
	apps     map[string]*app.App
	dbs      map[string]*app.Database
	checks   map[string]*store.Check
	searches map[string][]store.LogSearch // by project
	chartsOf map[string][]store.MetricChart
	projects map[string]*app.Project
}

func (f fakeRefs) app(project, env, name string) (*app.App, error) {
	if a, ok := f.apps[app.MakeID(project, env, name)]; ok && a.Project == project {
		return a, nil
	}
	return nil, store.ErrNotFound
}

func (f fakeRefs) db(project, env, name string) (*app.Database, error) {
	if d, ok := f.dbs[app.MakeID(project, env, name)]; ok && d.Project == project {
		return d, nil
	}
	return nil, store.ErrNotFound
}

func (f fakeRefs) check(project, name string) (*store.Check, error) {
	if c, ok := f.checks[project+app.Sep+name]; ok && c.Project == project {
		return c, nil
	}
	return nil, store.ErrNotFound
}

func (f fakeRefs) search(project, id string) (*store.LogSearch, error) {
	for _, ls := range f.searches[project] {
		if ls.ID == id && ls.Shared && ls.Project == project {
			return &ls, nil
		}
	}
	return nil, store.ErrNotFound
}

func (f fakeRefs) charts(appID string) ([]store.MetricChart, error) { return f.chartsOf[appID], nil }

func (f fakeRefs) project(name string) (*app.Project, error) {
	if p, ok := f.projects[name]; ok {
		return p, nil
	}
	return nil, store.ErrNotFound
}

func testRefs() fakeRefs {
	web := &app.App{ID: "shop--production--web", Project: "shop", Environment: "production", Name: "web",
		Services: []app.Service{{Name: "web", Domains: []string{"shop.example.com"}, SLO: &app.SLO{Availability: 99.9}}, {Name: "worker"}}}
	other := &app.App{ID: "bank--production--api", Project: "bank", Environment: "production", Name: "api",
		Services: []app.Service{{Name: "web", Domains: []string{"bank.example.com"}, SLO: &app.SLO{Availability: 99.9}}}}
	return fakeRefs{
		apps: map[string]*app.App{web.ID: web, other.ID: other},
		dbs: map[string]*app.Database{
			"shop--production--db": {ID: "shop--production--db", Project: "shop", Environment: "production", Name: "db", Kind: "postgres"},
			"bank--production--db": {ID: "bank--production--db", Project: "bank", Environment: "production", Name: "db", Kind: "postgres"},
		},
		checks: map[string]*store.Check{
			"shop--storefront": {ID: "shop--storefront", Project: "shop", Name: "storefront"},
			"bank--login":      {ID: "bank--login", Project: "bank", Name: "login"},
		},
		searches: map[string][]store.LogSearch{
			"shop": {{ID: "aaaa11112222", Name: "errors", Shared: true, Project: "shop", Level: "error"}},
			"bank": {{ID: "bbbb11112222", Name: "fraud", Shared: true, Project: "bank", Q: "fraud"}},
		},
		chartsOf: map[string][]store.MetricChart{"shop--production--web": {{ID: "3f9a01c2", Title: "Requests", Query: app.MetricQuery{Metric: "http_requests_total", Func: "rate"}}},
			"bank--production--api": {{ID: "deadbeef", Title: "Transfers", Query: app.MetricQuery{Metric: "transfers_total", Func: "rate"}}}},
		projects: map[string]*app.Project{"shop": {Name: "shop", Environments: []string{"production", "staging"}}, "bank": {Name: "bank", Environments: []string{"production"}}},
	}
}

// Panels resolve only inside the dashboard's project: a name of another
// project's app, database, check, search or saved chart is not found.
func TestResolvePanelProjectScope(t *testing.T) {
	refs := testRefs()
	for _, c := range []struct {
		name string
		p    app.Panel
		ok   bool
	}{
		{"own app", app.Panel{Kind: app.PanelAppMetric, Environment: "production", App: "web", Chart: "cpu"}, true},
		{"other project's app", app.Panel{Kind: app.PanelAppMetric, Environment: "production", App: "api", Chart: "cpu"}, false},
		{"app service", app.Panel{Kind: app.PanelAppMetric, Environment: "production", App: "web", Service: "worker", Chart: "cpu"}, true},
		{"missing service", app.Panel{Kind: app.PanelAppMetric, Environment: "production", App: "web", Service: "nope", Chart: "cpu"}, false},
		{"own db", app.Panel{Kind: app.PanelDBMetric, Environment: "production", Database: "db", Chart: "cpu"}, true},
		{"db elsewhere", app.Panel{Kind: app.PanelDBMetric, Environment: "staging", Database: "db", Chart: "cpu"}, false},
		{"own chart", app.Panel{Kind: app.PanelCustomMetric, Environment: "production", App: "web", Chart: "3f9a01c2"}, true},
		{"other app's chart", app.Panel{Kind: app.PanelCustomMetric, Environment: "production", App: "web", Chart: "deadbeef"}, false},
		{"own check", app.Panel{Kind: app.PanelCheck, Check: "storefront"}, true},
		{"other project's check", app.Panel{Kind: app.PanelCheck, Check: "login"}, false},
		{"slo", app.Panel{Kind: app.PanelSLO, Environment: "production", App: "web", Service: "web"}, true},
		{"slo without objectives", app.Panel{Kind: app.PanelSLO, Environment: "production", App: "web", Service: "worker"}, false},
		{"own search", app.Panel{Kind: app.PanelLogCount, Search: "aaaa11112222"}, true},
		{"other project's search", app.Panel{Kind: app.PanelLogCount, Search: "bbbb11112222"}, false},
		{"log filters", app.Panel{Kind: app.PanelLogCount, Environment: "staging", Log: &app.PanelLog{Level: "error"}}, true},
		{"log of unknown env", app.Panel{Kind: app.PanelLogCount, Environment: "qa"}, false},
		{"usage", app.Panel{Kind: app.PanelUsage}, true},
		{"usage of unknown env", app.Panel{Kind: app.PanelUsage, Environment: "qa"}, false},
		{"node", app.Panel{Kind: app.PanelNodeMetric, Chart: "node_cpu"}, true},
	} {
		tg, err := resolvePanel(refs, "shop", &c.p)
		if (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok %v", c.name, err, c.ok)
			continue
		}
		if err != nil {
			var re errPanelRef
			if !errors.As(err, &re) {
				t.Errorf("%s: not a reference error: %v", c.name, err)
			}
			if strings.Contains(err.Error(), "bank") {
				t.Errorf("%s: names the other project: %v", c.name, err)
			}
			continue
		}
		if tg.app != nil && tg.app.Project != "shop" || tg.db != nil && tg.db.Project != "shop" || tg.check != nil && tg.check.Project != "shop" ||
			tg.search != nil && tg.search.Project != "shop" {
			t.Errorf("%s: resolved outside the project: %+v", c.name, tg)
		}
	}
}

func TestCheckDashboard(t *testing.T) {
	refs := testRefs()
	admin := identity{Name: "alice", Role: auth.Admin, base: auth.Admin, baseAll: true}
	deployer := identity{Name: "dee", Role: auth.Deployer, Projects: []string{"shop"}, base: auth.Deployer, baseIn: []string{"shop"}}
	node := app.Panel{ID: "n1", Kind: app.PanelNodeMetric, Chart: "node_cpu", W: 6, H: 4}
	web := app.Panel{Kind: app.PanelAppMetric, Environment: "production", App: "web", Chart: "requests", W: 6, H: 4, X: 6}
	d := app.Dashboard{ID: "ops", Title: "Ops", Panels: []app.Panel{node, web}}
	if code, err := checkDashboard(refs, deployer, "shop", &d, nil); code != 403 || err == nil {
		t.Fatalf("deployer added a node panel: %d %v", code, err)
	}
	d = app.Dashboard{ID: "ops", Title: "Ops", Panels: []app.Panel{node, web}}
	if code, err := checkDashboard(refs, admin, "shop", &d, nil); err != nil {
		t.Fatalf("admin: %d %v", code, err)
	}
	if d.Panels[1].ID == "" || d.Range != "1h" {
		t.Fatalf("not filled: %+v", d)
	}
	// A deployer keeps (and moves) the node panel an admin added, but
	// cannot change what it shows.
	old := &store.StoredDashboard{Dashboard: d, Project: "shop"}
	moved := d
	moved.Panels = []app.Panel{d.Panels[0], d.Panels[1]}
	moved.Panels[0].Y, moved.Panels[0].Title = 8, "Nodes"
	if code, err := checkDashboard(refs, deployer, "shop", &moved, old); err != nil {
		t.Fatalf("deployer moved the node panel: %d %v", code, err)
	}
	changed := d
	changed.Panels = []app.Panel{d.Panels[0], d.Panels[1]}
	changed.Panels[0].Chart = "node_disk"
	if code, _ := checkDashboard(refs, deployer, "shop", &changed, old); code != 403 {
		t.Fatalf("deployer changed the node panel: %d", code)
	}
	// Another project's app is refused on save, without saying what it has.
	cross := app.Dashboard{ID: "x", Title: "X", Panels: []app.Panel{{Kind: app.PanelAppMetric, Environment: "production", App: "api", Chart: "cpu", W: 6, H: 4}}}
	if code, err := checkDashboard(refs, admin, "shop", &cross, nil); code != 422 || err == nil || strings.Contains(err.Error(), "bank") {
		t.Fatalf("cross-project panel: %d %v", code, err)
	}
	// Raw queries have no field to go in.
	bad := app.Dashboard{ID: "x", Title: "X", Panels: []app.Panel{{Kind: app.PanelAppMetric, Environment: "production", App: "web", Chart: `sum(rate(x[5m]))`, W: 6, H: 4}}}
	if code, _ := checkDashboard(refs, admin, "shop", &bad, nil); code != 422 {
		t.Fatalf("query as a chart: %d", code)
	}
}

// A log count reads only its dashboard's project, whatever the saved
// search or the panel says.
func TestLogCountQuery(t *testing.T) {
	ls := &store.LogSearch{ID: "x", Shared: true, Project: "bank", Environment: "production", Level: "error", Q: "oops", Range: "7d", Scope: "all"}
	q := logCountQuery("shop", &app.Panel{Kind: app.PanelLogCount, Search: "x"}, ls)
	if q.Get("project") != "shop" || q.Get("scope") != "" || q.Get("range") != "" || q.Get("level") != "error" || q.Get("q") != "oops" {
		t.Errorf("search: %v", q)
	}
	q = logCountQuery("shop", &app.Panel{Kind: app.PanelLogCount, Environment: "production", App: "web", Service: "worker", Log: &app.PanelLog{Q: `a") | delete`}}, nil)
	if q.Get("project") != "shop" || q.Get("app") != "web" || q.Get("service") != "worker" {
		t.Errorf("filters: %v", q)
	}
	viewer := identity{Name: "vic", Role: auth.Viewer, Projects: []string{"shop"}, base: auth.Viewer, baseIn: []string{"shop"}, need: auth.Viewer}
	f, err := logFilter(viewer, q)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f, `project:="shop"`) || !strings.Contains(f, `i("a\") | delete")`) {
		t.Errorf("filter: %s", f)
	}
}

func TestDashboardFile(t *testing.T) {
	d := app.Dashboard{ID: "ops", Title: "Ops", Range: "6h", Panels: []app.Panel{{ID: "a1", Kind: app.PanelUsage, W: 12, H: 5}}}
	c := canonDashboard(&d)
	if _, ok := c["id"]; ok {
		t.Errorf("id exported: %v", c)
	}
	back, err := readDashboardBody("ops", c)
	if err != nil {
		t.Fatal(err)
	}
	if back.ID != "ops" || back.Title != "Ops" || len(back.Panels) != 1 || back.Panels[0].W != 12 {
		t.Errorf("round trip: %+v", back)
	}
	if len(diff(canonDashboard(&d), canonDashboard(back))) != 0 {
		t.Error("round trip differs")
	}
	if _, err := readDashboardBody("ops", map[string]any{"title": "x", "promql": "up"}); err == nil {
		t.Error("unknown field accepted")
	}
	if _, err := readDashboardBody("ops", map[string]any{"title": "x", "id": "other"}); err == nil {
		t.Error("id other than the key accepted")
	}
	big := map[string]any{"title": "x", "description": strings.Repeat("x", app.DashboardSpecMax)}
	if _, err := readDashboardBody("ops", big); err == nil {
		t.Error("oversized dashboard accepted")
	}
}

// Panels of a file without IDs get the same IDs on every read, so the
// exported file and the file as written plan nothing.
func TestDashboardFilePanelIDs(t *testing.T) {
	body := map[string]any{"title": "Team", "panels": []any{
		map[string]any{"kind": "usage", "w": 6, "h": 4},
		map[string]any{"id": "p1", "kind": "usage", "x": 6, "w": 6, "h": 4},
		map[string]any{"kind": "usage", "y": 4, "w": 6, "h": 4},
	}}
	a, err := readDashboardBody("team", body)
	if err != nil {
		t.Fatal(err)
	}
	b, err := readDashboardBody("team", body)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{a.Panels[0].ID, a.Panels[1].ID, a.Panels[2].ID}
	if ids[1] != "p1" || ids[0] == "p1" || ids[0] == ids[2] || ids[0] == "" || ids[2] == "" {
		t.Fatalf("ids %v", ids)
	}
	if len(diff(canonDashboard(a), canonDashboard(b))) != 0 {
		t.Error("the same file reads differently")
	}
}

// countingRefs counts the lookups behind a cachedRefs.
type countingRefs struct {
	fakeRefs
	n *int
}

func (c countingRefs) app(project, env, name string) (*app.App, error) {
	*c.n++
	return c.fakeRefs.app(project, env, name)
}

// A dashboard's panels of one app look it up once, and the cache keeps
// the project in the key: another project's name stays not found.
func TestCachedRefs(t *testing.T) {
	n := 0
	refs := newCachedRefs(countingRefs{testRefs(), &n})
	for range 5 {
		if _, err := resolvePanel(refs, "shop", &app.Panel{Kind: app.PanelAppMetric, Environment: "production", App: "web", Chart: "cpu"}); err != nil {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Errorf("app read %d times", n)
	}
	if _, err := resolvePanel(refs, "shop", &app.Panel{Kind: app.PanelAppMetric, Environment: "production", App: "api", Chart: "cpu"}); err == nil {
		t.Error("another project's app resolved through the cache")
	}
	if _, err := resolvePanel(refs, "bank", &app.Panel{Kind: app.PanelAppMetric, Environment: "production", App: "web", Chart: "cpu"}); err == nil {
		t.Error("shop's app resolved for bank through the cache")
	}
}
