package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// The to-do list of the Overview: what other pages already know and an
// operator should act on, in one list, the worst first: platform health
// checks (cluster admins), apps and add-ons with a firing alert, what waits for the caller (approvals, access
// requests, incidents), add-ons with a newer minor version, apps with a
// newer template, services too small or too large for their use, and stale
// secrets. Nothing is stored; the slow sources are cached per replica and
// each item is filtered by the projects the caller sees.

const (
	todoCacheFor  = 5 * time.Minute
	todoHealthFor = 10 * time.Minute // the health checks look at every domain
	todoWait      = 8 * time.Second  // for a source; it finishes in the background
	todoSizeLimit = 45 * time.Second // all apps' metrics
)

// todoItem is one thing to do.
type todoItem struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`  // health | waiting | alert | move | addon_update | template_update | size | oversized | stale_secrets
	Level   string    `json:"level"` // fail | warn | info
	Title   string    `json:"title"`
	Detail  string    `json:"detail,omitempty"`
	Project string    `json:"project,omitempty"`
	Link    string    `json:"link,omitempty"`   // the UI page to act on
	Button  string    `json:"button,omitempty"` // the link's label
	Docs    string    `json:"docs,omitempty"`
	Fix     *quickFix `json:"fix,omitempty"`

	alerts []string     // alert: the kinds
	size   *serviceSize // size: dropped once the service changed
}

type todoView struct {
	Checked time.Time  `json:"checked"`
	Items   []todoItem `json:"items"`
	// Pending: sources still being read; ask again in a moment.
	Pending []string `json:"pending,omitempty"`
	Errors  []string `json:"errors,omitempty"` // sources that could not be read
}

// todoCache keeps each slow source's items of all projects.
type todoCache struct {
	todoMu   sync.Mutex
	todoRuns map[string]*todoRun
}

// todoRun is one reading of a source; done closes when it is finished.
type todoRun struct {
	started time.Time
	done    chan struct{}
	items   []todoItem
	err     error
}

// todoSource returns the source's items, read at most every ttl; ok false
// when the reading takes longer than todoWait.
func (s *Server) todoSource(ctx context.Context, name string, ttl time.Duration, refresh bool, read func(context.Context) ([]todoItem, error)) (items []todoItem, ok bool, err error) {
	s.todoMu.Lock()
	run := s.todoRuns[name]
	stale := run == nil
	if run != nil {
		select {
		case <-run.done:
			age := time.Since(run.started)
			stale = refresh || age >= ttl || run.err != nil && age >= 30*time.Second
		default: // still reading
		}
	}
	if stale {
		run = &todoRun{started: time.Now(), done: make(chan struct{})}
		if s.todoRuns == nil {
			s.todoRuns = map[string]*todoRun{}
		}
		s.todoRuns[name] = run
		bg := context.WithoutCancel(ctx)
		go func(run *todoRun) {
			defer close(run.done)
			defer func() {
				if p := recover(); p != nil {
					run.err = fmt.Errorf("%v", p)
				}
			}()
			run.items, run.err = read(bg)
		}(run)
	}
	s.todoMu.Unlock()
	t := time.NewTimer(todoWait)
	defer t.Stop()
	select {
	case <-run.done:
		return run.items, true, run.err
	case <-t.C:
		return nil, false, nil
	case <-ctx.Done():
		return nil, false, nil
	}
}

// getTodo: GET /api/todo[?refresh=true].
func (s *Server) getTodo(w http.ResponseWriter, r *http.Request) {
	id, refresh := who(r), r.URL.Query().Get("refresh") == "true"
	type source struct {
		name string
		ttl  time.Duration
		read func(context.Context) ([]todoItem, error)
	}
	srcs := []source{
		{"updates", todoCacheFor, s.todoUpdates},
		{"sizes", todoCacheFor, s.todoSizes},
		{"secrets", todoCacheFor, s.todoSecrets},
		{"moves", todoCacheFor, s.todoMoves},
	}
	if id.clusterAdmin() {
		srcs = append(srcs, source{"health", todoHealthFor, s.todoHealth})
	}
	v := todoView{Checked: time.Now().UTC(), Items: append(s.todoWaiting(id), s.todoAlerts(id)...)}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, src := range srcs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, ok, err := s.todoSource(r.Context(), src.name, src.ttl, refresh, src.read)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case !ok:
				v.Pending = append(v.Pending, src.name)
			case err != nil:
				v.Errors = append(v.Errors, src.name)
			}
			for _, it := range items {
				if it.Project != "" && !id.sees(it.Project) || it.size != nil && !s.sizeStands(it.size) {
					continue
				}
				// These act where only the project's admins may.
				if (it.Kind == "oversized" || it.Kind == "stale_secrets" || it.Kind == "move") && !id.roleIn(it.Project).Allows(auth.Admin) {
					continue
				}
				v.Items = append(v.Items, it)
			}
		}()
	}
	wg.Wait()
	slices.Sort(v.Pending)
	slices.Sort(v.Errors)
	v.Items = dropSized(v.Items)
	sortTodo(v.Items)
	writeJSON(w, v)
}

var (
	todoLevels = map[string]int{"fail": 0, "warn": 1, "info": 2}
	todoKinds  = []string{"waiting", "alert", "health", "move", "size", "stale_secrets", "addon_update", "template_update", "oversized"}
)

// sortTodo: the worst first, then by kind, then by title.
func sortTodo(items []todoItem) {
	slices.SortStableFunc(items, func(a, b todoItem) int {
		return cmp.Or(todoLevels[a.Level]-todoLevels[b.Level],
			slices.Index(todoKinds, a.Kind)-slices.Index(todoKinds, b.Kind),
			strings.Compare(a.Title, b.Title), strings.Compare(a.ID, b.ID))
	})
}

// todoWaiting: what waits for the caller, as in the inbox (live).
func (s *Server) todoWaiting(id identity) []todoItem {
	out := []todoItem{}
	view := &inboxView{s: s, id: id, prefs: &store.NotifyPrefs{}}
	for _, w := range view.waiting(&store.InboxState{}, time.Now().UTC()) {
		it := todoItem{ID: w.ID, Kind: "waiting", Level: "warn", Detail: w.Detail, Project: w.Project, Link: w.Link, Button: "Decide"}
		switch w.Kind {
		case "incident_paged":
			it.Level, it.Title, it.Button = "fail", "Incident: "+w.Name, "Open"
		case "access_waiting":
			it.Title = w.Name + " asks for access"
		case "admin_approval_waiting":
			it.Title = w.Name + " needs a second admin"
		default:
			it.Title = "A change of " + w.Name + " waits for approval"
		}
		out = append(out, it)
	}
	return out
}

// todoAlertKinds: alerts that say an app or add-on does not work or soon
// will not, and how urgent they are. The rest (costs, secrets, backups,
// new errors) have their own items or are news rather than work.
var todoAlertKinds = map[string]string{
	"service_down": "fail", "crash_loop": "fail", "error_rate": "fail", "slo_fast_burn": "fail",
	"memory_high": "warn", "latency_high": "warn", "volume_high": "warn", "cron_missed": "warn", "backup_anomaly": "warn",
	"db_wraparound": "fail", "db_connections": "warn", "db_long_transaction": "warn", "db_replication_lag": "warn",
}

// todoAlerts: one item per app or add-on with firing alerts (live).
func (s *Server) todoAlerts(id identity) []todoItem {
	st, _, err := s.store.NotifyState()
	if err != nil {
		return nil
	}
	out := alertTodo(st, func(target string) (name, project, env, link string, ok bool) {
		if a, err := s.store.GetSpec(target); err == nil {
			return a.Name, a.Project, a.Environment, uiAppLink(target, "diagnose"), !a.IsPaused()
		}
		if d, err := s.store.GetDB(target); err == nil {
			return d.Name, d.Project, d.Environment, "#/addons/" + target, true
		}
		return
	})
	return slices.DeleteFunc(out, func(it todoItem) bool { return !id.sees(it.Project) })
}

func alertTodo(st *store.NotifyState, about func(string) (name, project, env, link string, ok bool)) []todoItem {
	by := map[string][]string{} // app or add-on -> its firing keys
	for k, a := range st.Firing {
		kind, rest, _ := strings.Cut(k, "/")
		if todoAlertKinds[kind] == "" || a.Silenced {
			continue
		}
		target, _, _ := strings.Cut(rest, "#")
		target, _, _ = strings.Cut(target, "/")
		by[target] = append(by[target], k)
	}
	var out []todoItem
	for target, keys := range by {
		name, project, env, link, ok := about(target)
		if !ok {
			continue
		}
		it := todoItem{ID: "alert/" + target, Kind: "alert", Level: "warn", Project: project, Link: link, Button: "Open"}
		if strings.HasPrefix(link, "#/apps/") {
			it.Button = "Diagnose"
		}
		slices.Sort(keys)
		var titles, details []string
		for _, k := range keys {
			kind, _, _ := strings.Cut(k, "/")
			ak, _ := kindOf(kind)
			titles = append(titles, strings.ToLower(ak.Title[:1])+ak.Title[1:])
			details = append(details, st.Firing[k].Detail)
			it.alerts = append(it.alerts, kind)
			if todoAlertKinds[kind] == "fail" {
				it.Level = "fail"
			}
		}
		it.Title = name + ": " + strings.Join(slices.Compact(titles), ", ")
		it.Detail = where(project, env) + ". " + strings.Join(slices.Compact(details), "; ")
		out = append(out, it)
	}
	return out
}

// dropSized leaves out an app's alert item when its services ran out of
// memory and the size item, with the fix, says all there is.
func dropSized(items []todoItem) []todoItem {
	oom := map[string]bool{}
	for _, it := range items {
		if it.Kind == "size" && it.Level == "fail" && it.size != nil {
			oom["alert/"+it.size.App] = true
		}
	}
	return slices.DeleteFunc(items, func(it todoItem) bool {
		return oom[it.ID] && !slices.ContainsFunc(it.alerts, func(k string) bool {
			return k != "crash_loop" && k != "service_down" && k != "memory_high"
		})
	})
}

// todoHealth: the platform health checks that do not pass.
func (s *Server) todoHealth(ctx context.Context) ([]todoItem, error) {
	var rep healthReport
	if err := callJSON(ctx, s.getHealthChecks, "/api/health/checks", &rep); err != nil {
		return nil, err
	}
	return append(healthTodo(&rep), s.sharedBucketTodo()...), nil
}

// healthLinks: checks whose cause is changed elsewhere than on the
// Cluster page.
var healthLinks = map[string]string{"registry": "#/components", "components": "#/components", "rerender": "#/components",
	"two_factor": "#/users/security", "dormancy": "#/users/security", "lockdown": "#/users/security", "job_drift": "#/security"}

func healthTodo(rep *healthReport) []todoItem {
	var out []todoItem
	for _, c := range rep.Checks {
		if c.Status == "ok" {
			continue
		}
		it := todoItem{ID: "health/" + c.ID, Kind: "health", Level: c.Status, Title: c.Title + ": " + c.Finding, Detail: c.Hint,
			Link: "#/cluster", Button: "Open", Docs: c.Docs}
		if c.Category == "edge" {
			it.Link = "#/edge"
		}
		if l := healthLinks[c.ID]; l != "" {
			it.Link = l
		}
		out = append(out, it)
	}
	return out
}

// todoUpdates: newer minor versions of add-ons set to notify (those that
// update themselves are left out unless the update failed) and newer
// templates of apps.
func (s *Server) todoUpdates(context.Context) ([]todoItem, error) {
	var out []todoItem
	ups, err := s.store.ListDBUpdates()
	if err != nil {
		return nil, err
	}
	for _, u := range ups {
		if u.Available == "" || u.Running != nil {
			continue
		}
		d, err := s.store.GetDB(u.DB)
		if err != nil || d.Version != u.Current {
			continue
		}
		if it, ok := updateTodo(d, u); ok {
			out = append(out, it)
		}
	}
	origins, err := s.store.ListTemplateOrigins()
	if err != nil {
		return out, err
	}
	for _, id := range origins {
		o, err := s.store.GetTemplateOriginStale(id)
		if err != nil || o.Available == "" {
			continue
		}
		a, err := s.store.GetSpec(id) // in the trash: not listed
		if err != nil {
			continue
		}
		out = append(out, todoItem{ID: "template/" + id, Kind: "template_update", Level: "info", Project: a.Project,
			Title:  fmt.Sprintf("%s can move to version %s of its template", a.Name, o.Available),
			Detail: where(a.Project, a.Environment), Link: uiAppLink(id, ""), Button: "Review"})
	}
	return out, nil
}

func where(project, env string) string { return project + " / " + env }

func updateTodo(d *app.Database, u *store.DBUpdate) (todoItem, bool) {
	it := todoItem{ID: "addon-update/" + d.ID, Kind: "addon_update", Level: "info", Project: d.Project,
		Title:  fmt.Sprintf("%s can be updated from %s to %s", d.Name, d.Version, u.Available),
		Detail: where(d.Project, d.Environment) + ", a minor version of " + d.Kind, Link: "#/addons/" + d.ID + "/settings", Button: "Review"}
	switch d.UpdatesMode() {
	case app.UpdatesNotify:
	case app.UpdatesApply:
		if !u.FailedTo(u.Available) {
			return it, false
		}
		it.Level, it.Title = "warn", fmt.Sprintf("%s could not be updated to %s", d.Name, u.Available)
	default:
		return it, false
	}
	return it, true
}

// todoSizes: services that need more than they reserve (one item each,
// with the suggested size as the fix) and, per project, how much the
// too large ones hold. Nothing without the metrics history.
func (s *Server) todoSizes(ctx context.Context) ([]todoItem, error) {
	prom, err := s.prometheus()
	if err != nil {
		return nil, nil // no metrics component: nothing to suggest
	}
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	archived, err := s.archivedProjects()
	if err != nil {
		return nil, err
	}
	apps := map[string]*app.App{}
	var measured []*app.App
	for _, a := range s.store.GetSpecs(ids) {
		if a == nil || a.IsPaused() || archived[a.Project] {
			continue
		}
		apps[a.ID] = a
		measured = append(measured, a)
	}
	ctx, cancel := context.WithTimeout(ctx, todoSizeLimit)
	defer cancel()
	sizes, errs := s.projectSizes(ctx, prom, measured, 7*24*time.Hour)
	if len(sizes) == 0 && len(errs) > 0 {
		return nil, errors.New("no metrics")
	}
	return sizeTodo(apps, sizes), nil
}

func (s *Server) archivedProjects() (map[string]bool, error) {
	ps, err := s.store.ListProjects()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range ps {
		if p.Archived != nil {
			out[p.Name] = true
		}
	}
	return out, nil
}

func sizeTodo(apps map[string]*app.App, sizes []serviceSize) []todoItem {
	var out []todoItem
	over := map[string][]serviceSize{}
	for _, z := range sizes {
		a := apps[z.App]
		if a == nil {
			continue
		}
		// flotila adjusts it itself; only bounds that are too low need a person.
		if z.Auto != nil && (z.Verdict != app.SizeUnder || z.Auto.Holds(z.CPU.Suggested, z.Memory.Suggested)) {
			continue
		}
		switch z.Verdict {
		case app.SizeOver:
			over[a.Project] = append(over[a.Project], z)
		case app.SizeUnder:
			sv := map[string]any{"cpu": z.CPU.Suggested, "memory_mb": z.Memory.Suggested}
			label := fmt.Sprintf("Set %d MHz, %d MB", z.CPU.Suggested, z.Memory.Suggested)
			if z.Memory.SuggestedMax > 0 {
				sv["memory_max_mb"] = z.Memory.SuggestedMax
				label += fmt.Sprintf(" (limit %d MB)", z.Memory.SuggestedMax)
			}
			raiseBounds(z.Auto, sv)
			var why []string
			if z.CPU.Verdict == app.SizeUnder {
				why = append(why, "CPU: "+z.CPU.Reason)
			}
			if z.Memory.Verdict == app.SizeUnder {
				why = append(why, "memory: "+z.Memory.Reason)
			}
			name := a.Name
			if z.Service != a.Name {
				name += " / " + z.Service
			}
			it := todoItem{ID: "size/" + z.App + "/" + z.Service, Kind: "size", Level: "warn", Project: a.Project,
				Title: name + " needs more room", Detail: where(a.Project, a.Environment) + ". " + strings.Join(why, "; "),
				Link: uiAppLink(z.App, "metrics"), Button: "Metrics", Fix: servicesFix(a, label, map[string]any{z.Service: sv}), size: &z}
			if z.OOMKills > 0 {
				it.Level = "fail"
			}
			out = append(out, it)
		}
	}
	for p, zs := range over {
		sv, verb := savingsOf(zs), "reserve more than they use"
		if len(zs) == 1 {
			verb = "reserves more than it uses"
		}
		out = append(out, todoItem{ID: "oversized/" + p, Kind: "oversized", Level: "info", Project: p,
			Title:  fmt.Sprintf("%d %s in %s %s", len(zs), plural(len(zs), "service"), p, verb),
			Detail: fmt.Sprintf("Smaller sizes would free %d MHz and %d MB for other apps.", max(sv.CPU, 0), max(sv.MemoryMB, 0)),
			Link:   "#/p/" + p + "/settings/cost/rightsizing", Button: "Review"})
	}
	return out
}

// sizeStands: the service still has the size the suggestion was made for.
func (s *Server) sizeStands(z *serviceSize) bool {
	a, err := s.store.GetSpec(z.App)
	if err != nil || a.IsPaused() {
		return false
	}
	sv := a.Service(z.Service)
	return sv != nil && cmp.Or(sv.CPU, app.DefaultCPU) == z.CPU.Reserved && cmp.Or(sv.MemoryMB, app.DefaultMemoryMB) == z.Memory.Reserved
}

// todoSecrets: per project with a secret policy, how many secrets are
// older than it allows.
func (s *Server) todoSecrets(context.Context) ([]todoItem, error) {
	ps, err := s.store.ListProjects()
	if err != nil {
		return nil, err
	}
	var out []todoItem
	for _, p := range ps {
		if p.Secrets == nil || p.Secrets.MaxAgeDays <= 0 || p.Archived != nil {
			continue
		}
		rep, err := s.staleSecrets(p, time.Now(), false)
		if err != nil {
			return nil, err
		}
		if rep.Stale == 0 {
			continue
		}
		out = append(out, todoItem{ID: "stale-secrets/" + p.Name, Kind: "stale_secrets", Level: "warn", Project: p.Name,
			Title:  fmt.Sprintf("%d %s in %s to rotate", rep.Stale, plural(rep.Stale, "secret"), p.Name),
			Detail: fmt.Sprintf("Not changed for %d days or more.", rep.MaxAgeDays),
			Link:   "#/p/" + p.Name + "/settings/env/stale-secrets", Button: "Rotate"})
	}
	return out, nil
}
