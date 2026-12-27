package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Project dashboards: a grid of panels stored in
// flotila/dashboards/<project>/<id>; viewers of the project read them,
// deployers save them. A panel names what it shows by environment and
// name inside the dashboard's project (app.Panel), never by a query or an
// ID: names resolve only inside the project in the URL, so a dashboard of
// one project cannot show another's data. The names are checked when the
// dashboard is saved and again on every read (an app deleted or renamed
// since shows as a problem on its panel, and serves no data). Panel data
// comes from the same code as each feature's own endpoint (the metrics
// history's charts, saved charts' structured queries, the check's view,
// the SLO measurement, a log filter built by logFilter, live usage), with
// the caller's identity: a panel reads nothing its viewer could not read
// on the feature's own page. Node panels show the cluster's metrics and
// load only for admins, like the Cluster page.

// dashRefs looks up what panels name (the store; a fake in tests).
type dashRefs interface {
	app(project, env, name string) (*app.App, error)
	db(project, env, name string) (*app.Database, error)
	check(project, name string) (*store.Check, error)
	search(project, id string) (*store.LogSearch, error)
	charts(appID string) ([]store.MetricChart, error)
	project(name string) (*app.Project, error)
}

type storeRefs struct{ s *Server }

// cachedRefs remembers what one request looked up, so a dashboard of many
// panels of the same apps reads each app, project and chart list once.
type cachedRefs struct {
	dashRefs
	m map[string]refResult
}

type refResult struct {
	v   any
	err error
}

func newCachedRefs(r dashRefs) *cachedRefs {
	return &cachedRefs{dashRefs: r, m: map[string]refResult{}}
}

func cachedRef[T any](c *cachedRefs, key string, get func() (T, error)) (T, error) {
	if r, ok := c.m[key]; ok {
		v, _ := r.v.(T)
		return v, r.err
	}
	v, err := get()
	c.m[key] = refResult{v, err}
	return v, err
}

func (c *cachedRefs) app(project, env, name string) (*app.App, error) {
	return cachedRef(c, "app\x00"+project+"\x00"+env+"\x00"+name, func() (*app.App, error) { return c.dashRefs.app(project, env, name) })
}

func (c *cachedRefs) db(project, env, name string) (*app.Database, error) {
	return cachedRef(c, "db\x00"+project+"\x00"+env+"\x00"+name, func() (*app.Database, error) { return c.dashRefs.db(project, env, name) })
}

func (c *cachedRefs) check(project, name string) (*store.Check, error) {
	return cachedRef(c, "check\x00"+project+"\x00"+name, func() (*store.Check, error) { return c.dashRefs.check(project, name) })
}

func (c *cachedRefs) search(project, id string) (*store.LogSearch, error) {
	return cachedRef(c, "search\x00"+project+"\x00"+id, func() (*store.LogSearch, error) { return c.dashRefs.search(project, id) })
}

func (c *cachedRefs) charts(appID string) ([]store.MetricChart, error) {
	return cachedRef(c, "charts\x00"+appID, func() ([]store.MetricChart, error) { return c.dashRefs.charts(appID) })
}

func (c *cachedRefs) project(name string) (*app.Project, error) {
	return cachedRef(c, "project\x00"+name, func() (*app.Project, error) { return c.dashRefs.project(name) })
}

// app finds an app of the project by environment and name (a record from
// before projects by its name, when it is in that place).
func (r storeRefs) app(project, env, name string) (*app.App, error) {
	a, err := r.s.store.Get(app.MakeID(project, env, name))
	if errors.Is(err, store.ErrNotFound) {
		a, err = r.s.store.Get(name)
	}
	if err != nil {
		return nil, err
	}
	if a.Project != project || a.Environment != env || a.Name != name {
		return nil, store.ErrNotFound
	}
	return a, nil
}

func (r storeRefs) db(project, env, name string) (*app.Database, error) {
	d, err := r.s.store.GetDB(app.MakeID(project, env, name))
	if errors.Is(err, store.ErrNotFound) {
		d, err = r.s.store.GetDB(name)
	}
	if err != nil {
		return nil, err
	}
	if d.Project != project || d.Environment != env || d.Name != name {
		return nil, store.ErrNotFound
	}
	return d, nil
}

func (r storeRefs) check(project, name string) (*store.Check, error) {
	c, err := r.s.store.GetCheck(project + app.Sep + name)
	if err != nil {
		return nil, err
	}
	if c.Project != project {
		return nil, store.ErrNotFound
	}
	return c, nil
}

// search finds a search shared with the project (never a user's own: a
// dashboard is the project's).
func (r storeRefs) search(project, id string) (*store.LogSearch, error) {
	list, err := r.s.store.LogSearches(store.LogSearchPath(project, ""))
	if err != nil {
		return nil, err
	}
	for _, ls := range list {
		if ls.ID == id && ls.Shared && ls.Project == project {
			return &ls, nil
		}
	}
	return nil, store.ErrNotFound
}

func (r storeRefs) charts(appID string) ([]store.MetricChart, error) {
	return r.s.store.MetricCharts(appID)
}

func (r storeRefs) project(name string) (*app.Project, error) { return r.s.store.GetProject(name) }

// panelTarget is what a panel resolved to.
type panelTarget struct {
	app    *app.App
	db     *app.Database
	check  *store.Check
	search *store.LogSearch
	chart  *store.MetricChart
	slo    *app.SLO
}

// errPanelRef: what a panel names is not in the project (any more).
type errPanelRef struct{ msg string }

func (e errPanelRef) Error() string { return e.msg }

func refErr(format string, a ...any) error { return errPanelRef{fmt.Sprintf(format, a...)} }

// resolvePanel finds what a panel names inside the project. A missing
// object is an errPanelRef; other errors are the store's.
func resolvePanel(refs dashRefs, project string, p *app.Panel) (*panelTarget, error) {
	t := &panelTarget{}
	notFound := func(err error, what string) error {
		if errors.Is(err, store.ErrNotFound) {
			return refErr("%s is not in project %s", what, project)
		}
		return err
	}
	var err error
	if p.App != "" {
		if t.app, err = refs.app(project, p.Environment, p.App); err != nil {
			return nil, notFound(err, "app "+p.Environment+"/"+p.App)
		}
		if p.Service != "" && !slices.ContainsFunc(t.app.Services, func(sv app.Service) bool { return sv.Name == p.Service }) {
			return nil, refErr("app %s/%s has no service %s", p.Environment, p.App, p.Service)
		}
	} else if p.Environment != "" && p.Kind != app.PanelDBMetric {
		// usage and log panels of one environment: it must be the project's.
		pr, err := refs.project(project)
		if err != nil {
			return nil, notFound(err, "project "+project)
		}
		if !slices.Contains(pr.Environments, p.Environment) {
			return nil, refErr("environment %s is not in project %s", p.Environment, project)
		}
	}
	// Stored panels passed Validate; a record edited by hand may not have.
	if (p.Kind == app.PanelAppMetric || p.Kind == app.PanelCustomMetric || p.Kind == app.PanelSLO) && t.app == nil {
		return nil, refErr("the panel names no app")
	}
	switch p.Kind {
	case app.PanelDBMetric:
		if t.db, err = refs.db(project, p.Environment, p.Database); err != nil {
			return nil, notFound(err, "add-on "+p.Environment+"/"+p.Database)
		}
	case app.PanelCustomMetric:
		charts, err := refs.charts(t.app.ID)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(charts, func(c store.MetricChart) bool { return c.ID == p.Chart })
		if i < 0 {
			return nil, refErr("app %s/%s has no saved chart %s", p.Environment, p.App, p.Chart)
		}
		t.chart = &charts[i]
	case app.PanelCheck:
		if t.check, err = refs.check(project, p.Check); err != nil {
			return nil, notFound(err, "uptime check "+p.Check)
		}
	case app.PanelSLO:
		i := slices.IndexFunc(t.app.Services, func(sv app.Service) bool { return sv.Name == p.Service })
		if i < 0 {
			return nil, refErr("app %s/%s has no service %q", p.Environment, p.App, p.Service)
		}
		sv := t.app.Services[i]
		if sv.SLO == nil || len(sv.Domains) == 0 {
			return nil, refErr("service %s of %s/%s has no objectives (slo)", p.Service, p.Environment, p.App)
		}
		t.slo = sv.SLO
	case app.PanelLogCount:
		if p.Search != "" {
			if t.search, err = refs.search(project, p.Search); err != nil {
				return nil, notFound(err, "shared saved search "+p.Search)
			}
		}
	}
	return t, nil
}

// panelChanged: a panel is new or shows something else than before.
func panelChanged(old *store.StoredDashboard, p *app.Panel) bool {
	if old == nil {
		return true
	}
	for _, o := range old.Panels {
		if o.ID == p.ID {
			a, b := o, *p
			a.X, a.Y, a.W, a.H, a.Title = 0, 0, 0, 0, ""
			b.X, b.Y, b.W, b.H, b.Title = 0, 0, 0, 0, ""
			aj, _ := json.Marshal(a)
			bj, _ := json.Marshal(b)
			return string(aj) != string(bj)
		}
	}
	return true
}

// checkDashboard normalizes and validates a dashboard about to be saved
// by id: the shape, every panel's names in the project, and that node
// panels are added or changed by admins only (others may keep the ones
// an admin added).
func checkDashboard(refs dashRefs, id identity, project string, d *app.Dashboard, old *store.StoredDashboard) (int, error) {
	refs = newCachedRefs(refs)
	d.Normalize()
	for i := range d.Panels {
		if d.Panels[i].ID == "" {
			d.Panels[i].ID = randomHex(4)
		}
	}
	if err := d.Validate(); err != nil {
		return 422, err
	}
	for i := range d.Panels {
		p := &d.Panels[i]
		if p.Kind == app.PanelNodeMetric && !id.global().Allows(auth.Admin) && panelChanged(old, p) {
			return 403, fmt.Errorf("panel %d: node panels show the whole cluster's metrics: adding or changing one needs the admin role", i+1)
		}
		if _, err := resolvePanel(refs, project, p); err != nil {
			var re errPanelRef
			if errors.As(err, &re) {
				return 422, fmt.Errorf("panel %d: %w", i+1, err)
			}
			return 500, err
		}
	}
	return 0, nil
}

// dashboardView is a dashboard as GET returns it: Problems says which
// panels name something that is no longer in the project (they load no
// data).
type dashboardView struct {
	*store.StoredDashboard
	Problems map[string]string `json:"problems,omitempty"`
}

func (s *Server) viewDashboard(d *store.StoredDashboard) dashboardView {
	v := dashboardView{StoredDashboard: d}
	refs := newCachedRefs(storeRefs{s})
	for i := range d.Panels {
		p := &d.Panels[i]
		if _, err := resolvePanel(refs, d.Project, p); err != nil {
			if v.Problems == nil {
				v.Problems = map[string]string{}
			}
			v.Problems[p.ID] = err.Error()
		}
	}
	return v
}

type dashboardSummary struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Range       string    `json:"range"`
	Panels      int       `json:"panels"`
	Version     int       `json:"version"`
	Updated     time.Time `json:"updated,omitzero"`
	By          string    `json:"by,omitempty"`
}

// listDashboards: GET /api/projects/{project}/dashboards
func (s *Server) listDashboards(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, ok := s.loadProject(w, project); !ok {
		return
	}
	list, err := s.store.ListDashboards(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []dashboardSummary{}
	for _, d := range list {
		out = append(out, dashboardSummary{ID: d.ID, Title: d.Title, Description: d.Description, Range: d.Range, Panels: len(d.Panels),
			Version: d.Version, Updated: d.Updated, By: d.By})
	}
	slices.SortFunc(out, func(a, b dashboardSummary) int {
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})
	writeJSON(w, map[string]any{"dashboards": out, "max": app.DashboardsMax, "max_panels": app.DashboardPanels})
}

// loadDashboard reads the dashboard in the URL (404 when the project or
// the dashboard is not there).
func (s *Server) loadDashboard(w http.ResponseWriter, r *http.Request) (*store.StoredDashboard, bool) {
	project, id := r.PathValue("project"), r.PathValue("id")
	if !app.ValidDashboardID(id) {
		httpErr(w, 404, errors.New("no such dashboard"))
		return nil, false
	}
	d, err := s.store.GetDashboard(project, id)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no such dashboard"))
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	if d.Project != project || d.ID != id {
		httpErr(w, 404, errors.New("no such dashboard"))
		return nil, false
	}
	return d, true
}

// getDashboard: GET /api/projects/{project}/dashboards/{id}
func (s *Server) getDashboard(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDashboard(w, r)
	if !ok {
		return
	}
	writeJSON(w, s.viewDashboard(d))
}

// putDashboard: PUT /api/projects/{project}/dashboards/{id} {title,
// description, range, panels, version}: creates or replaces it. version
// is the one read (0: create only); left out, the save replaces whatever
// is stored (apply).
func (s *Server) putDashboard(w http.ResponseWriter, r *http.Request) {
	project, did := r.PathValue("project"), r.PathValue("id")
	id := who(r)
	if !id.roleIn(project).Allows(auth.Deployer) { // also for in-process calls (apply)
		httpErr(w, 403, fmt.Errorf("saving dashboards of project %s needs its deployer role", project))
		return
	}
	var body struct {
		app.Dashboard
		Version *int `json:"version"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, app.DashboardSpecMax))
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(app.UpgradeDashboard(raw)))
		dec.DisallowUnknownFields()
		err = dec.Decode(&body)
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpErr(w, 413, fmt.Errorf("a dashboard is at most %d KiB", app.DashboardSpecMax>>10))
			return
		}
		httpErr(w, 400, err)
		return
	}
	if !app.ValidDashboardID(did) {
		httpErr(w, 422, errors.New("id: lowercase letters, digits and dashes, at most 40 characters"))
		return
	}
	if body.ID != "" && body.ID != did {
		httpErr(w, 422, fmt.Errorf("id %q in the body is not the URL's %q", body.ID, did))
		return
	}
	if _, ok := s.loadProject(w, project); !ok {
		return
	}
	body.ID = did
	old, err := s.store.GetDashboard(project, did)
	if errors.Is(err, store.ErrNotFound) {
		old = nil
		n, err := s.store.CountDashboards(project)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if n >= app.DashboardsMax {
			httpErr(w, 422, fmt.Errorf("project %s has %d dashboards, the most it may have", project, app.DashboardsMax))
			return
		}
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	d := body.Dashboard
	if code, err := checkDashboard(storeRefs{s}, id, project, &d, old); err != nil {
		httpErr(w, code, err)
		return
	}
	version := -1
	if body.Version != nil {
		version = max(*body.Version, 0)
	}
	sd := &store.StoredDashboard{Dashboard: d, Project: project, Updated: time.Now().UTC(), By: id.Name}
	if err := s.store.PutDashboard(sd, version); errors.Is(err, store.ErrDashboardChanged) {
		if version == 0 {
			httpErr(w, 409, fmt.Errorf("dashboard %s exists: pick another id or open it", did))
			return
		}
		httpErr(w, 409, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	code := http.StatusOK
	if old == nil {
		code = http.StatusCreated
	}
	writeJSONCode(w, code, s.viewDashboard(sd))
}

// deleteDashboard: DELETE /api/projects/{project}/dashboards/{id}
func (s *Server) deleteDashboard(w http.ResponseWriter, r *http.Request) {
	if p := r.PathValue("project"); !who(r).roleIn(p).Allows(auth.Deployer) { // also for in-process calls (apply)
		httpErr(w, 403, fmt.Errorf("removing dashboards of project %s needs its deployer role", p))
		return
	}
	d, ok := s.loadDashboard(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteDashboard(d.Project, d.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// panelData is one panel's data. Metric kinds and log counts carry one
// chart over the window; the others their feature's own view.
type panelData struct {
	Kind  string `json:"kind"`
	Range string `json:"range"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	Step  int    `json:"step"`
	Chart *chart `json:"chart,omitempty"`
	// Total: a log count's lines over the whole window.
	Total *int       `json:"total,omitempty"`
	Check any        `json:"check,omitempty"`
	SLO   *sloView   `json:"slo,omitempty"`
	Usage *usageList `json:"usage,omitempty"`
}

// dashboardPanel: GET /api/projects/{project}/dashboards/{id}/panels/{panel}?range=1h
func (s *Server) dashboardPanel(w http.ResponseWriter, r *http.Request) {
	d, ok := s.loadDashboard(w, r)
	if !ok {
		return
	}
	i := slices.IndexFunc(d.Panels, func(p app.Panel) bool { return p.ID == r.PathValue("panel") })
	if i < 0 {
		httpErr(w, 404, errors.New("no such panel"))
		return
	}
	p := &d.Panels[i]
	rng := r.URL.Query().Get("range")
	if rng == "" {
		rng = d.Range
	}
	if !slices.Contains(app.DashboardRanges, rng) {
		httpErr(w, 422, fmt.Errorf("range: one of %s", strings.Join(app.DashboardRanges, ", ")))
		return
	}
	// The history helpers read ?range=.
	q := url.Values{"range": {rng}}
	r2 := r.Clone(r.Context())
	r2.URL.RawQuery = q.Encode()
	id := who(r)
	if p.Kind == app.PanelNodeMetric && !id.global().Allows(auth.Admin) {
		httpErr(w, 403, errors.New("node metrics are for admins"))
		return
	}
	if p.Kind == app.PanelLogCount && !id.can(scopeLogs) {
		httpErr(w, 403, errors.New("log counts need the token scope logs"))
		return
	}
	if p.Kind == app.PanelLogCount {
		id.used(scopeLogs)
	}
	t, err := resolvePanel(storeRefs{s}, d.Project, p)
	if err != nil {
		var re errPanelRef
		if errors.As(err, &re) {
			httpErr(w, 404, err)
			return
		}
		httpErr(w, 500, err)
		return
	}
	out := panelData{Kind: p.Kind, Range: rng}
	window := func(h *history) {
		out.Start, out.End, out.Step = h.Start, h.End, h.Step
		if len(h.Charts) > 0 {
			out.Chart = &h.Charts[0]
		}
	}
	pick := func(specs []chartSpec, key string) []chartSpec {
		for _, c := range specs {
			if c.key == key {
				return []chartSpec{c}
			}
		}
		return nil
	}
	switch p.Kind {
	case app.PanelAppMetric, app.PanelDBMetric, app.PanelCustomMetric, app.PanelNodeMetric:
		h, code, err := s.historyOf(r2, func(step, win time.Duration) []chartSpec {
			switch p.Kind {
			case app.PanelAppMetric:
				return pick(append(workloadCharts(t.app.ID, "app", step), edgeCharts(t.app, win)...), p.Chart)
			case app.PanelDBMetric:
				return pick(workloadCharts(t.db.ID, t.db.Kind, step), p.Chart)
			case app.PanelCustomMetric:
				return []chartSpec{metricChartSpec(t.app, t.chart.ID, t.chart.Title, t.chart.Unit, &t.chart.Query, win)}
			default:
				return pick(clusterCharts(win), p.Chart)
			}
		})
		if err != nil {
			httpErr(w, code, err)
			return
		}
		window(h)
		if out.Chart == nil { // an app without web services has no edge charts
			out.Chart = &chart{Key: p.Chart, Title: p.Chart, Series: []series{}, Error: "no such chart for this app: it has no web service with a domain"}
		}
		if p.Service != "" {
			out.Chart.Series = slices.DeleteFunc(out.Chart.Series, func(x series) bool { return x.Name != p.Service })
		}
	case app.PanelCheck:
		ls, err := s.locStates(t.check)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		out.Check = checkOut(r, t.check, ls, time.Now().UTC(), true)
	case app.PanelSLO:
		tg := sloTarget{app: t.app, service: p.Service, slo: t.slo}
		for _, sv := range t.app.Services {
			if sv.Name == p.Service {
				for _, dm := range sv.Domains {
					tg.hosts = append(tg.hosts, strings.ToLower(dm))
				}
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		views, err := s.measureSLOs(ctx, []sloTarget{tg})
		if err != nil {
			httpErr(w, 502, err)
			return
		}
		v := views[0]
		if v.Error == "" {
			if h, err := s.sloHistory(ctx, tg); err == nil {
				v.History = h
			}
		}
		out.SLO = &v
	case app.PanelLogCount:
		code, err := s.logCountPanel(r.Context(), id, d.Project, p, t, rng, &out)
		if err != nil {
			httpErr(w, code, err)
			return
		}
	case app.PanelUsage:
		// Live usage of the project (and environment), through its handler.
		v := url.Values{"project": {d.Project}}
		if p.Environment != "" {
			v.Set("environment", p.Environment)
		}
		req := httptest.NewRequestWithContext(r.Context(), http.MethodGet, "/api/usage?"+v.Encode(), nil)
		rec := httptest.NewRecorder()
		s.getUsage(rec, req)
		if rec.Code != 200 {
			var e struct {
				Error string `json:"error"`
			}
			json.Unmarshal(rec.Body.Bytes(), &e)
			httpErr(w, rec.Code, errors.New(e.Error))
			return
		}
		var u usageList
		if err := json.Unmarshal(rec.Body.Bytes(), &u); err != nil {
			httpErr(w, 500, err)
			return
		}
		out.Usage = &u
	}
	writeJSON(w, out)
}

// logCountQuery is the log filter of a log_count panel, always inside the
// dashboard's project: a saved search's filters, or the panel's own.
func logCountQuery(project string, p *app.Panel, search *store.LogSearch) url.Values {
	q := url.Values{}
	if search != nil {
		q = logSearchQuery(search)
		q.Del("range")
		q.Del("scope") // a shared search is about its project's apps
	} else {
		set := func(k, v string) {
			if v != "" {
				q.Set(k, v)
			}
		}
		set("environment", p.Environment)
		set("app", p.App)
		set("service", p.Service)
		if p.Log != nil {
			set("level", p.Log.Level)
			set("q", p.Log.Q)
		}
	}
	q.Set("project", project)
	return q
}

// logCountPanel counts a log_count panel's lines in steps over the range.
func (s *Server) logCountPanel(ctx context.Context, id identity, project string, p *app.Panel, t *panelTarget, rng string, out *panelData) (int, error) {
	filter, err := logFilter(id, logCountQuery(project, p, t.search))
	if err != nil {
		return 422, err
	}
	d := historyRanges[rng]
	step := max(time.Minute, (d / 60).Round(time.Minute))
	end := time.Now().UTC().Truncate(step).Add(step)
	start := end.Add(-d)
	rows, err := s.logsQuery(ctx, fmt.Sprintf("%s _time:[%s, %s) | stats by (_time:%ds) count() n", filter,
		start.Format(time.RFC3339), end.Format(time.RFC3339), int(step.Seconds())))
	if err != nil {
		return 503, fmt.Errorf("log counts need central logs: %w", err)
	}
	at := map[int64]float64{}
	for _, m := range rows {
		tm, err := time.Parse(time.RFC3339, m["_time"])
		if err != nil {
			continue
		}
		at[tm.Truncate(step).Unix()] += float64(num(m["n"]))
	}
	c := chart{Key: "lines", Title: "Log lines", Unit: "count", Series: []series{{Name: "lines", Points: [][2]float64{}}}}
	total := 0
	for x := start; x.Before(end); x = x.Add(step) {
		n := at[x.Unix()]
		total += int(n)
		c.Series[0].Points = append(c.Series[0].Points, [2]float64{float64(x.Unix()), n})
	}
	out.Start, out.End, out.Step, out.Chart, out.Total = start.Unix(), end.Unix(), int(step.Seconds()), &c, &total
	return 0, nil
}

// exportDashboards: a project's dashboards for flotila.yaml, by ID.
func (s *Server) exportDashboards(project string) (map[string]any, error) {
	list, err := s.store.ListDashboards(project)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, d := range list {
		out[d.ID] = canonDashboard(&d.Dashboard)
	}
	return out, nil
}

// canonDashboard is a dashboard as the file writes it (no ID: the key).
func canonDashboard(d *app.Dashboard) map[string]any {
	c := *d
	c.ID = ""
	c.Normalize()
	m := norm(c).(map[string]any)
	delete(m, "id")
	return m
}

// readDashboardBody decodes a dashboard of the file.
func readDashboardBody(id string, v any) (*app.Dashboard, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(b) > app.DashboardSpecMax {
		return nil, fmt.Errorf("dashboard %s: at most %d KiB", id, app.DashboardSpecMax>>10)
	}
	var d app.Dashboard
	dec := json.NewDecoder(bytes.NewReader(app.UpgradeDashboard(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("dashboard %s: %w", id, err)
	}
	if d.ID != "" && d.ID != id {
		return nil, fmt.Errorf("dashboard %s: id %q is not its key", id, d.ID)
	}
	d.ID = id
	d.Normalize()
	fillPanelIDs(&d)
	if err := d.Validate(); err != nil {
		return nil, fmt.Errorf("dashboard %s: %w", id, err)
	}
	return &d, nil
}

// fillPanelIDs names a file's panels written without an ID by their place
// in the list (p1, p2, …, skipping IDs the file uses): the same file gives
// the same IDs every time, so planning it again changes nothing.
func fillPanelIDs(d *app.Dashboard) {
	taken := map[string]bool{}
	for _, p := range d.Panels {
		taken[p.ID] = true
	}
	for i := range d.Panels {
		if d.Panels[i].ID != "" {
			continue
		}
		n := i + 1
		for taken[fmt.Sprintf("p%d", n)] {
			n += len(d.Panels)
		}
		d.Panels[i].ID = fmt.Sprintf("p%d", n)
		taken[d.Panels[i].ID] = true
	}
}

// internalDashboard calls a dashboard handler in-process as the caller.
func (s *Server) internalDashboard(r *http.Request, method, project, id string, body any) string {
	var rd io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err.Error()
		}
		rd = strings.NewReader(string(b))
	}
	req := httptest.NewRequestWithContext(withInternal(context.WithoutCancel(r.Context())), method,
		"/api/projects/"+url.PathEscape(project)+"/dashboards/"+url.PathEscape(id), rd)
	req.SetPathValue("project", project)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	h := s.putDashboard
	if method == http.MethodDelete {
		h = s.deleteDashboard
	}
	h(rec, req)
	if rec.Code < 300 {
		return ""
	}
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &e) == nil && e.Error != "" {
		return e.Error
	}
	return strings.TrimSpace(rec.Body.String())
}
