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
	"net/http/httptest"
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
	if out.Env, out.Links, out.Addrs, err = s.resolveMap(r, a, m, "", out.Passwords); err != nil {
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
		env, links, addrs, err := s.resolveMap(r, a, sm, sv.Name, out.Passwords)
		if err != nil {
			return fmt.Errorf("service %s: %w", sv.Name, err)
		}
		if out.Services == nil {
			out.Services = map[string]*app.ServiceResolvedEnv{}
		}
		out.Services[sv.Name] = &app.ServiceResolvedEnv{Env: env, Links: links, Addrs: addrs}
	}
	out.SetDigest()
	a.Resolved = out
	return nil
}

// resolveMap resolves one merged env (the app's, or with a service's
// over it): database references become links (their passwords added to
// pw), the rest is expanded. svc names the service for errors ("" for
// the app).
func (s *Server) resolveMap(r *envResolver, a *app.App, m map[string]string, svc string, pw map[string]string) (map[string]string, []app.DBLink, map[string]*app.AddrEnv, error) {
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
	var addrs map[string]*app.AddrEnv
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if db, ok := linked[k]; ok {
			return nil, nil, nil, fmt.Errorf("env %q is both set (or in an env group) and linked to database %q", k, db)
		}
		v := m[k]
		if ref, whole := app.WholeEnvRef(v); whole {
			d, err := r.db(ref.Name)
			if err != nil {
				return nil, nil, nil, err
			}
			if d != nil {
				l, err := dbRefLink(d, k, ref)
				if err != nil {
					return nil, nil, nil, err
				}
				links = append(links, l)
				if pw[d.ID], err = s.store.DBPassword(d.ID); err != nil {
					return nil, nil, nil, err
				}
				continue
			}
		}
		r.stack = []string{at + "." + k}
		addr, err := r.addrEnv(v)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("env %s: %w", k, err)
		}
		if addr != nil {
			for i, seg := range addr.Segments {
				if seg, err = r.expand(seg); err == nil {
					seg, err = r.secrets(seg)
				}
				if err != nil {
					return nil, nil, nil, fmt.Errorf("env %s: %w", k, err)
				}
				addr.Segments[i] = seg
			}
			if addrs == nil {
				addrs = map[string]*app.AddrEnv{}
			}
			addrs[k] = addr
			continue
		}
		if v, err = r.expand(v); err != nil {
			return nil, nil, nil, fmt.Errorf("env %s: %w", k, err)
		}
		if env[k], err = r.secrets(v); err != nil {
			return nil, nil, nil, fmt.Errorf("env %s: %w", k, err)
		}
	}
	return env, links, addrs, nil
}

func (s *Server) newEnvResolver(a *app.App) *envResolver {
	return &envResolver{s: s, top: a, groups: map[string]*app.EnvGroup{}, apps: map[string]*app.App{a.Name: a},
		dbs: map[string]*app.Database{}, merged: map[string]map[string]string{},
		stores: map[string]*app.SecretStore{}, sess: secretstore.NewSession()}
}

// dbRefLink turns KEY=${{db.PART}} into a link of the database.
func dbRefLink(d *app.Database, key string, ref app.EnvRef) (app.DBLink, error) {
	l := app.DBLink{DB: d.ID, Name: d.Name, Kind: d.Kind}
	part, ok := app.DBRefPart(d.Kind, ref.Key)
	if !ok {
		return l, fmt.Errorf("env %s: database %q has no %s (it has %s)", key, ref.Name, ref.Key, strings.Join(app.DBRefKeys(d.Kind), ", "))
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

// addrRef resolves ref when it is a reference to an app's service
// address (app.AddrRefKeys): ${{api.HOSTPORT}} for the app's first
// service with a port, unless the app has an env key of that name,
// ${{api.worker.HOSTPORT}} for a named service, or
// ${{api.web--smtp.HOSTPORT}} for an extra port of one.
func (r *envResolver) addrRef(ref app.EnvRef) (app.AddrRef, bool, error) {
	part, isKey := app.AddrRefKeys[ref.Key]
	if ref.Service == "" && !isKey {
		return app.AddrRef{}, false, nil
	}
	t, err := r.app(ref.Name)
	if err != nil {
		return app.AddrRef{}, false, err
	}
	if t == nil {
		if ref.Service != "" {
			return app.AddrRef{}, false, fmt.Errorf("%s: no app %q in %s/%s", ref, ref.Name, r.top.Project, r.top.Environment)
		}
		return app.AddrRef{}, false, nil // a database's HOST, PORT, HOSTPORT
	}
	if ref.Service == "" {
		m, err := r.mergedEnv(t)
		if err != nil {
			return app.AddrRef{}, false, fmt.Errorf("%s: %w", ref, err)
		}
		if _, ok := m[ref.Key]; ok {
			return app.AddrRef{}, false, nil // the app's own env wins
		}
	}
	if !isKey {
		return app.AddrRef{}, false, fmt.Errorf("%s: a service's address has %s", ref, strings.Join(slices.Sorted(maps.Keys(app.AddrRefKeys)), ", "))
	}
	var sv *app.Service
	if svc, extra := app.SplitExtraRef(ref.Service); extra != "" {
		// ${{api.web--smtp.HOSTPORT}}: an extra port of a service.
		if sv = t.Service(svc); sv == nil {
			return app.AddrRef{}, false, fmt.Errorf("%s: app %q has no service %q", ref, ref.Name, svc)
		}
		if sv.ExtraPort(extra) == nil {
			return app.AddrRef{}, false, fmt.Errorf("%s: service %s of app %q has no extra port %q", ref, svc, ref.Name, extra)
		}
		return app.AddrRef{Service: t.ExtraConsulName(svc, extra), Part: part, App: ref.Name, Svc: svc}, true, nil
	}
	if ref.Service != "" {
		if sv = t.Service(ref.Service); sv == nil {
			return app.AddrRef{}, false, fmt.Errorf("%s: app %q has no service %q", ref, ref.Name, ref.Service)
		}
		if sv.Port == 0 {
			return app.AddrRef{}, false, fmt.Errorf("%s: service %s of app %q has no port", ref, ref.Service, ref.Name)
		}
	} else {
		for i := range t.Services {
			if t.Services[i].Port > 0 {
				sv = &t.Services[i]
				break
			}
		}
		if sv == nil {
			return app.AddrRef{}, false, fmt.Errorf("%s: app %q has no service with a port", ref, ref.Name)
		}
	}
	return app.AddrRef{Service: t.ConsulName(sv.Name), Part: part, App: ref.Name, Svc: sv.Name}, true, nil
}

// addrEnv splits v at its service address references (nil when it has
// none); the text around them is left unresolved.
func (r *envResolver) addrEnv(v string) (*app.AddrEnv, error) {
	if strings.ContainsRune(v, 0) {
		return nil, errors.New("a value cannot contain a NUL character")
	}
	var refs []app.AddrRef
	text, err := app.ReplaceEnvRefs(v, func(ref app.EnvRef) (string, error) {
		a, ok, err := r.addrRef(ref)
		if err != nil || !ok {
			return ref.String(), err
		}
		refs = append(refs, a)
		return "\x00", nil
	})
	if err != nil || len(refs) == 0 {
		return nil, err
	}
	if len(refs) > app.MaxAddrRefs {
		return nil, fmt.Errorf("at most %d service addresses in one value", app.MaxAddrRefs)
	}
	return &app.AddrEnv{Segments: strings.Split(text, "\x00"), Refs: refs}, nil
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
		if ref.Service != "" {
			at = ref.Name + "." + ref.Service + "." + ref.Key
		}
		t, err := r.app(ref.Name)
		if err != nil {
			return "", err
		}
		if t != nil && ref.Service != "" {
			return "", fmt.Errorf("${{%s}} is a service address, known only on the node: reference it in this app's own env or files, not through another app's env", at)
		}
		if t == nil {
			if ref.Service != "" {
				return "", fmt.Errorf("${{%s}}: no app %q in %s/%s", at, ref.Name, r.top.Project, r.top.Environment)
			}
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
		if _, ok := app.AddrRefKeys[ref.Key]; ok {
			return "", fmt.Errorf("${{%s}} is a service address, known only on the node: reference it in this app's own env or files, not through another app's env", at)
		}
		return "", fmt.Errorf("${{%s}}: app %q has no env %s (nor %s, %s)", at, ref.Name, ref.Key, strings.Join(app.AppRefKeys, ", "), strings.Join(slices.Sorted(maps.Keys(app.AddrRefKeys)), ", "))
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
		}
		next = withFiles(a, sv.Name, resolvedItems(a, sv.Name, next))
		if maps.Equal(cur, next) {
			continue
		}
		if err := s.store.PutVar("default", path, next); err != nil {
			return err
		}
	}
	return nil
}

// resolvedItems adds service svc's resolved env and the text of its
// address references (render.ResolvedAddrsKey) to the items of its link
// variable (a copy; items unchanged without a resolved env).
func resolvedItems(a *app.App, svc string, items map[string]string) map[string]string {
	if a.Resolved == nil {
		return items
	}
	out := maps.Clone(items)
	if out == nil {
		out = map[string]string{}
	}
	env, _ := a.Resolved.ForService(svc)
	b, _ := json.Marshal(env)
	out[render.ResolvedEnvKey] = string(b)
	delete(out, render.ResolvedAddrsKey)
	if addrs := a.Resolved.AddrsFor(svc); len(addrs) > 0 {
		out[render.ResolvedAddrsKey] = render.AddrsItem(addrs)
	}
	return out
}

// appAddrItems sets the text of the app's own address references
// (App.AppAddrs) in the items of a one-off job's link variable (cron
// entries, the release command, runs), which copy the first service's.
func appAddrItems(a *app.App, items map[string]string) map[string]string {
	addrs := a.AppAddrs()
	if _, had := items[render.ResolvedAddrsKey]; !had && len(addrs) == 0 {
		return items
	}
	out := maps.Clone(items)
	if out == nil {
		out = map[string]string{}
	}
	delete(out, render.ResolvedAddrsKey)
	if len(addrs) > 0 {
		out[render.ResolvedAddrsKey] = render.AddrsItem(addrs)
	}
	return out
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
		EnvRotate   *rotateBody        `json:"env_rotate"` // envrotate.go
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		httpErr(w, 400, err)
		return
	}
	g, err := s.store.GetEnvGroup(project, env, r.PathValue("group"))
	missing := errors.Is(err, store.ErrNotFound)
	if missing {
		g = &app.EnvGroup{Project: project, Environment: env, Name: r.PathValue("group")}
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	var rotated []string
	if in.EnvRotate != nil {
		if in.Env != nil || in.EnvImport != nil {
			httpErr(w, 422, errors.New("env_rotate and env or env_import: one or the other"))
			return
		}
		if missing { // a new group: nothing to rotate
			httpErr(w, 404, fmt.Errorf("env group %s not found", g.Name))
			return
		}
		if _, err := decodeRotate(in.EnvRotate); err != nil {
			httpErr(w, 422, err)
			return
		}
		pe, keys, err := rotateGroup(g, in.EnvRotate)
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		in.Env, rotated = pe, keys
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
	if rotated != nil {
		rec := httptest.NewRecorder()
		s.saveEnvGroup(rec, r, g)
		copyRecorded(w, rec)
		if rec.Code == http.StatusOK && !s.dryRun(r) {
			s.secretRotated(r, g.Project, g.Name, rotated)
		}
		return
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
	out := map[string]any{"group": s.groupView(g, apps), "rollout": rollout}
	if warn := s.groupCredentialWarnings(g); len(warn) > 0 {
		out["warnings"] = warn // credentials in env values (credentials.go)
	}
	writeJSON(w, out)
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
