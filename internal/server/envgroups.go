package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/secretstore"
	"github.com/pipozzz/flotila/internal/store"
)

// Env groups and references (app.EnvGroup, app.EnvRefs). An app with
// derived env runs with a resolved copy: its groups merged under its own
// env and every ${{name.KEY}} replaced, written as JSON into each
// service's link variable (render.ResolvedEnvKey) before each deploy. A
// reference to a database becomes a link (its address is known only on the
// node). The job's meta carries a digest of the result, so a change shows
// up as a new job version; refreshEnv redeploys the apps whose digest no
// longer matches what runs.

// envResolver resolves the env of one app; references reach apps and
// databases of the same environment.
type envResolver struct {
	s      *Server
	top    *app.App
	groups map[string]*app.EnvGroup // "env/name" -> group, nil = none
	apps   map[string]*app.App      // name -> app, nil = none
	dbs    map[string]*app.Database // name -> database, nil = none
	merged map[string]map[string]string
	stack  []string
	stores map[string]*app.SecretStore // name -> project's secret store, nil = none
	sess   *secretstore.Session
}

// resolveEnv sets a.Resolved for an app with derived env (a no-op for
// others and when already resolved).
func (s *Server) resolveEnv(a *app.App) error {
	if a.Resolved != nil || !a.DerivedEnv() {
		return nil
	}
	if a.Project == "" || app.Legacy(a.ID) {
		return errors.New("env groups and references need an app in a project")
	}
	r := s.newEnvResolver(a)
	m, err := r.mergedEnv(a)
	if err != nil {
		return err
	}
	out := &app.ResolvedEnv{Passwords: map[string]string{}}
	if out.Env, out.Links, err = s.resolveMap(r, a, m, "", out.Passwords); err != nil {
		return err
	}
	// A service with env of its own: the app's env with the service's
	// over it, resolved on its own (its references may differ).
	for _, sv := range a.Services {
		if len(sv.Env) == 0 {
			continue
		}
		sm := maps.Clone(m)
		maps.Copy(sm, sv.Env)
		env, links, err := s.resolveMap(r, a, sm, sv.Name, out.Passwords)
		if err != nil {
			return fmt.Errorf("service %s: %w", sv.Name, err)
		}
		if out.Services == nil {
			out.Services = map[string]*app.ServiceResolvedEnv{}
		}
		out.Services[sv.Name] = &app.ServiceResolvedEnv{Env: env, Links: links}
	}
	out.SetDigest()
	a.Resolved = out
	return nil
}

// resolveMap resolves one merged env (the app's, or with a service's
// over it): database references become links (their passwords added to
// pw), the rest is expanded. svc names the service for errors ("" for
// the app).
func (s *Server) resolveMap(r *envResolver, a *app.App, m map[string]string, svc string, pw map[string]string) (map[string]string, []app.DBLink, error) {
	linked := map[string]string{} // env name -> database of an explicit link
	for _, l := range a.Databases {
		for _, n := range append([]string{l.Env}, slices.Collect(maps.Values(l.EnvParts))...) {
			linked[n] = l.DB
		}
	}
	at := a.Name
	if svc != "" {
		at += "/" + svc
	}
	env := map[string]string{}
	var links []app.DBLink
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if db, ok := linked[k]; ok {
			return nil, nil, fmt.Errorf("env %q is both set (or in an env group) and linked to database %q", k, db)
		}
		v := m[k]
		if ref, whole := app.WholeEnvRef(v); whole {
			d, err := r.db(ref.Name)
			if err != nil {
				return nil, nil, err
			}
			if d != nil {
				l, err := dbRefLink(d, k, ref)
				if err != nil {
					return nil, nil, err
				}
				links = append(links, l)
				if pw[d.ID], err = s.store.DBPassword(d.ID); err != nil {
					return nil, nil, err
				}
				continue
			}
		}
		r.stack = []string{at + "." + k}
		var err error
		if v, err = r.expand(v); err != nil {
			return nil, nil, fmt.Errorf("env %s: %w", k, err)
		}
		if env[k], err = r.secrets(v); err != nil {
			return nil, nil, fmt.Errorf("env %s: %w", k, err)
		}
	}
	return env, links, nil
}

func (s *Server) newEnvResolver(a *app.App) *envResolver {
	return &envResolver{s: s, top: a, groups: map[string]*app.EnvGroup{}, apps: map[string]*app.App{a.Name: a},
		dbs: map[string]*app.Database{}, merged: map[string]map[string]string{},
		stores: map[string]*app.SecretStore{}, sess: secretstore.NewSession()}
}

// dbRefLink turns KEY=${{db.PART}} into a link of the database.
func dbRefLink(d *app.Database, key string, ref app.EnvRef) (app.DBLink, error) {
	l := app.DBLink{DB: d.ID, Name: d.Name, Kind: d.Kind}
	part, ok := app.DBRefParts[ref.Key]
	if !ok && ref.Key != app.Kinds[d.Kind].EnvVar {
		keys := append(slices.Sorted(maps.Keys(app.DBRefParts)), app.Kinds[d.Kind].EnvVar)
		return l, fmt.Errorf("env %s: database %q has no %s (it has %s)", key, ref.Name, ref.Key, strings.Join(keys, ", "))
	}
	if part == "" {
		l.Env = key
	} else {
		l.EnvParts = map[string]string{part: key}
	}
	return l, nil
}

// mergedEnv is an app's groups merged under its own env, unresolved.
func (r *envResolver) mergedEnv(a *app.App) (map[string]string, error) {
	if m, ok := r.merged[a.Name]; ok {
		return m, nil
	}
	m := map[string]string{}
	for _, name := range a.EnvGroups {
		g, err := r.group(name)
		if err != nil {
			return nil, err
		}
		maps.Copy(m, g.Env)
	}
	maps.Copy(m, a.Env)
	r.merged[a.Name] = m
	return m, nil
}

// group finds a group of the environment, else the project-wide one.
func (r *envResolver) group(name string) (*app.EnvGroup, error) {
	for _, env := range []string{r.top.Environment, ""} {
		key := env + "/" + name
		g, seen := r.groups[key]
		if !seen {
			var err error
			g, err = r.s.store.GetEnvGroup(r.top.Project, env, name)
			if errors.Is(err, store.ErrNotFound) {
				g = nil
			} else if err != nil {
				return nil, err
			}
			r.groups[key] = g
		}
		if g != nil {
			return g, nil
		}
	}
	return nil, fmt.Errorf("env group %q does not exist in %s/%s", name, r.top.Project, r.top.Environment)
}

func (r *envResolver) app(name string) (*app.App, error) {
	a, seen := r.apps[name]
	if seen {
		return a, nil
	}
	a, err := r.s.store.Get(app.MakeID(r.top.Project, r.top.Environment, name))
	if errors.Is(err, store.ErrNotFound) {
		a, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.apps[name] = a
	return a, nil
}

func (r *envResolver) db(name string) (*app.Database, error) {
	d, seen := r.dbs[name]
	if seen {
		return d, nil
	}
	d, err := r.s.store.GetDB(app.MakeID(r.top.Project, r.top.Environment, name))
	if errors.Is(err, store.ErrNotFound) {
		d, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.dbs[name] = d
	return d, nil
}

// expand replaces the app references in v.
func (r *envResolver) expand(v string) (string, error) {
	return app.ReplaceEnvRefs(v, func(ref app.EnvRef) (string, error) {
		at := ref.Name + "." + ref.Key
		if slices.Contains(r.stack, at) {
			return "", fmt.Errorf("references loop: %s -> %s", strings.Join(r.stack, " -> "), at)
		}
		if len(r.stack) > 10 {
			return "", errors.New("references nest too deep")
		}
		t, err := r.app(ref.Name)
		if err != nil {
			return "", err
		}
		if t == nil {
			d, err := r.db(ref.Name)
			if err != nil {
				return "", err
			}
			if d != nil {
				return "", fmt.Errorf("${{%s}}: a database reference must be the whole value (KEY=${{%s.URL}})", at, ref.Name)
			}
			return "", fmt.Errorf("${{%s}}: no app or database %q in %s/%s", at, ref.Name, r.top.Project, r.top.Environment)
		}
		m, err := r.mergedEnv(t)
		if err != nil {
			return "", fmt.Errorf("${{%s}}: %w", at, err)
		}
		if tv, ok := m[ref.Key]; ok {
			if whole, ok := app.WholeEnvRef(tv); ok {
				if d, _ := r.db(whole.Name); d != nil {
					return "", fmt.Errorf("${{%s}} is a database reference: reference ${{%s.%s}} directly", at, whole.Name, whole.Key)
				}
			}
			r.stack = append(r.stack, at)
			defer func() { r.stack = r.stack[:len(r.stack)-1] }()
			return r.expand(tv)
		}
		if tv, ok := t.RefValue(ref.Key); ok {
			return tv, nil
		}
		return "", fmt.Errorf("${{%s}}: app %q has no env %s (nor %s)", at, ref.Name, ref.Key, strings.Join(app.AppRefKeys, ", "))
	})
}

// secrets replaces the ${{secret:store:path#key}} references in v with
// values from the project's secret stores.
func (r *envResolver) secrets(v string) (string, error) {
	return app.ReplaceSecretRefs(v, func(ref app.SecretRef) (string, error) {
		st, seen := r.stores[ref.Store]
		if !seen {
			var err error
			st, err = r.s.store.GetSecretStore(r.top.Project, ref.Store)
			if errors.Is(err, store.ErrNotFound) {
				st, err = nil, nil
			}
			if err != nil {
				return "", err
			}
			r.stores[ref.Store] = st
		}
		if st == nil {
			return "", fmt.Errorf("no secret store %q in project %s", ref.Store, r.top.Project)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		val, err := r.sess.Get(ctx, st, ref.Path, ref.Key)
		if errors.Is(err, secretstore.ErrNotFound) {
			return "", errors.New("not found in the store")
		}
		return val, err
	})
}

// writeResolvedEnv puts the resolved env and the passwords of referenced
// databases into each service's link variable (and drops what an app no
// longer has). Explicit link passwords there are kept: putApp writes them.
func (s *Server) writeResolvedEnv(a *app.App) error {
	keep := map[string]bool{}
	for _, l := range a.Databases {
		keep[l.DB] = true
		if l.Role != "" {
			keep[app.LinkUserKey(l.DB)] = true
		}
	}
	for _, sv := range a.Services {
		path := render.LinkPath(a.ID, sv.Name)
		cur, err := s.store.GetVar("default", path)
		if err != nil {
			return err
		}
		next := map[string]string{}
		for k, v := range cur {
			if keep[k] {
				next[k] = v
			}
		}
		if a.Resolved != nil {
			maps.Copy(next, a.Resolved.Passwords)
			env, _ := a.Resolved.ForService(sv.Name)
			b, _ := json.Marshal(env)
			next[render.ResolvedEnvKey] = string(b)
		}
		next = withFiles(a, sv.Name, next)
		if maps.Equal(cur, next) {
			continue
		}
		if err := s.store.PutVar("default", path, next); err != nil {
			return err
		}
	}
	return nil
}

// refreshEnv redeploys (as one rollout, one app at a time) the apps of a
// project whose resolved env no longer matches what runs: after an env
// group or a referenced app changed. Apps already in a rollout are left
// alone; that rollout deploys their new env anyway. Returns the rollout ID
// ("" when nothing changed).
func (s *Server) refreshEnv(id identity, project, reason, skip string) (string, error) {
	ids, err := s.store.List()
	if err != nil {
		return "", err
	}
	busy, err := s.appsInRollouts()
	if err != nil {
		return "", err
	}
	var targets []string
	for _, aid := range ids {
		if _, ok := busy[aid]; ok || aid == skip {
			continue
		}
		a, err := s.store.Get(aid)
		if err != nil || a.Project != project || a.Image == "" || (!a.DerivedEnv() && !a.HasFileRefs()) {
			continue
		}
		job, _, err := s.nomad.Jobs().Info(a.ID, store.Stale)
		if err != nil {
			continue // not deployed (yet)
		}
		if err := s.resolveEnv(a); err != nil {
			slog.Warn("env refresh: cannot resolve", "app", a.ID, "err", err)
			continue
		}
		if err := s.resolveFiles(a); err != nil {
			slog.Warn("env refresh: cannot resolve config files", "app", a.ID, "err", err)
			continue
		}
		if (a.Resolved != nil && job.Meta["flotila.envref"] != a.Resolved.Digest) ||
			(a.FilesResolved != nil && job.Meta["flotila.files"] != a.FilesResolved.Digest) {
			targets = append(targets, a.ID)
		}
	}
	if len(targets) == 0 {
		return "", nil
	}
	ro, _, _, err := s.newRollout(id, rolloutBody{
		Selector: store.Selector{Project: project, Apps: targets},
		Wait:     new(int), Reason: reason,
	})
	if err != nil {
		return "", err
	}
	slog.Info("env refresh", "reason", reason, "rollout", ro.ID, "apps", len(targets))
	return ro.ID, nil
}

// envGroupView is a group as the API shows it: keys, never values.
type envGroupView struct {
	Project     string   `json:"project"`
	Environment string   `json:"environment,omitempty"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	EnvKeys     []string `json:"env_keys"`
	Apps        []string `json:"apps"` // app IDs taking it
}

func (s *Server) groupView(g *app.EnvGroup, apps []*app.App) envGroupView {
	v := envGroupView{Project: g.Project, Environment: g.Environment, Name: g.Name, Description: g.Description,
		EnvKeys: slices.Sorted(maps.Keys(g.Env)), Apps: []string{}}
	for _, a := range apps {
		if a.Project == g.Project && slices.Contains(a.EnvGroups, g.Name) &&
			(g.Environment == "" || g.Environment == a.Environment) {
			v.Apps = append(v.Apps, a.ID)
		}
	}
	return v
}

// projectApps loads the apps of a project.
func (s *Server) projectApps(project string) ([]*app.App, error) {
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	var out []*app.App
	for _, id := range ids {
		if a, err := s.store.Get(id); err == nil && a.Project == project {
			out = append(out, a)
		}
	}
	return out, nil
}

// envGroupTarget reads and checks the project and environment of a group
// request (?environment= empty = project-wide).
func (s *Server) envGroupTarget(w http.ResponseWriter, r *http.Request) (project, env string, ok bool) {
	project, env = r.PathValue("project"), r.URL.Query().Get("environment")
	p, err := s.store.GetProject(project)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(project)) {
		httpErr(w, 404, fmt.Errorf("project %q not found", project))
		return "", "", false
	} else if err != nil {
		httpErr(w, 500, err)
		return "", "", false
	}
	if env != "" && !slices.Contains(p.Environments, env) {
		httpErr(w, 404, fmt.Errorf("project %q has no environment %q", project, env))
		return "", "", false
	}
	return project, env, true
}

// listEnvGroups: GET /api/projects/{project}/env-groups.
func (s *Server) listEnvGroups(w http.ResponseWriter, r *http.Request) {
	project, _, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	groups, err := s.store.ListEnvGroups(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	apps, err := s.projectApps(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []envGroupView{}
	for _, g := range groups {
		out = append(out, s.groupView(g, apps))
	}
	writeJSON(w, out)
}

// getEnvGroup: GET /api/projects/{project}/env-groups/{group}?environment=.
func (s *Server) getEnvGroup(w http.ResponseWriter, r *http.Request) {
	project, env, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	g, err := s.store.GetEnvGroup(project, env, r.PathValue("group"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("env group not found"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	apps, err := s.projectApps(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.groupView(g, apps))
}

// putEnvGroup: PUT /api/projects/{project}/env-groups/{group}?environment=
// {description, env}. Omitted env keeps the values; {} clears them. The
// apps taking the group are redeployed when what they resolve to changed.
func (s *Server) putEnvGroup(w http.ResponseWriter, r *http.Request) {
	project, env, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	var in struct {
		Description string            `json:"description"`
		Env         map[string]string `json:"env"`
	}
	var present map[string]json.RawMessage
	if err := json.Unmarshal(body, &in); err != nil {
		httpErr(w, 400, err)
		return
	}
	json.Unmarshal(body, &present)
	g := &app.EnvGroup{Project: project, Environment: env, Name: r.PathValue("group"), Description: in.Description, Env: in.Env}
	if _, ok := present["env"]; !ok {
		if old, err := s.store.GetEnvGroup(project, env, g.Name); err == nil {
			g.Env = old.Env
		} else if !errors.Is(err, store.ErrNotFound) {
			httpErr(w, 500, err)
			return
		}
	}
	s.saveEnvGroup(w, r, g)
}

// patchEnvGroup: PATCH /api/projects/{project}/env-groups/{group}?environment=
// {description?, env: {KEY: value | null}}: sets the given keys, removes
// those set to null, keeps the rest. Creates the group when it does not
// exist (what the CLI's env set -g does).
func (s *Server) patchEnvGroup(w http.ResponseWriter, r *http.Request) {
	project, env, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	var in struct {
		Description *string            `json:"description"`
		Env         map[string]*string `json:"env"`
		EnvImport   *envImport         `json:"env_import"` // dotenvimport.go
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		httpErr(w, 400, err)
		return
	}
	g, err := s.store.GetEnvGroup(project, env, r.PathValue("group"))
	if errors.Is(err, store.ErrNotFound) {
		g = &app.EnvGroup{Project: project, Environment: env, Name: r.PathValue("group")}
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if in.EnvImport != nil {
		if in.Env != nil {
			httpErr(w, 422, errors.New("env_import and env: one or the other"))
			return
		}
		pe, err := in.EnvImport.patch(g.Env)
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		in.Env = map[string]*string{}
		for k, v := range pe {
			if s, ok := v.(string); ok {
				in.Env[k] = &s
			} else {
				in.Env[k] = nil
			}
		}
	}
	if in.Description != nil {
		g.Description = *in.Description
	}
	g.Env = maps.Clone(g.Env)
	if g.Env == nil {
		g.Env = map[string]string{}
	}
	for k, v := range in.Env {
		if v == nil {
			delete(g.Env, k)
		} else {
			g.Env[k] = *v
		}
	}
	s.saveEnvGroup(w, r, g)
}

// saveEnvGroup validates and stores a group, then redeploys the apps whose
// env it changed.
func (s *Server) saveEnvGroup(w http.ResponseWriter, r *http.Request, g *app.EnvGroup) {
	if g.Env == nil {
		g.Env = map[string]string{}
	}
	if err := g.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutEnvGroup(g); err != nil {
		httpErr(w, 500, err)
		return
	}
	rollout, err := s.refreshEnv(who(r), g.Project, "env group "+g.Name+" changed", "")
	if err != nil {
		slog.Warn("env refresh", "group", g.Name, "err", err)
	}
	apps, _ := s.projectApps(g.Project)
	writeJSON(w, map[string]any{"group": s.groupView(g, apps), "rollout": rollout})
}

// deleteEnvGroup: DELETE /api/projects/{project}/env-groups/{group}?environment=.
// Refused while apps take it.
func (s *Server) deleteEnvGroup(w http.ResponseWriter, r *http.Request) {
	project, env, ok := s.envGroupTarget(w, r)
	if !ok {
		return
	}
	g, err := s.store.GetEnvGroup(project, env, r.PathValue("group"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("env group not found"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	apps, err := s.projectApps(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if v := s.groupView(g, apps); len(v.Apps) > 0 {
		httpErr(w, 409, fmt.Errorf("env group %q is used by %s", g.Name, strings.Join(v.Apps, ", ")))
		return
	}
	if err := s.store.DeleteEnvGroup(project, env, g.Name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(204)
}
