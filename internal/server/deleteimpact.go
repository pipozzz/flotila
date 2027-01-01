package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Impact preview before a delete (#828): DELETE of an app, a database, an
// environment or a project with ?dry_run=true answers what depends on it,
// what is destroyed and what is kept, and the monthly cost it frees,
// instead of deleting. It goes through need() (and an app's gate) like the
// delete, but as a dry run (dryRunRoutes): nothing is written, held or
// audited, and no step-up re-authentication is asked for.
//
// Only what lives in the same project is looked at (references, depends_on,
// followers and path routing never cross a project), so the caller sees
// everything listed.

// impactDep is one thing that depends on what is deleted.
//
//	app          another app: references it, waits for it (depends_on),
//	             deploys its builds (source.from_app) or links the database
//	path_route   an app sharing one of its domains (path routing)
//	addon        a database refreshed from it
//	dashboard    a dashboard panel showing it
//	check        an uptime check of one of its domains
//	status_page  a status page showing such a check
//	alert_rule   an alert rule scoped to it
//	pipeline     the project's release pipeline moves it
//	gitops       the project follows a flotila.yaml that may bring it back
type impactDep struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Detail string `json:"detail"`
}

// impactItem is an app or database an environment's delete removes.
type impactItem struct {
	Kind string `json:"kind"` // app | addon
	ID   string `json:"id"`
}

type impactTrash struct {
	Days  int       `json:"days"`
	Until time.Time `json:"until"`
}

type impactCost struct {
	Monthly  float64 `json:"monthly"`
	Currency string  `json:"currency"`
}

// deleteImpact is the answer of a delete's dry run.
type deleteImpact struct {
	DryRun bool   `json:"dry_run"`
	Kind   string `json:"kind"` // app | addon | environment | project
	ID     string `json:"id"`
	// Refused: the delete would be refused, and why (a linked database,
	// a project that is not empty, the last environment).
	Refused string `json:"refused,omitempty"`
	// Trash: the delete moves it to the trash for Days (restorable).
	Trash      *impactTrash `json:"trash,omitempty"`
	Dependents []impactDep  `json:"dependents"`
	Contents   []impactItem `json:"contents,omitempty"`
	// Addons: the add-ons only this app uses. They stay unless they are
	// deleted too (the UI and the CLI offer it).
	Addons    []string    `json:"addons,omitempty"`
	Destroyed []string    `json:"destroyed"`
	Kept      []string    `json:"kept"`
	Cost      *impactCost `json:"cost,omitempty"` // freed per month
	// Confirm: something depends on it, so the UI and the CLI ask to type
	// its name.
	Confirm  bool         `json:"confirm"`
	Approval *dryApproval `json:"approval,omitempty"`
	Freeze   *dryFreeze   `json:"freeze,omitempty"`
}

func newImpact(kind, id string) *deleteImpact {
	return &deleteImpact{DryRun: true, Kind: kind, ID: id, Dependents: []impactDep{}, Destroyed: []string{}, Kept: []string{}}
}

func (d *deleteImpact) dep(kind, id, detail string) {
	for _, x := range d.Dependents {
		if x.Kind == kind && x.ID == id && x.Detail == detail {
			return
		}
	}
	d.Dependents = append(d.Dependents, impactDep{Kind: kind, ID: id, Detail: detail})
}

func (s *Server) writeImpact(w http.ResponseWriter, r *http.Request, d *deleteImpact) {
	if g, ok := r.Context().Value(dryRunKey{}).(*dryGate); ok && g != nil {
		d.Approval, d.Freeze = g.Approval, g.Freeze
	}
	d.Confirm = len(d.Dependents) > 0
	writeJSON(w, d)
}

// impactScan holds what the dependents are looked for in, read once.
type impactScan struct {
	s       *Server
	project *app.Project
	apps    []*app.App
	dbs     []*app.Database
	dashes  []*store.StoredDashboard
	checks  []*store.Check
	pages   []*store.StatusPage
	rules   []*store.AlertRule
	gitops  *store.GitOpsState
}

func (s *Server) impactScan(project string) (*impactScan, error) {
	sc := &impactScan{s: s}
	p, err := s.store.GetProject(project)
	if err != nil {
		return nil, err
	}
	sc.project = p
	if sc.apps, err = s.projectApps(project); err != nil {
		return nil, err
	}
	ids, err := s.store.ListDBs()
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if d, err := s.store.GetDB(id); err == nil && d.Project == project {
			sc.dbs = append(sc.dbs, d)
		}
	}
	// The rest is best effort: a part that cannot be read lists nothing.
	sc.dashes, _ = s.store.ListDashboards(project)
	if checks, err := s.store.ListChecks(); err == nil {
		for _, c := range checks {
			if c.Project == project {
				sc.checks = append(sc.checks, c)
			}
		}
	}
	if pages, err := s.store.ListStatusPages(); err == nil {
		for _, pg := range pages {
			if pg.Project == project {
				sc.pages = append(sc.pages, pg)
			}
		}
	}
	if rules, err := s.store.ListAlertRules(); err == nil {
		for _, ru := range rules {
			if ru.Project == project {
				sc.rules = append(sc.rules, ru)
			}
		}
	}
	if g, err := s.store.GetGitOps(project); err == nil {
		sc.gitops = g
	}
	return sc, nil
}

// common: dashboards, alert rules and GitOps, for an app or a database
// named name in env.
func (sc *impactScan) common(d *deleteImpact, env, name, what string) {
	for _, db := range sc.dashes {
		for _, p := range db.Panels {
			if p.Environment == env && (p.App == name || p.Database == name) {
				d.dep("dashboard", db.ID, fmt.Sprintf("panel %q of dashboard %q shows this %s", cmpTitle(p.Title, p.ID), db.Title, what))
			}
		}
	}
	for _, ru := range sc.rules {
		if ru.App == name && (ru.Environment == "" || ru.Environment == env) {
			d.dep("alert_rule", ru.Name, "alert rule "+ru.Name+" is scoped to this "+what+" and stops matching anything")
		}
	}
	if g := sc.gitops; g != nil && g.Config.Mode == "apply" {
		src := cmpTitle(g.Config.URL, g.Config.Repo)
		d.dep("gitops", sc.project.Name, "the project follows "+src+" in mode apply: if the file still lists this "+what+", the next apply creates it again (remove it from the file first)")
	}
}

func cmpTitle(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// appDeps: what depends on app a.
func (sc *impactScan) appDeps(d *deleteImpact, a *app.App) {
	domains := map[string]bool{}
	for _, sv := range a.Services {
		for _, dom := range sv.Domains {
			domains[strings.ToLower(dom)] = true
		}
	}
	for _, o := range sc.apps {
		if o.ID == a.ID {
			continue
		}
		if o.Environment == a.Environment {
			if refs, err := sc.s.envRefTargets(o); err == nil {
				for _, t := range refs {
					if t.to == a.ID {
						d.dep("app", o.ID, fmt.Sprintf("env %s references ${{%s.%s}}: its next deploy fails to resolve it", t.key, t.name, t.ref))
					}
				}
			}
			if fileRefsTo(o, a.Name) {
				d.dep("app", o.ID, "a config file references ${{"+a.Name+".…}}")
			}
			for _, sv := range o.Services {
				for _, dep := range sv.DependsOn {
					if dep.App == a.Name {
						d.dep("app", o.ID, "service "+sv.Name+" waits for it to start (depends_on)")
					}
				}
			}
		}
		if o.FollowsApp() == a.ID {
			d.dep("app", o.ID, "deploys this app's builds (source.from_app): it becomes an image app on its current image")
		}
		for _, sv := range o.Services {
			for _, dom := range sv.Domains {
				if domains[strings.ToLower(dom)] {
					d.dep("path_route", o.ID, "shares the domain "+dom+" (path routing): requests the deleted app served get the other routes or a 404")
				}
			}
		}
	}
	checkIDs := map[string]bool{}
	for _, c := range sc.checks {
		if h := checkHost(c.Target); h != "" && domains[h] {
			checkIDs[c.ID] = true
			d.dep("check", c.ID, "uptime check "+c.Name+" requests "+h+": it goes down")
		}
	}
	for _, pg := range sc.pages {
		for _, comp := range pg.Components {
			if checkIDs[comp.Check] {
				d.dep("status_page", pg.Name, "component "+comp.Name+" of status page "+pg.Title+" shows that check")
			}
		}
	}
	if pl := sc.project.Pipeline; !pl.Empty() && pl.Includes(a.Name) &&
		slices.ContainsFunc(pl.Stages, func(st app.PipelineStage) bool { return st.Environment == a.Environment }) {
		d.dep("pipeline", sc.project.Name, "the release pipeline moves "+a.Name+" through "+a.Environment)
	}
	sc.common(d, a.Environment, a.Name, "app")
}

// onlyAddons: the add-ons of a's environment that a links to and nothing
// else uses, an app in the trash (it comes back with its links) or another
// add-on's refresh included. What cannot be read counts as used.
func (sc *impactScan) onlyAddons(a *app.App) []string {
	trash, err := sc.s.store.ListTrash(a.Project)
	if err != nil {
		return nil
	}
	var out []string
	for _, db := range sc.dbs {
		links := func(x *app.App) bool {
			return slices.ContainsFunc(x.Databases, func(l app.DBLink) bool { return l.DB == db.ID })
		}
		if db.Environment != a.Environment || !links(a) ||
			slices.ContainsFunc(sc.dbs, func(o *app.Database) bool { return o.Refresh != nil && o.Refresh.From == db.ID }) ||
			slices.ContainsFunc(trash, func(e *store.TrashEntry) bool {
				if e.Kind != store.TrashApp {
					return false
				}
				x, err := e.App()
				return err != nil || links(x)
			}) {
			continue
		}
		if used, err := sc.s.linkedApps(db.ID); err == nil && !slices.ContainsFunc(used, func(id string) bool { return id != a.ID }) {
			out = append(out, db.ID)
		}
	}
	return out
}

// checkHost: the lowercase host an http or tcp check's target names.
func checkHost(target string) string {
	if u, err := url.Parse(target); err == nil && u.Host != "" {
		return strings.ToLower(u.Hostname())
	}
	if h, _, ok := strings.Cut(target, ":"); ok {
		return strings.ToLower(h)
	}
	return ""
}

// dbDeps: what depends on database db.
func (sc *impactScan) dbDeps(d *deleteImpact, db *app.Database, linked []string) {
	for _, id := range linked {
		d.dep("app", id, "uses it (a link or a ${{"+db.Name+".…}} reference)")
	}
	for _, o := range sc.apps {
		if o.Environment != db.Environment {
			continue
		}
		for _, sv := range o.Services {
			for _, dep := range sv.DependsOn {
				if dep.Database == db.Name {
					d.dep("app", o.ID, "service "+sv.Name+" waits for it to start (depends_on)")
				}
			}
		}
	}
	for _, o := range sc.dbs {
		if o.ID != db.ID && o.Refresh != nil && o.Refresh.From == db.ID {
			d.dep("addon", o.ID, "is refreshed from its backups: the refresh fails")
		}
	}
	sc.common(d, db.Environment, db.Name, "add-on")
}

// appVolumes: the names of an app's own volumes.
func appVolumes(a *app.App) []string {
	var out []string
	for _, sv := range a.Services {
		for _, v := range sv.OwnVolumes() {
			out = append(out, sv.Name+"/"+v.Name)
		}
	}
	return out
}

func (s *Server) pinnedCount(id string) int {
	b, err := s.store.GetPins(id)
	if err != nil || b == nil {
		return 0
	}
	return len(b.Pins)
}

// fates: what a delete destroys and keeps (trash: days in the trash, 0
// for a delete for good).
func (s *Server) fates(d *deleteImpact, what string, vols []string, backups bool, pinned, days int, purgeData bool) {
	if days > 0 {
		d.Trash = &impactTrash{Days: days, Until: time.Now().UTC().Add(time.Duration(days) * 24 * time.Hour)}
		d.Destroyed = append(d.Destroyed, "the running "+what+" stops and leaves the edge (restored from the trash, it deploys again)")
		d.Kept = append(d.Kept, fmt.Sprintf("everything else for %d %s in the trash: the record, env values, config files, volumes and backups", days, plural(days, "day")))
		if purgeData {
			d.Kept = append(d.Kept, "volumes are deleted when the trash entry is purged (purge_data)")
		}
		return
	}
	d.Destroyed = append(d.Destroyed, "the running "+what+" and its platform jobs (backups, cron, builds)",
		"its record, env values, config files, passwords and history: there is no undo")
	switch {
	case len(vols) > 0 && purgeData:
		d.Destroyed = append(d.Destroyed, "volumes (purge_data): "+strings.Join(vols, ", "))
	case len(vols) > 0:
		d.Kept = append(d.Kept, "volumes (data), found again by a new "+what+" of the same name: "+strings.Join(vols, ", "))
	}
	if backups {
		d.Kept = append(d.Kept, "backups already in the backup repository (no new ones are made)")
	}
	if pinned > 0 {
		d.Kept = append(d.Kept, fmt.Sprintf("%d pinned backup(s) in the repository (their notes go)", pinned))
	}
}

// monthlyCost: what the IDs cost per month at the cluster's prices (nil
// without prices).
func (s *Server) monthlyCost(ctx context.Context, project, env string, ids map[string]bool) *impactCost {
	rep, err := s.projectCosts(ctx, project, env)
	if err != nil || rep.Pricing == nil {
		return nil
	}
	c := &impactCost{Currency: rep.Pricing.Currency}
	for _, it := range rep.Items {
		if ids[it.ID] && it.Cost != nil {
			c.Monthly += it.Cost.Total
		}
	}
	return c
}

// appImpact: DELETE /api/apps/{name}?dry_run=true. rec is nil when only a
// trash entry exists.
func (s *Server) appImpact(w http.ResponseWriter, r *http.Request, id string, rec *app.App, purge, purgeData bool) {
	if rec == nil {
		s.trashImpact(w, r, store.TrashApp, id, purge, purgeData)
		return
	}
	d := newImpact("app", id)
	if rec.Project != "" {
		sc, err := s.impactScan(rec.Project)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		sc.appDeps(d, rec)
		d.Addons = sc.onlyAddons(rec)
	}
	days := 0
	if !purge && store.TrashPath(id) != "" {
		days = s.trashDays(rec.Project)
	}
	s.fates(d, "app", appVolumes(rec), rec.Backup != nil, s.pinnedCount(id), days, purgeData)
	if rec.Project != "" {
		d.Cost = s.monthlyCost(r.Context(), rec.Project, rec.Environment, map[string]bool{id: true})
	}
	s.writeImpact(w, r, d)
}

// trashImpact: the dry run of a delete of what is only in the trash
// (kind: store.TrashApp or store.TrashDB, as the route).
func (s *Server) trashImpact(w http.ResponseWriter, r *http.Request, trashKind, id string, purge, purgeData bool) {
	kind := kindNoun(trashKind)
	e, err := s.store.GetTrash(id)
	if err != nil || e.Kind != trashKind {
		httpErr(w, 404, fmt.Errorf("no %s %s", kind, id))
		return
	}
	d := newImpact(trashKind, id)
	if !purge {
		d.Refused = id + " is in the trash: restore it, or purge it (?purge=true)"
	}
	d.Destroyed = append(d.Destroyed, "the trashed "+kind+": its record, env values, config files, passwords and history")
	if e.PurgeData || purgeData {
		d.Destroyed = append(d.Destroyed, "its volumes")
	} else {
		d.Kept = append(d.Kept, "its volumes")
	}
	s.writeImpact(w, r, d)
}

// dbImpact: DELETE /api/addons/{name}?dry_run=true.
func (s *Server) dbImpact(w http.ResponseWriter, r *http.Request, db *app.Database, purge, purgeData bool) {
	d := newImpact("addon", db.ID)
	linked, err := s.linkedApps(db.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if len(linked) > 0 {
		d.Refused = "database is linked to: " + strings.Join(linked, ", ") + " (unlink it first)"
	}
	if db.Project != "" {
		sc, err := s.impactScan(db.Project)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		sc.dbDeps(d, db, linked)
	}
	days := 0
	if !purge && store.TrashPath(db.ID) != "" {
		days = s.trashDays(db.Project)
	}
	s.fates(d, "add-on", []string{db.VolumeName()}, db.Backup != nil, s.pinnedCount(db.ID), days, purgeData)
	if db.Project != "" {
		d.Cost = s.monthlyCost(r.Context(), db.Project, db.Environment, map[string]bool{db.ID: true})
	}
	s.writeImpact(w, r, d)
}

// envImpact: DELETE /api/projects/{project}/environments/{env}?dry_run=true.
// Everything in it is purged (the trash is skipped); what depends on it
// from outside the environment is listed.
func (s *Server) envImpact(w http.ResponseWriter, r *http.Request, p *app.Project, env string, refused string, purgeData bool) {
	d := newImpact("environment", p.Name+app.Sep+env)
	d.Refused = refused
	sc, err := s.impactScan(p.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	in := map[string]bool{}
	var vols []string
	backups, pinned := false, 0
	for _, a := range sc.apps {
		if a.Environment == env {
			in[a.ID] = true
			d.Contents = append(d.Contents, impactItem{Kind: "app", ID: a.ID})
			for _, v := range appVolumes(a) {
				vols = append(vols, a.Name+":"+v)
			}
			backups = backups || a.Backup != nil
			pinned += s.pinnedCount(a.ID)
		}
	}
	for _, db := range sc.dbs {
		if db.Environment == env {
			in[db.ID] = true
			d.Contents = append(d.Contents, impactItem{Kind: "addon", ID: db.ID})
			vols = append(vols, db.VolumeName())
			backups = backups || db.Backup != nil
			pinned += s.pinnedCount(db.ID)
		}
	}
	// Dependents from outside: each item's, without those inside.
	all := newImpact("", "")
	for _, a := range sc.apps {
		if in[a.ID] {
			sc.appDeps(all, a)
		}
	}
	for _, db := range sc.dbs {
		if in[db.ID] {
			sc.dbDeps(all, db, nil)
		}
	}
	for _, x := range all.Dependents {
		if !in[x.ID] {
			d.dep(x.Kind, x.ID, x.Detail)
		}
	}
	if pl := p.Pipeline; !pl.Empty() && slices.ContainsFunc(pl.Stages, func(st app.PipelineStage) bool { return st.Environment == env }) {
		d.dep("pipeline", p.Name, "the release pipeline has a stage "+env+": change the pipeline first")
	}
	d.Destroyed = append(d.Destroyed, fmt.Sprintf("%d app(s) and %d add-on(s), past the trash: there is no undo", countKind(d.Contents, "app"), countKind(d.Contents, "addon")),
		"the environment's env groups, trash entries and schedules")
	switch {
	case len(vols) > 0 && purgeData:
		d.Destroyed = append(d.Destroyed, "volumes (purge_data): "+strings.Join(vols, ", "))
	case len(vols) > 0:
		d.Kept = append(d.Kept, "volumes (data): "+strings.Join(vols, ", "))
	}
	if backups {
		d.Kept = append(d.Kept, "backups already in the backup repository")
	}
	if pinned > 0 {
		d.Kept = append(d.Kept, fmt.Sprintf("%d pinned backup(s) in the repository", pinned))
	}
	d.Cost = s.monthlyCost(r.Context(), p.Name, env, in)
	s.writeImpact(w, r, d)
}

// projectImpact: DELETE /api/projects/{project}?dry_run=true. A project
// is deleted only when empty: its apps and databases are listed.
func (s *Server) projectImpact(w http.ResponseWriter, r *http.Request, name string) {
	d := newImpact("project", name)
	apps, dbs, err := s.contents(name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, l := range apps {
		for _, id := range l {
			d.Contents = append(d.Contents, impactItem{Kind: "app", ID: id})
		}
	}
	for _, l := range dbs {
		for _, id := range l {
			d.Contents = append(d.Contents, impactItem{Kind: "addon", ID: id})
		}
	}
	slices.SortFunc(d.Contents, func(a, b impactItem) int { return strings.Compare(a.Kind+a.ID, b.Kind+b.ID) })
	if len(d.Contents) > 0 {
		d.Refused = fmt.Sprintf("project is not empty: %d app(s) and %d add-on(s) (delete its environments or them first)",
			countKind(d.Contents, "app"), countKind(d.Contents, "addon"))
	}
	d.Destroyed = append(d.Destroyed, "the project's settings, environments, env groups and trash",
		"its GitOps link, signing key, webhooks, domain claims, log drains, certificates, dashboards and badges",
		"its uptime checks, status pages, alert rules, on-call setup, image watches, CI trust rules and secret stores")
	if g, err := s.store.GetGitOps(name); err == nil && g.Config.Mode == "apply" {
		d.dep("gitops", name, "the project follows "+cmpTitle(g.Config.URL, g.Config.Repo)+": the link goes with it")
	}
	s.writeImpact(w, r, d)
}

func countKind(items []impactItem, kind string) int {
	n := 0
	for _, it := range items {
		if it.Kind == kind {
			n++
		}
	}
	return n
}
