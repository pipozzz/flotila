package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// The env matrix: one app's env keys (rows) across the project's
// environments (columns), the app found by name in each. A cell says
// whether the key is set there and where from (the app's env, a
// service's, an env group, a database link), never what it holds: equal
// values in a row share a class number, computed here. Copying a value
// between environments happens on the server: the value is read from the
// source app and sent as a PATCH of each target app as the caller, so
// approvals, freezes, policies and the env scope apply as in any change.

// matrixCell is one key in one environment.
type matrixCell struct {
	// State: set, empty (set to ""), missing, no_app (no app of the name
	// in the environment) or no_service (a service key, the app there
	// has no such service).
	State string `json:"state"`
	// Source of a set key: app, service, group or link.
	Source string `json:"source,omitempty"`
	// Group: the env group that gives the key (source group), or the one
	// the app's own value overrides.
	Group     string `json:"group,omitempty"`
	Overrides bool   `json:"overrides,omitempty"`
	Database  string `json:"database,omitempty"` // source link: the linked database
	Ref       bool   `json:"ref,omitempty"`      // the value is a ${{...}} reference
	// Class: cells of a row with equal values share it (1, 2, ...);
	// 0 when the value is not known here (links, missing).
	Class  int      `json:"class,omitempty"`
	SameAs []string `json:"same_as,omitempty"` // other environments with the same value
}

// matrixRow is one env key: the app's (Service "") or a service's.
type matrixRow struct {
	Key     string                `json:"key"` // as app.FlatEnv: KEY or <service>:KEY
	Name    string                `json:"name"`
	Service string                `json:"service,omitempty"`
	Secret  bool                  `json:"secret,omitempty"` // by the project's secret key patterns, or a secret store reference
	Same    bool                  `json:"same"`             // every environment with a value has the same one, and none misses it
	Cells   map[string]matrixCell `json:"cells"`
}

type matrixEnv struct {
	Name      string `json:"name"`
	App       string `json:"app,omitempty"` // the app's ID there
	Protected bool   `json:"protected,omitempty"`
	Set       int    `json:"set"`
	Missing   int    `json:"missing"`
}

// envMatrix is GET /api/projects/{project}/env-matrix?app=NAME.
type envMatrix struct {
	Project      string      `json:"project"`
	App          string      `json:"app"`
	Environments []matrixEnv `json:"environments"`
	Keys         []matrixRow `json:"keys"`
}

// matrixValue is a key's value in one environment, kept on the server.
type matrixValue struct {
	cell  matrixCell
	value string
	known bool
}

// buildEnvMatrix lays out the matrix. apps: the app in each environment
// (missing = none there); group finds an env group by environment and
// name (nil when it does not exist).
func buildEnvMatrix(p *app.Project, name string, apps map[string]*app.App, group func(env, name string) *app.EnvGroup) envMatrix {
	out := envMatrix{Project: p.Name, App: name, Environments: []matrixEnv{}, Keys: []matrixRow{}}
	vals := map[string]map[string]matrixValue{} // key -> env -> value
	put := func(key, env string, v matrixValue) {
		if vals[key] == nil {
			vals[key] = map[string]matrixValue{}
		}
		vals[key][env] = v
	}
	for _, env := range p.Environments {
		a := apps[env]
		if a == nil {
			continue
		}
		fromGroup := map[string]string{}
		for _, gn := range a.EnvGroups {
			g := group(env, gn)
			if g == nil {
				continue
			}
			for k, v := range g.Env {
				fromGroup[k] = gn
				put(k, env, matrixValue{cell: matrixCell{Source: "group", Group: gn}, value: v, known: true})
			}
		}
		for k, v := range a.Env {
			c := matrixCell{Source: "app"}
			if g, ok := fromGroup[k]; ok {
				c.Group, c.Overrides = g, true
			}
			put(k, env, matrixValue{cell: c, value: v, known: true})
		}
		for _, l := range a.Databases {
			for _, k := range linkKeys(l) {
				if _, ok := a.Env[k]; ok {
					continue
				}
				put(k, env, matrixValue{cell: matrixCell{Source: "link", Database: l.Name}})
			}
		}
		for _, sv := range a.Services {
			for k, v := range sv.Env {
				put(app.ServiceEnvKey(sv.Name, k), env, matrixValue{cell: matrixCell{Source: "service"}, value: v, known: true})
			}
		}
	}
	for _, key := range slices.SortedFunc(maps.Keys(vals), func(a, b string) int {
		sa, ka := app.SplitServiceEnvKey(a)
		sb, kb := app.SplitServiceEnvKey(b)
		if c := strings.Compare(sa, sb); c != 0 {
			return c
		}
		return strings.Compare(ka, kb)
	}) {
		svc, k := app.SplitServiceEnvKey(key)
		row := matrixRow{Key: key, Name: k, Service: svc, Secret: p.Secrets.Matches(k), Cells: map[string]matrixCell{}, Same: true}
		classes := map[string]int{}
		byClass := map[int][]string{}
		for _, env := range p.Environments {
			a := apps[env]
			v, ok := vals[key][env]
			switch {
			case a == nil:
				row.Cells[env] = matrixCell{State: "no_app"}
				continue
			case svc != "" && a.Service(svc) == nil:
				row.Cells[env] = matrixCell{State: "no_service"}
				continue
			case !ok:
				row.Cells[env] = matrixCell{State: "missing"}
				row.Same = false
				continue
			}
			c := v.cell
			c.State = "set"
			if v.known {
				if v.value == "" {
					c.State = "empty"
				}
				if strings.Contains(v.value, "${{") {
					c.Ref = true
					if strings.Contains(v.value, "${{secret:") {
						row.Secret = true
					}
				}
				n, seen := classes[v.value]
				if !seen {
					n = len(classes) + 1
					classes[v.value] = n
				}
				c.Class = n
				byClass[n] = append(byClass[n], env)
			}
			row.Cells[env] = c
		}
		if len(classes) > 1 {
			row.Same = false
		}
		for env, c := range row.Cells {
			if c.Class > 0 {
				c.SameAs = slices.DeleteFunc(slices.Clone(byClass[c.Class]), func(e string) bool { return e == env })
				if len(c.SameAs) == 0 {
					c.SameAs = nil
				}
				row.Cells[env] = c
			}
		}
		out.Keys = append(out.Keys, row)
	}
	for _, env := range p.Environments {
		e := matrixEnv{Name: env, Protected: p.ProtectionOf(env) != nil}
		if a := apps[env]; a != nil {
			e.App = a.ID
			for _, row := range out.Keys {
				switch row.Cells[env].State {
				case "set", "empty":
					e.Set++
				case "missing":
					e.Missing++
				}
			}
		}
		out.Environments = append(out.Environments, e)
	}
	return out
}

// linkKeys are the env keys a database link sets.
func linkKeys(l app.DBLink) []string {
	var out []string
	if l.Env != "" {
		out = append(out, l.Env)
	}
	for _, k := range l.EnvParts {
		out = append(out, k)
	}
	return out
}

// matrixApps loads the app of a name in each environment of p (with env
// values, which stay on the server).
func (s *Server) matrixApps(p *app.Project, name string) (map[string]*app.App, error) {
	out := map[string]*app.App{}
	for _, env := range p.Environments {
		a, err := s.store.Get(app.MakeID(p.Name, env, name))
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out[env] = a
	}
	return out, nil
}

// matrixApp checks ?app= / the body's app.
func matrixApp(p *app.Project, apps map[string]*app.App, name string) error {
	if name == "" {
		return errors.New("app: the app's name")
	}
	if len(apps) == 0 {
		return fmt.Errorf("project %s has no app %q in any environment", p.Name, name)
	}
	return nil
}

// getEnvMatrix: GET /api/projects/{project}/env-matrix?app=NAME
func (s *Server) getEnvMatrix(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	name := r.URL.Query().Get("app")
	apps, err := s.matrixApps(p, name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := matrixApp(p, apps, name); err != nil {
		httpErr(w, 404, err)
		return
	}
	groups := map[string]*app.EnvGroup{}
	group := func(env, gn string) *app.EnvGroup {
		for _, e := range []string{env, ""} { // the environment's group, else the project's
			k := e + "/" + gn
			g, seen := groups[k]
			if !seen {
				var gerr error
				if g, gerr = s.store.GetEnvGroup(p.Name, e, gn); gerr != nil {
					g = nil
				}
				groups[k] = g
			}
			if g != nil {
				return g
			}
		}
		return nil
	}
	writeJSON(w, buildEnvMatrix(p, name, apps, group))
}

// matrixCopyBody is POST /api/projects/{project}/env-matrix/copy.
type matrixCopyBody struct {
	App  string `json:"app"`
	Key  string `json:"key"` // KEY or <service>:KEY
	From string `json:"from"`
	// To: environments; none = every other environment with the app.
	To     []string `json:"to,omitempty"`
	DryRun bool     `json:"dry_run,omitempty"`
}

// matrixCopyResult is what happened in one environment.
type matrixCopyResult struct {
	Environment string `json:"environment"`
	App         string `json:"app,omitempty"`
	Status      string `json:"status"` // copied | pending approval | unchanged | skipped | failed | planned (dry run)
	Approval    string `json:"approval,omitempty"`
	Error       string `json:"error,omitempty"`
}

// matrixSource is the value of key in the source app; an error says why
// it cannot be copied (missing, or given by a group or link).
func matrixSource(a *app.App, key string) (string, error) {
	svc, k := app.SplitServiceEnvKey(key)
	if svc != "" {
		sv := a.Service(svc)
		if sv == nil {
			return "", fmt.Errorf("%s has no service %s", a.ID, svc)
		}
		if v, ok := sv.Env[k]; ok {
			return v, nil
		}
		return "", fmt.Errorf("%s: service %s has no env key %s", a.ID, svc, k)
	}
	if v, ok := a.Env[k]; ok {
		return v, nil
	}
	for _, l := range a.Databases {
		if slices.Contains(linkKeys(l), k) {
			return "", fmt.Errorf("%s: %s is set by the link to database %s, not copied", a.ID, k, l.Name)
		}
	}
	if len(a.EnvGroups) > 0 {
		return "", fmt.Errorf("%s has no env key %s of its own (an env group's keys are changed in the group)", a.ID, k)
	}
	return "", fmt.Errorf("%s has no env key %s", a.ID, k)
}

// matrixCopyPatch is the PATCH that sets key to value in dst ("" status
// when there is something to send).
func matrixCopyPatch(dst *app.App, key, value string) (map[string]any, string, string) {
	svc, k := app.SplitServiceEnvKey(key)
	if svc != "" {
		sv := dst.Service(svc)
		if sv == nil {
			return nil, "skipped", fmt.Sprintf("the app has no service %s", svc)
		}
		if old, ok := sv.Env[k]; ok && old == value {
			return nil, "unchanged", ""
		}
		return map[string]any{"services": map[string]any{svc: map[string]any{"env": map[string]any{k: value}}}}, "", ""
	}
	for _, l := range dst.Databases {
		if slices.Contains(linkKeys(l), k) {
			return nil, "skipped", fmt.Sprintf("%s is set by the link to database %s", k, l.Name)
		}
	}
	if old, ok := dst.Env[k]; ok && old == value {
		return nil, "unchanged", ""
	}
	return map[string]any{"env": map[string]any{k: value}}, "", ""
}

// copyEnvMatrix: POST /api/projects/{project}/env-matrix/copy[?override_freeze=true]
// copies one key's value from an environment to others: a PATCH of each
// target app as the caller (gated like promote).
func (s *Server) copyEnvMatrix(w http.ResponseWriter, r *http.Request) {
	var b matrixCopyBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	svc, k := app.SplitServiceEnvKey(b.Key)
	if !app.ValidEnvName(k) || (svc == "" && strings.Contains(b.Key, app.ServiceEnvSep)) {
		httpErr(w, 422, fmt.Errorf("key %q: an env key name, or <service>:KEY", b.Key))
		return
	}
	if !slices.Contains(p.Environments, b.From) {
		httpErr(w, 422, fmt.Errorf("from: an environment of project %s", p.Name))
		return
	}
	for _, e := range b.To {
		if e == b.From {
			httpErr(w, 422, errors.New("to: the environments to copy to, not the source"))
			return
		}
		if !slices.Contains(p.Environments, e) {
			httpErr(w, 422, fmt.Errorf("to: project %s has no environment %q", p.Name, e))
			return
		}
	}
	apps, err := s.matrixApps(p, b.App)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := matrixApp(p, apps, b.App); err != nil {
		httpErr(w, 404, err)
		return
	}
	src := apps[b.From]
	if src == nil {
		httpErr(w, 422, fmt.Errorf("no app %s in %s", b.App, b.From))
		return
	}
	// A value out of a protected environment (production's secrets) is
	// copied only by the project's admin.
	if p.ProtectionOf(b.From) != nil && !who(r).roleIn(p.Name).Allows(auth.Admin) {
		httpErr(w, 403, fmt.Errorf("%s is a protected environment: copying a value out of it needs the project's admin", b.From))
		return
	}
	value, err := matrixSource(src, b.Key)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	targets := b.To
	if len(targets) == 0 {
		for _, e := range p.Environments {
			if e != b.From && apps[e] != nil {
				targets = append(targets, e)
			}
		}
	}
	q := url.Values{}
	if r.URL.Query().Get("override_freeze") == "true" { // admins, through a deploy freeze (audited)
		q.Set("override_freeze", "true")
	}
	out := []matrixCopyResult{}
	for _, env := range targets {
		res := matrixCopyResult{Environment: env}
		dst := apps[env]
		if dst == nil {
			res.Status, res.Error = "skipped", fmt.Sprintf("no app %s in %s", b.App, env)
			out = append(out, res)
			continue
		}
		res.App = dst.ID
		patch, status, why := matrixCopyPatch(dst, b.Key, value)
		switch {
		case status != "":
			res.Status, res.Error = status, why
		case b.DryRun:
			res.Status = "planned"
		default:
			var held *store.Approval
			e := s.internal(r, http.MethodPatch, s.gated("app.patch", s.patchApp, &held), "/api/apps/", dst.ID, q.Encode(), patch)
			switch {
			case e != "":
				res.Status, res.Error = "failed", e
			case held != nil:
				res.Status, res.Approval = "pending approval", held.ID
			default:
				res.Status = "copied"
			}
			slog.Info("env matrix copy", "project", p.Name, "key", b.Key, "from", src.ID, "to", dst.ID, "status", res.Status, "by", who(r).Name)
		}
		out = append(out, res)
	}
	writeJSON(w, map[string]any{"project": p.Name, "app": b.App, "key": b.Key, "from": b.From, "dry_run": b.DryRun, "results": out})
}
