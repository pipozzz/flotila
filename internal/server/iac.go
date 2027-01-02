package server

// Infrastructure as code: a project described in one file (flotila.yaml),
// exported from the running state, planned against it and applied.
//
//	project: sites
//	description: Customer blogs
//	previews: {from: staging, domain: preview.example.com}
//	env_groups:
//	  mail: {env: {SMTP_HOST: smtp.example.com, SMTP_PASSWORD: null}}
//	environments:
//	  production:
//	    env_groups:
//	      stripe: {description: Live keys, env: {STRIPE_KEY: null}}
//	    databases:
//	      db: {kind: postgres, backup: {schedule: "0 3 * * *"}}
//	    apps:
//	      blog:
//	        image: ghost:5.120
//	        env: {url: https://blog.example.com, mail__password: null}
//	        databases: [{db: db}]
//	        env_groups: [mail, stripe]
//	        services: [{name: web, port: 2368, domains: [blog.example.com]}]
//	        notes: "Runbook: ..."
//	dashboards:
//	  overview: {title: Overview, range: 6h, panels: [{kind: app_metric, environment: production, app: blog, chart: requests, x: 0, y: 0, w: 6, h: 4}]}
//	checks:
//	  blog: {target: https://blog.example.com, interval_seconds: 60}
//	alerts:
//	  blog-slow: {kind: latency_high, threshold: 800, for_seconds: 300, app: blog, environment: production}
//
// The file is the whole truth for what it names: a field left out is empty
// (not "keep"), except that secrets are never exported, so an env value (of
// an app or an env group) or a backup source written as null keeps the
// current value. Apply goes through the normal handlers (validation, roles,
// audit log).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/compose"
	"github.com/pipozzz/flotila/internal/dockerrun"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// The file's types live in app: the compose importer writes them too.
type (
	iacDoc = app.ProjectFile
	iacEnv = app.EnvironmentFile
)

// change is one step of a plan.
type change struct {
	Kind   string   `json:"kind"`   // project | database | env_group | app | notes | dashboard | check | alert
	ID     string   `json:"id"`     // project name, database/app ID, or env group (groupID)
	Action string   `json:"action"` // create | update | delete
	Fields []string `json:"fields,omitempty"`
	Error  string   `json:"error,omitempty"` // apply: what failed
	Done   bool     `json:"done,omitempty"`
	// Approval: apply in a protected environment: the change waits for
	// this approval instead of being applied.
	Approval string `json:"approval,omitempty"`
	// Policy: what the change breaks (deny: apply fails there; warn).
	Policy *app.Violations `json:"policy,omitempty"`
	// ETag: the record's when planned (an update or delete of a project,
	// database or app), part of the plan's ETag: a record changed since
	// the plan (even in fields the file does not set) fails the apply's
	// If-Match. Not part of the plan ID.
	ETag string `json:"etag,omitempty"`

	body  any           // what apply sends
	group *app.EnvGroup // env_group: which one
	route string        // notes: "/api/apps/" or "/api/addons/"
	env   string        // app: its environment and name in the file
	name  string
}

type plan struct {
	Project string   `json:"project"`
	Changes []change `json:"changes"`
	Notes   []string `json:"notes,omitempty"`
	ID      string   `json:"plan_id"` // hash of the changes; apply can insist on it
	// ETag: the plan ID and the ETags of the records it changes; apply
	// with If-Match: <etag> answers 412 when any of them moved on.
	ETag string `json:"etag"`
}

// readDoc accepts YAML or JSON, or {"file": the YAML, "vars": {NAME: value}}:
// the file's ${NAME} are then filled in, as the CLI does from its
// environment (the plan page asks for them).
func readDoc(r *http.Request, w http.ResponseWriter) (*iacDoc, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var in struct {
		File string            `json:"file"`
		Vars map[string]string `json:"vars"`
	}
	if json.Unmarshal(raw, &in) != nil || in.File == "" {
		return parseDoc(raw)
	}
	js, missing, err := yamlx.Fill([]byte(in.File), func(k string) (string, bool) { v, ok := in.Vars[k]; return v, ok })
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("the file asks for values: %s", strings.Join(missing, ", "))
	}
	return parseDoc(js)
}

// exportProject: GET /api/projects/{project}/export[?format=json]
func (s *Server) exportProject(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("project")
	p, err := s.store.GetProject(name)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(name)) {
		httpErr(w, 404, store.ErrNotFound)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	apps, dbs, err := s.state(name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	doc := projectDoc(p)
	groups, err := s.store.ListEnvGroups(name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	groupsOf := func(env string) map[string]any {
		out := map[string]any{}
		for _, g := range groups {
			if g.Environment == env {
				out[g.Name] = exportGroup(g)
			}
		}
		return out
	}
	if gs := groupsOf(""); len(gs) > 0 {
		doc["env_groups"] = gs
	}
	envs := map[string]any{}
	for _, e := range p.Environments {
		if isPreview(e) {
			continue
		}
		env := map[string]any{}
		if gs := groupsOf(e); len(gs) > 0 {
			env["env_groups"] = gs
		}
		ad, dd := map[string]any{}, map[string]any{}
		for _, d := range dbs {
			if d.Environment == e {
				c := canonDB(d)
				if n, err := s.store.GetNote(d.ID); err == nil && n.Text != "" {
					c["notes"] = n.Text
				}
				dd[d.Name] = c
			}
		}
		for _, a := range apps {
			if a.Environment == e {
				c := canonApp(a, "")
				for k := range a.Env {
					c["env"].(map[string]any)[k] = nil // secrets stay on the server
				}
				for _, sv := range c["services"].([]any) { // a service's env too
					if env, ok := sv.(map[string]any)["env"].(map[string]any); ok {
						for k := range env {
							env[k] = nil
						}
					}
				}
				if b, ok := c["backup"].(map[string]any); ok && b["kind"] != app.BackupVolumes {
					b["source"] = nil
				}
				if n, err := s.store.GetNote(a.ID); err == nil && n.Text != "" {
					c["notes"] = n.Text
				}
				ad[a.Name] = c
			}
		}
		if len(dd) > 0 {
			env["addons"] = dd
		}
		if len(ad) > 0 {
			env["apps"] = ad
		}
		if rec, err := s.store.GetEnvSchedule(name, e); err == nil {
			env["schedule"] = norm(&rec.Schedule)
		} else if !errors.Is(err, store.ErrNotFound) {
			httpErr(w, 500, err)
			return
		}
		envs[e] = env
	}
	doc["environments"] = envs
	if ds, err := s.exportDashboards(name); err != nil {
		httpErr(w, 500, err)
		return
	} else if len(ds) > 0 {
		doc["dashboards"] = ds
	}
	if err := s.exportWatching(r, name, doc); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.exportPages(r, name, doc); err != nil {
		httpErr(w, 500, err)
		return
	}
	js, err := json.Marshal(doc)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if r.URL.Query().Get("format") == "json" {
		w.Header().Set("Content-Type", "application/json")
		w.Write(js)
		return
	}
	out, err := yamlx.FromJSON(js)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	w.Header().Set("Content-Type", "application/yaml")
	fmt.Fprintf(w, "# flotila project %s: flotila plan / flotila apply.\n# null env values (of apps and env groups), backup sources and secret files without content keep the current (secret) value.\n", p.Name)
	w.Write(out)
}

// projectDoc is a project's own settings as the file has them (no
// environments, env groups, dashboards or other named lists).
func projectDoc(p *app.Project) map[string]any {
	doc := map[string]any{"project": p.Name}
	if p.Description != "" {
		doc["description"] = p.Description
	}
	if p.Previews != nil {
		doc["previews"] = p.Previews
	}
	if len(p.Protected) > 0 {
		doc["protected"] = p.Protected
	}
	if len(p.Freezes) > 0 {
		doc["freezes"] = p.Freezes
	}
	if len(p.Policies) > 0 {
		doc["policies"] = p.Policies
	}
	if p.Budget != nil {
		doc["budget"] = p.Budget
	}
	if p.Terminal != nil {
		doc["terminal"] = p.Terminal
	}
	if p.Quota != nil {
		doc["quota"] = p.Quota
	}
	if p.TrashDays != nil {
		doc["trash_days"] = *p.TrashDays
	}
	if !p.Logs.Empty() {
		doc["logs"] = p.Logs
	}
	if p.IdleDays != nil {
		doc["idle_days"] = *p.IdleDays
	}
	if p.Backups != nil {
		doc["backups"] = p.Backups
	}
	if p.Secrets != nil {
		doc["secrets"] = p.Secrets
	}
	if p.Signatures != nil {
		sp := *p.Signatures
		sp.PublicKey = "" // the cluster's own
		doc["signatures"] = &sp
	}
	if p.Access != nil {
		doc["access"] = p.Access
	}
	if p.Digest != nil {
		doc["digest"] = p.Digest
	}
	if p.Pipeline != nil {
		doc["pipeline"] = p.Pipeline
	}
	if p.Costs != nil {
		doc["costs"] = p.Costs
	}
	if p.Builds != nil {
		doc["builds"] = p.Builds
	}
	return doc
}

// dropEmptySettings clears the project settings that say {} (removed).
func dropEmptySettings(p *app.Project) {
	if p.Budget.Empty() {
		p.Budget = nil
	}
	if p.Terminal != nil && *p.Terminal == (app.TerminalPolicy{}) {
		p.Terminal = nil
	}
	if sp := p.Signatures; sp != nil && !sp.Require && !sp.SignBuilds && len(sp.Keys) == 0 && len(sp.Environments) == 0 {
		p.Signatures = nil // as putProject
	}
	if p.Access != nil && *p.Access == (app.AccessPolicy{}) {
		p.Access = nil
	}
	if p.Digest != nil && p.Digest.Frequency == "" && len(p.Digest.Channels) == 0 {
		p.Digest = nil
	}
	if p.Pipeline.Empty() {
		p.Pipeline = nil
	}
	if p.Costs.Empty() {
		p.Costs = nil
	}
	if p.Builds.Empty() {
		p.Builds = nil
	}
}

func isPreview(env string) bool { return strings.HasPrefix(env, "pr-") || app.IsBranchPreviewEnv(env) }

// state returns the project's apps and databases by ID.
func (s *Server) state(project string) (map[string]*app.App, map[string]*app.Database, error) {
	apps, dbs := map[string]*app.App{}, map[string]*app.Database{}
	ids, err := s.store.List()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range ids {
		if a, err := s.store.Get(id); err == nil && a.Project == project {
			apps[a.ID] = a
		}
	}
	if ids, err = s.store.ListDBs(); err != nil {
		return nil, nil, err
	}
	for _, id := range ids {
		if d, err := s.store.GetDB(id); err == nil && d.Project == project {
			dbs[d.ID] = d
		}
	}
	return apps, dbs, nil
}

// canonApp is the comparable (and exported) form of an app. token is the
// stored git token, compared but never shown.
func canonApp(a *app.App, token string) map[string]any {
	c := map[string]any{}
	if a.Source == nil {
		c["image"] = a.Image
	} else {
		src := *a.Source
		src.Token = ""
		c["source"] = src
		if token != "" {
			c["source.token"] = token
		}
	}
	env := map[string]any{}
	for k, v := range a.Env {
		env[k] = v
	}
	c["env"] = env
	if a.Backup != nil {
		bk := map[string]any{"kind": a.Backup.Kind, "schedule": a.Backup.Schedule, "keep_daily": a.Backup.KeepDaily}
		if a.Backup.Kind != app.BackupVolumes {
			bk["source"] = a.Backup.Source
		}
		if a.Backup.Drill != nil {
			bk["drill"] = map[string]any{"schedule": a.Backup.Drill.Schedule}
		}
		c["backup"] = bk
	}
	links := []map[string]any{}
	for _, l := range a.Databases {
		_, _, name := splitID(l.DB)
		m := map[string]any{"addon": name}
		if l.Env != "" && l.Env != app.Kinds[l.Kind].EnvVar {
			m["env"] = l.Env
		}
		if len(l.EnvParts) > 0 {
			m["env_parts"] = l.EnvParts
		}
		if l.Replica {
			m["replica"] = true
		}
		if l.Pooled {
			m["pooled"] = true
		}
		if l.Role != "" && (l.Database == "" || l.Role != "owner") {
			m["role"] = l.Role
		}
		if l.Database != "" { // its owner unless a role says otherwise
			m["database"] = l.Database
		}
		links = append(links, m)
	}
	if len(links) > 0 {
		c["addons"] = links
	}
	var svcs []any
	b, _ := json.Marshal(a.Services)
	json.Unmarshal(b, &svcs)
	// Config files: a secret one by its content's hash only (never
	// exported), the others by their content.
	for _, sv := range svcs {
		sm, _ := sv.(map[string]any)
		files, _ := sm["files"].([]any)
		for _, f := range files {
			if fm, ok := f.(map[string]any); ok {
				if fm["secret"] == true {
					delete(fm, "content")
				} else {
					delete(fm, "content_sha256")
				}
			}
		}
	}
	c["services"] = svcs
	if len(a.Labels) > 0 {
		c["labels"] = a.Labels
	}
	if len(a.Release) > 0 {
		c["release"] = a.Release
	}
	if len(a.EnvGroups) > 0 {
		c["env_groups"] = a.EnvGroups
	}
	if len(a.SecretKeys) > 0 {
		c["secret_keys"] = a.SecretKeys
	}
	if len(a.NotSecretKeys) > 0 {
		c["not_secret_keys"] = a.NotSecretKeys
	}
	if len(a.EnvSchema) > 0 {
		var sch map[string]any
		b, _ := json.Marshal(a.EnvSchema)
		json.Unmarshal(b, &sch)
		c["env_schema"] = sch
	}
	if len(a.Cron) > 0 {
		var cron []any
		b, _ := json.Marshal(a.Cron)
		json.Unmarshal(b, &cron)
		c["cron"] = cron
	}
	return c
}

func canonDB(d *app.Database) map[string]any {
	c := map[string]any{"kind": d.Kind, "version": d.Version, "cpu": d.CPU, "memory_mb": d.MemoryMB}
	if d.Backup != nil {
		c["backup"] = d.Backup
	}
	if len(d.Extensions) > 0 {
		c["extensions"] = d.Extensions
	}
	if len(d.PGExtensions) > 0 {
		c["pg_extensions"] = d.PGExtensions
	}
	n := d.Replicas
	if d.Move != nil {
		n -= d.Move.Temp // replicas for the time of a move
	}
	if n > 0 {
		c["replicas"] = n
	}
	if d.Pooler != nil {
		c["pooler"] = d.Pooler
	}
	if d.Failover != nil {
		c["failover"] = d.Failover
	}
	if d.Rotate != nil {
		c["rotate"] = d.Rotate
	}
	if d.Redis != nil {
		c["redis"] = d.Redis
	}
	if d.Profile != nil {
		c["profile"] = d.Profile
	}
	if d.Maintenance != nil {
		c["maintenance"] = d.Maintenance
	}
	if d.Refresh != nil {
		c["refresh"] = d.Refresh
	}
	if d.Updates != nil {
		c["updates"] = d.Updates
	}
	if len(d.Params) > 0 {
		c["params"] = d.Params
	}
	if !d.Placement.Empty() {
		c["placement"] = d.Placement
	}
	return c
}

// exportGroup is an env group as the file has it: keys, values null.
func exportGroup(g *app.EnvGroup) map[string]any {
	c := map[string]any{}
	if g.Description != "" {
		c["description"] = g.Description
	}
	env := map[string]any{}
	for k := range g.Env {
		env[k] = nil // secrets stay on the server
	}
	if len(env) > 0 {
		c["env"] = env
	}
	return c
}

func canonGroup(g *app.EnvGroup) map[string]any {
	env := map[string]any{}
	for k, v := range g.Env {
		env[k] = v
	}
	return map[string]any{"description": g.Description, "env": env}
}

// groupID names an env group in a plan: project/name (project-wide) or
// project/environment/name.
func groupID(project, env, name string) string {
	if env == "" {
		return project + "/" + name
	}
	return project + "/" + env + "/" + name
}

// desiredGroup is the env group the file describes; a null value keeps
// the current one.
func desiredGroup(f app.EnvGroupFile, cur *app.EnvGroup, project, env, name string) (*app.EnvGroup, error) {
	g := &app.EnvGroup{Project: project, Environment: env, Name: name, Description: f.Description, Env: map[string]string{}}
	for _, k := range slices.Sorted(maps.Keys(f.Env)) {
		switch v := f.Env[k].(type) {
		case nil:
			if cur == nil || !hasKey(cur.Env, k) {
				return nil, fmt.Errorf("env %s: null keeps the current value, but there is none; set it (for example from ${%s} in the CLI)", k, k)
			}
			g.Env[k] = cur.Env[k]
		case string:
			g.Env[k] = v
		case map[string]any, []any:
			return nil, fmt.Errorf("env %s: a value is text, not a map or a list", k)
		default:
			g.Env[k] = fmt.Sprint(v) // numbers and booleans in YAML
		}
	}
	return g, g.Validate()
}

func splitID(id string) (project, env, name string) {
	parts := strings.Split(id, app.Sep)
	if len(parts) != 3 {
		return "", "", id
	}
	return parts[0], parts[1], parts[2]
}

// diff lists the fields that differ: services by name and field, env by key.
func diff(old, new map[string]any) []string {
	var out []string
	keys := slices.Sorted(maps.Keys(merge(old, new)))
	for _, k := range keys {
		ov, nv := norm(old[k]), norm(new[k])
		switch k {
		case "env", "params":
			om, _ := ov.(map[string]any)
			nm, _ := nv.(map[string]any)
			for _, ek := range slices.Sorted(maps.Keys(merge(om, nm))) {
				if !reflect.DeepEqual(om[ek], nm[ek]) {
					out = append(out, k+"."+ek)
				}
			}
		case "services":
			byName := func(v any) map[string]any {
				m := map[string]any{}
				l, _ := v.([]any)
				for _, x := range l {
					if sm, ok := x.(map[string]any); ok {
						m[fmt.Sprint(sm["name"])] = sm
					}
				}
				return m
			}
			om, nm := byName(ov), byName(nv)
			for _, n := range slices.Sorted(maps.Keys(merge(om, nm))) {
				o, ok1 := om[n].(map[string]any)
				nn, ok2 := nm[n].(map[string]any)
				switch {
				case !ok1:
					out = append(out, "services."+n+" (new)")
				case !ok2:
					out = append(out, "services."+n+" (removed)")
				default:
					for _, f := range slices.Sorted(maps.Keys(merge(o, nn))) {
						if f == "env" { // by key, like the app's env
							oe, _ := norm(o[f]).(map[string]any)
							ne, _ := norm(nn[f]).(map[string]any)
							for _, ek := range slices.Sorted(maps.Keys(merge(oe, ne))) {
								if !reflect.DeepEqual(oe[ek], ne[ek]) {
									out = append(out, "services."+n+".env."+ek)
								}
							}
							continue
						}
						if !reflect.DeepEqual(o[f], nn[f]) {
							out = append(out, "services."+n+"."+f)
						}
					}
				}
			}
		case "source.token":
			if !reflect.DeepEqual(ov, nv) && nv != nil {
				out = append(out, "source.token")
			}
		default:
			if !reflect.DeepEqual(ov, nv) {
				out = append(out, k)
			}
		}
	}
	return out
}

func merge[V any](a, b map[string]V) map[string]V {
	m := map[string]V{}
	maps.Copy(m, a)
	maps.Copy(m, b)
	return m
}

// norm makes values comparable: JSON round trip (structs → maps, ints →
// float64), empty maps and lists → nil.
func norm(v any) any {
	b, _ := json.Marshal(v)
	var out any
	json.Unmarshal(b, &out)
	switch x := out.(type) {
	case map[string]any:
		if len(x) == 0 {
			return nil
		}
	case []any:
		if len(x) == 0 {
			return nil
		}
	}
	return out
}

// makePlan compares the document with the running state.
func (s *Server) makePlan(r *http.Request, d *iacDoc, prune bool) (*plan, error) {
	id := who(r)
	if !id.sees(d.Project) {
		return nil, fmt.Errorf("project %s: not allowed", d.Project)
	}
	admin := id.roleIn(d.Project).Allows(auth.Admin)
	pl := &plan{Project: d.Project, Changes: []change{}}
	// Sealed env values open first: everything below sees plain values.
	nSealed, sealIDs, err := openSealed(d, s.store.SealKeys)
	if err != nil {
		return nil, err
	}
	if nSealed > 0 {
		pl.Notes = append(pl.Notes, openSealedNote(nSealed, sealIDs))
	}
	old, err := s.store.GetProject(d.Project)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	// Project: environments are added, never removed (that deletes data:
	// DELETE /api/projects/{p}/environments/{e}).
	envs := slices.Sorted(maps.Keys(d.Environments))
	want := app.Project{Name: d.Project, Description: d.Description, Previews: d.Previews, Protected: d.Protected, Freezes: d.Freezes, Policies: d.Policies, Budget: d.Budget, Terminal: d.Terminal, Quota: d.Quota, TrashDays: d.TrashDays, Logs: d.Logs, IdleDays: d.IdleDays, Backups: d.Backups, Secrets: d.Secrets,
		Signatures: d.Signatures, Access: d.Access, Digest: d.Digest, Pipeline: d.Pipeline, Costs: d.Costs, Builds: d.Builds}
	if want.Signatures != nil {
		sp := *want.Signatures
		sp.PublicKey = "" // the cluster's own
		want.Signatures = &sp
	}
	if want.Quota != nil { // {} removes it (sent as {}: omitted would keep it)
		if err := want.Quota.Validate(); err != nil {
			return nil, err
		}
	}
	quotaChanged := false
	want.Budget.Normalize()
	if want.Previews != nil && want.Previews.Max == 0 {
		want.Previews.Max = 5
	}
	if want.Previews != nil && len(want.Previews.Branches) > 0 && want.Previews.MaxBranches == 0 {
		want.Previews.MaxBranches = app.DefaultMaxBranches
	}
	if old == nil {
		dropEmptySettings(&want)
		want.Environments = envs
		if err := want.Validate(); err != nil {
			return nil, err
		}
		pl.Changes = append(pl.Changes, change{Kind: "project", ID: d.Project, Action: "create", body: want})
	} else {
		if old.IsArchived() {
			pl.Notes = append(pl.Notes, fmt.Sprintf("project %s is archived: applying is refused until it is unarchived (POST /api/projects/%s/unarchive)", d.Project, d.Project))
		}
		want.Environments = slices.Clone(old.Environments)
		var fields []string
		for _, e := range envs {
			if !slices.Contains(want.Environments, e) {
				want.Environments = append(want.Environments, e)
				fields = append(fields, "environments+"+e)
			}
		}
		for _, e := range old.Environments {
			if _, ok := d.Environments[e]; !ok && !isPreview(e) {
				pl.Notes = append(pl.Notes, fmt.Sprintf("environment %s is not in the file; it is kept (delete it with DELETE /api/projects/%s/environments/%s)", e, d.Project, e))
			}
		}
		if old.Description != want.Description {
			fields = append(fields, "description")
		}
		if !reflect.DeepEqual(norm(old.Previews), norm(want.Previews)) {
			fields = append(fields, "previews")
		}
		if d.Protected == nil {
			want.Protected = old.Protected // omitted: kept
		} else if !reflect.DeepEqual(norm(old.Protected), norm(want.Protected)) {
			fields = append(fields, "protected")
		}
		for i := range want.Freezes {
			want.Freezes[i].From, want.Freezes[i].Until = want.Freezes[i].From.UTC(), want.Freezes[i].Until.UTC()
		}
		if d.Freezes == nil {
			want.Freezes = old.Freezes // omitted: kept
		} else if !reflect.DeepEqual(norm(old.Freezes), norm(want.Freezes)) {
			fields = append(fields, "freezes")
		}
		if d.Policies == nil {
			want.Policies = old.Policies // omitted: kept
		} else if !reflect.DeepEqual(norm(old.Policies), norm(want.Policies)) {
			fields = append(fields, "policies")
		}
		// Omitted: kept; {} removes it (sent as {}: the PUT keeps what is
		// missing), so it is compared as nothing.
		left := want
		dropEmptySettings(&left)
		setting := func(name string, omitted bool, old, left any, keep func()) {
			if omitted {
				keep()
			} else if !reflect.DeepEqual(norm(old), norm(left)) {
				fields = append(fields, name)
			}
		}
		setting("budget", d.Budget == nil, old.Budget, left.Budget, func() { want.Budget = old.Budget })
		setting("terminal", d.Terminal == nil, old.Terminal, left.Terminal, func() { want.Terminal = old.Terminal })
		setting("access", d.Access == nil, old.Access, left.Access, func() { want.Access = old.Access })
		setting("digest", d.Digest == nil, old.Digest, left.Digest, func() { want.Digest = old.Digest })
		setting("pipeline", d.Pipeline == nil, old.Pipeline, left.Pipeline, func() { want.Pipeline = old.Pipeline })
		setting("costs", d.Costs == nil, old.Costs, left.Costs, func() { want.Costs = old.Costs })
		setting("builds", d.Builds == nil, old.Builds, left.Builds, func() { want.Builds = old.Builds })
		oldSigs := old.Signatures
		if oldSigs != nil {
			sp := *oldSigs
			sp.PublicKey = "" // the cluster's own
			oldSigs = &sp
		}
		setting("signatures", d.Signatures == nil, oldSigs, left.Signatures, func() { want.Signatures = old.Signatures })
		if want.TrashDays != nil && *want.TrashDays == app.DefaultTrashDays {
			want.TrashDays = nil // the default
		}
		if d.TrashDays == nil {
			want.TrashDays = old.TrashDays // omitted: kept
		} else if !reflect.DeepEqual(old.TrashDays, want.TrashDays) {
			fields = append(fields, "trash_days")
		}
		if d.Logs == nil {
			want.Logs = old.Logs // omitted: kept
		} else {
			if want.Logs.Empty() {
				want.Logs = &app.ProjectLogs{} // {} removes them (sent as {}: nil would keep them)
			}
			if !reflect.DeepEqual(norm(old.Logs), norm(want.Logs)) && !(old.Logs.Empty() && want.Logs.Empty()) {
				fields = append(fields, "logs")
			}
		}
		if want.IdleDays != nil && *want.IdleDays == app.DefaultIdleDays {
			want.IdleDays = nil // the default
		}
		if d.IdleDays == nil {
			want.IdleDays = old.IdleDays // omitted: kept
		} else if !reflect.DeepEqual(old.IdleDays, want.IdleDays) {
			fields = append(fields, "idle_days")
		}
		if d.Backups == nil {
			want.Backups = old.Backups // omitted: kept
		} else if !reflect.DeepEqual(norm(old.Backups), norm(want.Backups)) && !(old.Backups == nil && *want.Backups == (app.BackupPolicy{})) {
			fields = append(fields, "backups") // {} removes them (the PUT's rule)
		}
		if d.Secrets == nil {
			want.Secrets = old.Secrets // omitted: kept
		} else if !reflect.DeepEqual(norm(old.Secrets), norm(want.Secrets)) && !(old.Secrets == nil && want.Secrets.Empty()) {
			fields = append(fields, "secrets") // {} removes it (the PUT's rule)
		}
		if d.Quota == nil {
			want.Quota = old.Quota // omitted: kept
		} else if (old.Quota == nil || old.Quota.Empty()) != want.Quota.Empty() || (old.Quota != nil && *old.Quota != *want.Quota) {
			fields = append(fields, "quota")
			quotaChanged = true
		}
		left = want
		dropEmptySettings(&left)
		if err := left.Validate(); err != nil {
			return nil, err
		}
		if len(fields) > 0 {
			pl.Changes = append(pl.Changes, change{Kind: "project", ID: d.Project, Action: "update", Fields: fields, body: want})
		}
	}
	if len(pl.Changes) > 0 && !admin {
		return nil, errors.New("creating or changing a project needs the admin role")
	}
	if quotaChanged && !id.global().Allows(auth.Admin) {
		return nil, errors.New("quota: only a global admin can change it")
	}
	// Policies the file's apps and databases are checked against: the
	// global ones and the project's as the file leaves them.
	policies, err := s.store.GlobalPolicies()
	if err != nil {
		return nil, err
	}
	policies = s.withSizeDefs(app.ForProject(policies, d.Project, want.Policies), d.Project)
	violations := func(v app.Violations) *app.Violations {
		if v.Empty() {
			return nil
		}
		return &v
	}

	apps, dbs, err := s.state(d.Project)
	if err != nil {
		return nil, err
	}
	kinds := map[string]string{} // database ID → kind, for link defaults
	appAt, dbAt := map[string]*app.App{}, map[string]*app.Database{}
	for _, a := range apps {
		appAt[a.Environment+"/"+a.Name] = a
	}
	for _, db := range dbs {
		dbAt[db.Environment+"/"+db.Name] = db
	}
	dbIDs := map[string]string{} // env/name → database ID, existing or to be created

	wantNotes := fileNotes{}

	// Databases.
	for _, e := range envs {
		for _, n := range slices.Sorted(maps.Keys(d.Environments[e].Databases)) {
			dbID := app.MakeID(d.Project, e, n)
			cur, exists := dbAt[e+"/"+n]
			if exists {
				dbID = cur.ID
			}
			dbIDs[e+"/"+n] = dbID
			if err := wantNotes.take(d.Environments[e].Databases[n], "addon", dbID); err != nil {
				return nil, fmt.Errorf("database %s/%s: %w", e, n, err)
			}
			entry := d.Environments[e].Databases[n]
			if ks := append(keysOutside(reflect.TypeFor[app.Database](), "", entry), nestedOutside(reflect.TypeFor[app.Database](), "", entry)...); len(ks) > 0 {
				pl.Notes = append(pl.Notes, "add-on "+dbID+": unknown field "+strings.Join(ks, ", ")+" (ignored)")
			}
			var want app.Database
			if err := remarshal(d.Environments[e].Databases[n], &want); err != nil {
				return nil, fmt.Errorf("database %s/%s: %w", e, n, err)
			}
			want.ID, want.Name, want.Project, want.Environment = dbID, n, d.Project, e
			want.Defaults()
			if err := want.Validate(); err != nil {
				return nil, fmt.Errorf("database %s/%s: %w", e, n, err)
			}
			kinds[dbID] = want.Kind
			body := d.Environments[e].Databases[n]
			body["project"], body["environment"], body["name"] = d.Project, e, n
			if exists {
				if cur.Kind != want.Kind {
					return nil, fmt.Errorf("database %s/%s: kind cannot change (%s → %s)", e, n, cur.Kind, want.Kind)
				}
				if want.Placement == nil { // omitted keeps it, as in a PUT
					want.Placement = cur.Placement
				}
				if f := diff(canonDB(cur), canonDB(&want)); len(f) > 0 {
					pl.Changes = append(pl.Changes, change{Kind: "addon", ID: dbID, Action: "update", Fields: f, body: body, Policy: violations(s.planDBViolations(policies, &want, cur))})
					if slices.ContainsFunc(f, func(x string) bool { return strings.HasPrefix(x, "params.") }) {
						pl.Notes = append(pl.Notes, "database "+dbID+": changing params restarts it (a few seconds without connections)")
					}
				}
			} else {
				if _, ok := appAt[e+"/"+n]; ok {
					return nil, fmt.Errorf("database %s/%s: an app has this name", e, n)
				}
				if err := s.defaultDBPool(&want); err != nil {
					return nil, err
				}
				pl.Changes = append(pl.Changes, change{Kind: "addon", ID: dbID, Action: "create", body: body, Policy: violations(s.planDBViolations(policies, &want, nil))})
				if want.Backup == nil && !app.Kinds[want.Kind].NoBackup {
					pl.Notes = append(pl.Notes, "add-on "+dbID+`: no backups (add backup: {schedule: "0 3 * * *"} for one a night)`)
				}
			}
		}
	}
	for id, db := range dbs {
		if _, ok := kinds[id]; !ok {
			kinds[id] = db.Kind
		}
		if _, ok := dbIDs[db.Environment+"/"+db.Name]; !ok {
			dbIDs[db.Environment+"/"+db.Name] = id
		}
	}

	// Env groups: written before the apps (an app's env_groups must exist),
	// deleted after them (a group in use cannot be deleted).
	curGroups, err := s.store.ListEnvGroups(d.Project)
	if err != nil {
		return nil, err
	}
	groupAt := map[string]*app.EnvGroup{} // "env/name", env "" = project-wide
	for _, g := range curGroups {
		groupAt[g.Environment+"/"+g.Name] = g
	}
	fileGroups := map[string]app.EnvGroupFile{}
	for n, g := range d.EnvGroups {
		fileGroups["/"+n] = g
	}
	for _, e := range envs {
		for n, g := range d.Environments[e].EnvGroups {
			fileGroups[e+"/"+n] = g
		}
	}
	for _, k := range slices.Sorted(maps.Keys(fileGroups)) {
		env, name, _ := strings.Cut(k, "/")
		cur := groupAt[k]
		gid := groupID(d.Project, env, name)
		want, err := desiredGroup(fileGroups[k], cur, d.Project, env, name)
		if err != nil {
			return nil, fmt.Errorf("env group %s: %w", gid, err)
		}
		c := change{Kind: "env_group", ID: gid, Action: "create", group: want,
			body: map[string]any{"description": want.Description, "env": want.Env}}
		if cur != nil {
			if c.Fields = diff(canonGroup(cur), canonGroup(want)); len(c.Fields) == 0 {
				continue
			}
			c.Action = "update"
		}
		pl.Changes = append(pl.Changes, c)
	}

	// Apps.
	appStart := len(pl.Changes)
	for _, e := range envs {
		for _, n := range slices.Sorted(maps.Keys(d.Environments[e].Apps)) {
			appID := app.MakeID(d.Project, e, n)
			cur := appAt[e+"/"+n]
			if cur != nil {
				appID = cur.ID
			}
			if err := wantNotes.take(d.Environments[e].Apps[n], "app", appID); err != nil {
				return nil, fmt.Errorf("app %s/%s: %w", e, n, err)
			}
			entry := d.Environments[e].Apps[n]
			if ks := uniq(append(unknownKeys(entry), nestedOutside(reflect.TypeFor[app.App](), "", entry)...)); len(ks) > 0 {
				pl.Notes = append(pl.Notes, "app "+appID+": unknown field "+strings.Join(ks, ", ")+" (ignored)")
			}
			body, want, err := desiredApp(d.Environments[e].Apps[n], cur, appID, d.Project, e, n, dbIDs, kinds)
			if err != nil {
				return nil, fmt.Errorf("app %s/%s: %w", e, n, err)
			}
			// domains: [auto] plans as the name the save gives (appsdomain.go).
			if err := s.resolveAutoDomains(want, cur); err != nil {
				return nil, fmt.Errorf("app %s/%s: %w", e, n, err)
			}
			// container.no_new_privileges plans as the save fills it.
			want.DefaultNoNewPrivileges(cur)
			want.DefaultVolumeStorage(cur, s.sharedUsable)
			if svc, vol, to := want.StorageChanged(cur); svc != "" {
				return nil, fmt.Errorf("app %s/%s: %w", e, n, errStorageChange(svc, vol, to))
			}
			// tcp_port: auto plans as the port it keeps or would get.
			if err := s.resolveAutoPorts(want, cur); err != nil {
				return nil, fmt.Errorf("app %s/%s: %w", e, n, err)
			}
			if cur == nil {
				if _, ok := dbAt[e+"/"+n]; ok {
					return nil, fmt.Errorf("app %s/%s: a database has this name", e, n)
				}
				pl.Changes = append(pl.Changes, change{Kind: "app", ID: appID, Action: "create", body: body, env: e, name: n, Policy: violations(s.planAppViolations(policies, want, nil))})
				continue
			}
			token := ""
			if cur.Source != nil {
				token, _ = s.store.GitToken(render.SystemNamespace, render.BuildJobID(cur.ID))
			}
			newTok := ""
			if want.Source != nil {
				newTok = want.Source.Token
			}
			oc, nc := canonApp(cur, token), canonApp(want, "")
			if newTok != "" {
				nc["source.token"] = newTok
			} else if token != "" {
				nc["source.token"] = token // omitted: kept
			}
			if f := diff(oc, nc); len(f) > 0 {
				pl.Changes = append(pl.Changes, change{Kind: "app", ID: appID, Action: "update", Fields: f, body: body, env: e, name: n, Policy: violations(s.planAppViolations(policies, want, cur))})
			}
		}
	}

	// Followers (source.from_app) after the apps whose builds they deploy,
	// and apps after the apps their env and files reference (${{api.URL}},
	// ${{api.HOSTPORT}}) or wait for (depends_on): a save checks that the
	// referenced app exists.
	orderApps(pl.Changes[appStart:])

	// Notes the file names, after the apps and databases they belong to.
	for _, id := range slices.Sorted(maps.Keys(wantNotes)) {
		fn := wantNotes[id]
		cur, err := s.readNote(fn.kind, id)
		if err != nil {
			return nil, err
		}
		if cur.Text == fn.text {
			continue
		}
		route := "/api/apps/"
		if fn.kind == "addon" {
			route = "/api/addons/"
		}
		action := "update"
		if cur.Text == "" {
			action = "create"
		} else if fn.text == "" {
			action = "delete"
		}
		pl.Changes = append(pl.Changes, change{Kind: "notes", ID: id, Action: action, Fields: []string{"notes"}, route: route,
			body: map[string]any{"text": fn.text}})
	}

	// Dashboards the file names, after the apps they show.
	if d.Dashboards != nil {
		if len(d.Dashboards) > app.DashboardsMax {
			return nil, fmt.Errorf("dashboards: at most %d", app.DashboardsMax)
		}
		cur := map[string]*store.StoredDashboard{}
		if old != nil {
			list, err := s.store.ListDashboards(d.Project)
			if err != nil {
				return nil, err
			}
			for _, x := range list {
				cur[x.ID] = x
			}
		}
		for _, did := range slices.Sorted(maps.Keys(d.Dashboards)) {
			if !app.ValidDashboardID(did) {
				return nil, fmt.Errorf("dashboards: %q: lowercase letters, digits and dashes, at most 40 characters", did)
			}
			want, err := readDashboardBody(did, d.Dashboards[did])
			if err != nil {
				return nil, err
			}
			if c, ok := cur[did]; ok {
				if f := diff(canonDashboard(&c.Dashboard), canonDashboard(want)); len(f) > 0 {
					pl.Changes = append(pl.Changes, change{Kind: "dashboard", ID: did, Action: "update", Fields: f, body: want})
				}
			} else {
				pl.Changes = append(pl.Changes, change{Kind: "dashboard", ID: did, Action: "create", body: want})
			}
		}
		for _, did := range slices.Sorted(maps.Keys(cur)) {
			if _, named := d.Dashboards[did]; named {
				continue
			}
			if prune {
				pl.Changes = append(pl.Changes, change{Kind: "dashboard", ID: did, Action: "delete"})
			} else {
				pl.Notes = append(pl.Notes, "dashboard "+did+" is not in the file (kept; --prune deletes it)")
			}
		}
	}

	if err := s.planWatching(pl, d, old != nil, admin, prune); err != nil {
		return nil, err
	}
	if err := s.planPages(pl, d, old, admin, prune); err != nil {
		return nil, err
	}

	// Prune: apps and databases in the file's environments that the file
	// does not name. Databases keep their data (no purge).
	var gone []string
	for id, a := range apps {
		if _, inFile := d.Environments[a.Environment]; inFile {
			if _, named := d.Environments[a.Environment].Apps[a.Name]; !named {
				gone = append(gone, id)
			}
		}
	}
	sort.Strings(gone)
	for _, id := range gone {
		if prune {
			pl.Changes = append(pl.Changes, change{Kind: "app", ID: id, Action: "delete"})
		} else {
			pl.Notes = append(pl.Notes, "app "+id+" is not in the file (kept; --prune deletes it)")
		}
	}
	var goneGroups []*app.EnvGroup
	for k, g := range groupAt {
		if _, named := fileGroups[k]; named {
			continue
		}
		if _, inFile := d.Environments[g.Environment]; g.Environment == "" || inFile {
			goneGroups = append(goneGroups, g)
		}
	}
	slices.SortFunc(goneGroups, func(a, b *app.EnvGroup) int {
		return strings.Compare(groupID(a.Project, a.Environment, a.Name), groupID(b.Project, b.Environment, b.Name))
	})
	for _, g := range goneGroups {
		gid := groupID(g.Project, g.Environment, g.Name)
		if prune {
			pl.Changes = append(pl.Changes, change{Kind: "env_group", ID: gid, Action: "delete", group: g})
		} else {
			pl.Notes = append(pl.Notes, "env group "+gid+" is not in the file (kept; --prune deletes it)")
		}
	}
	gone = gone[:0]
	for id, db := range dbs {
		if _, inFile := d.Environments[db.Environment]; inFile {
			if _, named := d.Environments[db.Environment].Databases[db.Name]; !named {
				gone = append(gone, id)
			}
		}
	}
	sort.Strings(gone)
	for _, id := range gone {
		switch {
		case !prune:
			pl.Notes = append(pl.Notes, "add-on "+id+" is not in the file (kept; --prune deletes it, its data stays on disk)")
		case !admin:
			return nil, fmt.Errorf("deleting database %s needs the admin role", id)
		default:
			pl.Changes = append(pl.Changes, change{Kind: "addon", ID: id, Action: "delete", Fields: []string{"data kept on disk"}})
		}
	}
	if !overridesFreeze(r) {
		pl.Notes = append(pl.Notes, s.freezeNotes(pl)...)
	}
	h := sha256.New()
	json.NewEncoder(h).Encode(pl.Changes)
	for _, c := range pl.Changes {
		json.NewEncoder(h).Encode(c.body) // the plan ID covers the values too
	}
	pl.ID = hex.EncodeToString(h.Sum(nil))[:16]
	// The plan's ETag: its ID and the versions of the records it changes
	// (the ID alone stays the same while only fields the file does not
	// set change, which gitops' drift reports rely on).
	h = sha256.New()
	h.Write([]byte(pl.ID))
	for i := range pl.Changes {
		c := &pl.Changes[i]
		kind := map[string]string{"project": "project", "addon": "db", "app": "app"}[c.Kind]
		if kind == "" || c.Action == "create" {
			continue
		}
		if v, err := s.recordVersion(kind, c.ID, store.Stale); err == nil {
			c.ETag = v.ETag
			h.Write([]byte(c.ID + "\x00" + v.ETag))
		}
	}
	pl.ETag = `"` + hex.EncodeToString(h.Sum(nil))[:16] + `"`
	return pl, nil
}

// desiredApp builds the PUT body for one app of the file and the app it
// would produce (for the diff).
func desiredApp(entry map[string]any, cur *app.App, id, project, env, name string, dbIDs, kinds map[string]string) (map[string]any, *app.App, error) {
	for _, k := range []string{"id", "name", "project", "environment"} {
		if _, ok := entry[k]; ok {
			return nil, nil, fmt.Errorf("%s comes from the file's structure, not a field", k)
		}
	}
	svcs, ok := entry["services"].([]any)
	if !ok || len(svcs) == 0 {
		return nil, nil, errors.New("services: at least one")
	}
	body := map[string]any{}
	maps.Copy(body, entry)
	body["project"], body["environment"], body["name"] = project, env, name
	// Left out = empty (the file is the whole truth); putApp would keep them.
	if _, ok := body["env"]; !ok {
		body["env"] = map[string]any{}
	}
	if _, ok := body["backup"]; !ok {
		body["backup"] = nil
	}
	if _, ok := body["addons"]; !ok {
		body["addons"] = []any{}
	}
	if _, ok := body["env_schema"]; !ok {
		body["env_schema"] = map[string]any{}
	}
	// null env value: keep the current one.
	envIn, ok := body["env"].(map[string]any)
	if !ok && body["env"] != nil {
		return nil, nil, errors.New("env: a map of names to values")
	}
	envOut := map[string]any{}
	for k, v := range envIn {
		switch v := v.(type) {
		case nil:
			if cur == nil || !hasKey(cur.Env, k) {
				return nil, nil, fmt.Errorf("env %s: null keeps the current value, but there is none; set it (for example from ${%s} in the CLI)", k, k)
			}
			envOut[k] = cur.Env[k]
		case string:
			envOut[k] = v
		default:
			envOut[k] = fmt.Sprint(v) // numbers and booleans in YAML
		}
	}
	body["env"] = envOut
	// A service's env likewise: left out = none, a null value keeps the
	// current one.
	outSvcs := make([]any, 0, len(svcs))
	for _, sv := range svcs {
		m, ok := sv.(map[string]any)
		if !ok {
			outSvcs = append(outSvcs, sv)
			continue
		}
		m = maps.Clone(m)
		svcName, _ := m["name"].(string)
		var curSvc map[string]string
		if cur != nil {
			if csv := cur.Service(svcName); csv != nil {
				curSvc = csv.Env
			}
		}
		in, ok := m["env"].(map[string]any)
		if !ok && m["env"] != nil {
			return nil, nil, fmt.Errorf("service %s: env: a map of names to values", svcName)
		}
		out := map[string]any{}
		for k, v := range in {
			switch v := v.(type) {
			case nil:
				if !hasKey(curSvc, k) {
					return nil, nil, fmt.Errorf("service %s: env %s: null keeps the current value, but there is none", svcName, k)
				}
				out[k] = curSvc[k]
			case string:
				out[k] = v
			default:
				out[k] = fmt.Sprint(v)
			}
		}
		m["env"] = out
		// A service that adjusts its size keeps the one flotila chose.
		if cur != nil && m["auto_size"] != nil {
			var in app.Service
			if csv := cur.Service(svcName); csv != nil && csv.AutoSize != nil && remarshal(m, &in) == nil && in.AutoSize != nil {
				cpu, mem := in.AutoSize.Keep(-1, -1, csv.CPU, csv.MemoryMB)
				if cpu > 0 {
					m["cpu"] = cpu
				}
				if mem > 0 {
					m["memory_mb"] = mem
				}
			}
		}
		outSvcs = append(outSvcs, m)
	}
	body["services"] = outSvcs
	if b, ok := body["backup"].(map[string]any); ok {
		if src, _ := b["source"].(string); src == "" && b["kind"] != app.BackupVolumes {
			if cur == nil || cur.Backup == nil || cur.Backup.Kind != b["kind"] {
				return nil, nil, errors.New("backup.source: null keeps the current value, but there is none")
			}
			b["source"] = cur.Backup.Source
		}
	}
	// Links name databases of the same environment.
	if links, ok := body["addons"].([]any); ok {
		out := []any{}
		for _, l := range links {
			m, ok := l.(map[string]any)
			if !ok {
				return nil, nil, errors.New("addons: a list of {addon: name}")
			}
			m = maps.Clone(m)
			n, _ := m["addon"].(string)
			if n == "" {
				return nil, nil, errors.New("addons: each entry needs addon: the name of an add-on of this environment")
			}
			dbID, ok := dbIDs[env+"/"+n]
			if !ok {
				return nil, nil, fmt.Errorf("addons: no add-on %s in %s/%s", n, project, env)
			}
			m["addon"] = dbID
			out = append(out, m)
		}
		body["addons"] = out
	}

	var a app.App
	if err := remarshal(body, &a); err != nil {
		return nil, nil, err
	}
	for i, sv := range svcs {
		m, _ := sv.(map[string]any)
		if _, ok := m["count"]; !ok && i < len(a.Services) {
			a.Services[i].Count = -1 // default, as PUT does
		}
	}
	a.ID = id
	a.Normalize()
	// A secret config file without content keeps the current one.
	for i := range a.Services {
		var prev *app.Service
		if cur != nil {
			prev = cur.Service(a.Services[i].Name)
		}
		if err := a.Services[i].KeepFiles(prev); err != nil {
			return nil, nil, err
		}
	}
	if a.Source != nil {
		if cur != nil && cur.Source != nil {
			a.Image = cur.Image
		} else {
			a.Image = ""
		}
	}
	a.Defaults()
	for i := range a.Databases {
		l := &a.Databases[i]
		l.Kind = kinds[l.DB]
		if l.Env == "" {
			l.Env = app.Kinds[l.Kind].EnvVar
		}
		_, _, l.Name = splitID(l.DB)
	}
	// Plain basic auth passwords (a template's params, a hand-written file)
	// become hashes as the save will make them: the same password keeps the
	// current hash, so an unchanged one plans no change. The body keeps the
	// password; the save hashes it again against the same record.
	for i := range a.Services {
		var prev *app.Service
		if cur != nil {
			prev = cur.Service(a.Services[i].Name)
		}
		if err := a.Services[i].HashPasswords(prev); err != nil {
			return nil, nil, err
		}
	}
	if err := a.AutoDomainsNamed().Validate(); err != nil {
		return nil, nil, err
	}
	return body, &a, nil
}

// fileNotes: the notes a file names, by app or database ID.
type fileNotes map[string]struct{ kind, text string }

// take moves an entry's `notes` out of it (the PUT bodies do not carry
// it): a string is the note ("" clears it), left out or null keeps the
// current one.
func (fn fileNotes) take(entry map[string]any, kind, id string) error {
	v, ok := entry["notes"]
	delete(entry, "notes")
	if !ok || v == nil {
		return nil
	}
	t, ok := v.(string)
	if !ok {
		return errors.New("notes: Markdown text")
	}
	t, err := validNote(t)
	if err != nil {
		return fmt.Errorf("notes: %w", err)
	}
	fn[id] = struct{ kind, text string }{kind, t}
	return nil
}

func hasKey(m map[string]string, k string) bool { _, ok := m[k]; return ok }

func remarshal(in any, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// planProject: POST /api/plan[?prune=true] with the file as the body.
func (s *Server) planProject(w http.ResponseWriter, r *http.Request) {
	d, err := readDoc(r, w)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	pl, err := s.makePlan(r, d, r.URL.Query().Get("prune") == "true")
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	writeJSON(w, pl)
}

// applyProject: POST /api/apply[?prune=true][&plan=<plan_id>]. With
// plan, the changes must be exactly those of that plan (409 otherwise).
// With If-Match: the plan's etag, the records it changes must also be as
// they were when planned (412 otherwise). Stops at the first failing
// change.
func (s *Server) applyProject(w http.ResponseWriter, r *http.Request) {
	d, err := readDoc(r, w)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	pl, err := s.makePlan(r, d, r.URL.Query().Get("prune") == "true")
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	// An archived project is read-only (archive.go): its changes go in
	// part through s.internal, which need() does not see.
	if len(pl.Changes) > 0 && !s.archiveGate(w, r, who(r), pl.Project, true) {
		return
	}
	if h := r.Header.Get("If-Match"); h != "" && !etagMatches(h, pl.ETag) {
		w.Header().Set("ETag", pl.ETag)
		writeJSONCode(w, http.StatusPreconditionFailed, map[string]any{"error": "the state changed since the plan (a record it changes was changed meanwhile); plan again", "code": "etag_mismatch", "plan": pl})
		return
	}
	if want := r.URL.Query().Get("plan"); want != "" && want != pl.ID {
		w.WriteHeader(http.StatusConflict)
		writeJSON(w, map[string]any{"error": "the state changed since the plan; plan again", "plan": pl})
		return
	}
	if !s.runPlan(r, pl) {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	writeJSON(w, pl)
}

// runPlan applies the changes in order and stops at the first failure.
// The plan's order: project, databases, env groups, apps, notes, deleted
// apps, deleted env groups, deleted databases (apps link databases and
// take env groups).
func (s *Server) runPlan(r *http.Request, pl *plan) bool {
	q := "" // an admin's way through a deploy freeze, for each change
	if overridesFreeze(r) {
		q = overrideFreezeQuery
	}
	heldBy := map[string]string{} // app/database ID → the approval its create waits for
	for i := range pl.Changes {
		c := &pl.Changes[i]
		var e string
		var held *store.Approval
		g := func(op string, h http.HandlerFunc) http.HandlerFunc { return s.gated(op, h, &held) }
		switch {
		case c.Kind == "notes" && heldBy[c.ID] != "":
			c.Approval = heldBy[c.ID] // its app waits: so does its note (apply again after)
			continue
		case c.Kind == "notes":
			e = s.internal(r, http.MethodPut, s.putNote, c.route, c.ID, "", c.body)
		case c.Kind == "dashboard" && c.Action == "delete":
			e = s.internalDashboard(r, http.MethodDelete, pl.Project, c.ID, nil)
		case c.Kind == "dashboard":
			e = s.internalDashboard(r, http.MethodPut, pl.Project, c.ID, c.body)
		case watchRoutes[c.Kind].path != "":
			e = s.applyWatching(r, pl.Project, c)
		case c.Kind == "project":
			e = s.internalProject(r, c.ID, c.body)
		case c.Kind == "addon" && c.Action == "delete":
			e = s.internal(r, http.MethodDelete, s.deleteDB, "/api/addons/", c.ID, "", nil)
		case c.Kind == "addon":
			e = s.internal(r, http.MethodPut, g("db.put", s.putDB), "/api/addons/", c.ID, q, c.body)
		case c.Kind == "env_group" && c.Action == "delete":
			e = s.internalGroup(r, http.MethodDelete, g("group.delete", s.deleteEnvGroup), c.group, nil)
		case c.Kind == "env_group":
			e = s.internalGroup(r, http.MethodPut, g("group.put", s.putEnvGroup), c.group, c.body)
		case c.Kind == "app" && c.Action == "delete":
			e = s.internal(r, http.MethodDelete, g("app.delete", s.deleteApp), "/api/apps/", c.ID, q, nil)
		default:
			e = s.internal(r, http.MethodPut, g("app.put", s.putApp), "/api/apps/", c.ID, q, c.body)
		}
		if e != "" {
			c.Error = e
			return false
		}
		if held != nil {
			// Waits in a protected environment; the next changes go on
			// (one that needs this one fails, and apply stops there).
			c.Approval = held.ID
			if c.Action == "create" {
				heldBy[c.ID] = held.ID
			}
			continue
		}
		c.Done = true
	}
	return true
}

// internalGroup calls an env group handler in-process.
func (s *Server) internalGroup(r *http.Request, method string, h http.HandlerFunc, g *app.EnvGroup, body any) string {
	var b []byte
	if body != nil {
		b, _ = json.Marshal(body)
	}
	target := "/api/projects/" + url.PathEscape(g.Project) + "/env-groups/" + url.PathEscape(g.Name)
	if g.Environment != "" {
		target += "?environment=" + url.QueryEscape(g.Environment)
	}
	if overridesFreeze(r) {
		target += cond(g.Environment == "", "?", "&") + overrideFreezeQuery
	}
	req := httptest.NewRequestWithContext(context.WithoutCancel(r.Context()), method, target, bytes.NewReader(b))
	req.SetPathValue("project", g.Project)
	req.SetPathValue("group", g.Name)
	rec := httptest.NewRecorder()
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

func (s *Server) internalProject(r *http.Request, name string, body any) string {
	b, _ := json.Marshal(body)
	req := httptest.NewRequestWithContext(context.WithoutCancel(r.Context()), http.MethodPut, "/api/projects/"+name, bytes.NewReader(b))
	req.SetPathValue("project", name)
	rec := httptest.NewRecorder()
	s.putProject(rec, req)
	if rec.Code < 300 {
		return ""
	}
	var e struct {
		Error string `json:"error"`
	}
	json.Unmarshal(rec.Body.Bytes(), &e)
	return e.Error
}

// importCompose: POST /api/import/compose?project=P&environment=E with a
// docker-compose file as the body → {"yaml": flotila.yaml, "warnings": [...],
// "files": [...]}. With Content-Type application/json the body is
// {"compose": the file, "files": {path: content}}: the local files it
// references (configs, secrets, env_file), as the UI uploads them; "files"
// in the answer lists the references and which were given.
// A pure conversion: nothing changes until the file is planned and applied.
func (s *Server) importCompose(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	var files map[string][]byte
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(ct) == "application/json" {
		var body struct {
			Compose *string           `json:"compose"`
			Files   map[string]string `json:"files"`
		}
		if err := json.Unmarshal(raw, &body); err == nil && body.Compose != nil {
			raw = []byte(*body.Compose)
			files = map[string][]byte{}
			for k, v := range body.Files {
				if len(v) > compose.MaxRefBytes {
					httpErr(w, 400, fmt.Errorf("file %s: at most %d KiB", k, compose.MaxRefBytes>>10))
					return
				}
				files[k] = []byte(v)
			}
		}
	}
	q := r.URL.Query()
	doc, warnings, refs, err := compose.ConvertFiles(raw, q.Get("project"), q.Get("environment"), files)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	if q.Get("size_presets") == "true" {
		// Resources rounded up to the project's nearest size presets, only
		// when asked (#834).
		// Another project's overrides only for those who see it.
		sp := doc.Project
		if !who(r).sees(sp) {
			sp = ""
		}
		warnings = append(warnings, app.SnapToPresets(doc, s.sizePresetsFor(sp))...)
	}
	out, err := compose.YAML(doc)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if warnings == nil {
		warnings = []string{}
	}
	if refs == nil {
		refs = []compose.FileRef{}
	}
	writeJSON(w, map[string]any{"project": doc.Project, "yaml": string(out), "warnings": warnings, "files": refs})
}

// importDockerRun: POST /api/import/docker-run. The command line becomes a
// one-service compose document converted like a compose import (#682).
func (s *Server) importDockerRun(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	cmd := string(raw)
	var files map[string][]byte
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(ct) == "application/json" {
		var body struct {
			Command string            `json:"command"`
			Files   map[string]string `json:"files"`
		}
		// Like the compose import: a body that is not the JSON form is the
		// command itself (some clients label text as JSON).
		if json.Unmarshal(raw, &body) == nil && body.Command != "" {
			cmd = body.Command
			files = map[string][]byte{}
			for k, v := range body.Files {
				if len(v) > compose.MaxRefBytes {
					httpErr(w, 400, fmt.Errorf("file %s: at most %d KiB", k, compose.MaxRefBytes>>10))
					return
				}
				files[k] = []byte(v)
			}
		}
	}
	res, err := dockerrun.Convert(cmd)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	q := r.URL.Query()
	doc, warnings, refs, err := compose.ConvertFiles(res.Compose, q.Get("project"), q.Get("environment"), files)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	out, err := compose.YAML(doc)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if refs == nil {
		refs = []compose.FileRef{}
	}
	writeJSON(w, map[string]any{"project": doc.Project, "yaml": string(out), "warnings": append(append([]string{}, res.Warnings...), warnings...), "files": refs})
}

// orderApps puts each app change after the app changes it needs: the
// source of its source.from_app and the apps of the same environment its
// values reference. Otherwise the order stays; in a cycle of references
// the first app of the cycle goes first (its save then fails on the
// reference, as it would by hand).
func orderApps(cs []change) {
	at := map[string]int{} // "env/name" and app ID → index in cs
	for i, c := range cs {
		at[c.env+"/"+c.name] = i
		at[c.ID] = i
	}
	needs := make([][]int, len(cs))
	for i, c := range cs {
		dep := map[int]bool{}
		if body, _ := c.body.(map[string]any); body != nil {
			if src, ok := body["source"].(map[string]any); ok {
				if id, _ := src["from_app"].(string); id != "" {
					if j, ok := at[id]; ok {
						dep[j] = true
					} else if j, ok := at[c.env+"/"+id]; ok {
						dep[j] = true
					}
				}
			}
		}
		for _, name := range dependsApps(c.body) {
			if j, ok := at[c.env+"/"+name]; ok {
				dep[j] = true
			}
		}
		walkStrings(c.body, func(v string) {
			for _, ref := range app.EnvRefs(v) {
				if j, ok := at[c.env+"/"+ref.Name]; ok {
					dep[j] = true
				}
			}
		})
		delete(dep, i)
		needs[i] = slices.Sorted(maps.Keys(dep))
	}
	placed := make([]bool, len(cs))
	order := make([]int, 0, len(cs))
	for len(order) < len(cs) {
		next := -1
		for i := range cs {
			if placed[i] {
				continue
			}
			if next < 0 {
				next = i // the first left, should every one wait (a cycle)
			}
			ready := true
			for _, j := range needs[i] {
				ready = ready && placed[j]
			}
			if ready {
				next = i
				break
			}
		}
		placed[next] = true
		order = append(order, next)
	}
	sorted := make([]change, len(cs))
	for k, i := range order {
		sorted[k] = cs[i]
	}
	copy(cs, sorted)
}

// dependsApps are the other apps an app body's services name in
// depends_on ({app: api} or service "api.web").
func dependsApps(body any) []string {
	var out []string
	b, _ := body.(map[string]any)
	svcs, _ := b["services"].([]any)
	for _, sv := range svcs {
		m, _ := sv.(map[string]any)
		deps, _ := m["depends_on"].([]any)
		for _, d := range deps {
			dm, _ := d.(map[string]any)
			if n, _ := dm["app"].(string); n != "" {
				out = append(out, n)
			} else if svc, _ := dm["service"].(string); strings.Contains(svc, ".") {
				out = append(out, svc[:strings.Index(svc, ".")])
			}
		}
	}
	return out
}

// walkStrings calls f with every string in a decoded JSON value.
func walkStrings(v any, f func(string)) {
	switch x := v.(type) {
	case string:
		f(x)
	case map[string]any:
		for _, e := range x {
			walkStrings(e, f)
		}
	case []any:
		for _, e := range x {
			walkStrings(e, f)
		}
	}
}
