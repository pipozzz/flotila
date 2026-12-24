package paasimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/compose"
	"github.com/pipozzz/flotila/internal/yamlx"
)

// RenderPort is the port Render gives a web service without PORT in its
// env (it listens on $PORT).
const RenderPort = 10000

// renderPlans: instance types → cpu (MHz) and memory (MB).
var renderPlans = map[string][2]int{
	"free": {100, 512}, "starter": {500, 512}, "standard": {1000, 2048}, "pro": {2000, 4096},
	"pro plus": {4000, 8192}, "pro max": {4000, 16384}, "pro ultra": {8000, 32768},
}

// renderDBPlans: legacy Postgres and Key Value plans → memory (MB); new
// Postgres plans carry it in the name (basic-1gb, pro-8gb).
var renderDBPlans = map[string]int{
	"free": 256, "starter": 256, "standard": 1024, "pro": 4096, "pro plus": 8192,
}

var renderKVPlans = map[string]int{
	"free": 64, "starter": 256, "standard": 1024, "pro": 5120, "pro plus": 10240,
}

var planMemRe = regexp.MustCompile(`-([0-9]+)(mb|gb)$`)

// native runtimes Render builds from source: flotila uses Railpack.
var renderNative = []string{"node", "python", "ruby", "go", "rust", "elixir", "php", "java", "bun", "deno"}

type rconv struct {
	*conv
	o      Options
	dbs    map[string]string // render database / key value name → flotila name
	groups map[string]string // render env group → flotila name
	apps   map[string]*rapp  // render service name → app
	planOn []string          // services whose plan set resources
}

type rapp struct {
	name    string // flotila name
	typ     string
	domains []string
	a       *app.App
	counts  []bool
	origin  string // build origin: crons join the app with the same one
	links   map[string]*app.DBLink
}

// Render converts a render.yaml Blueprint into a flotila.yaml: each
// service one app, cron jobs cron entries of the app built from the same
// code, Postgres databases and Key Value instances databases, env groups
// env groups of the environment.
func Render(data []byte, o Options) (*app.ProjectFile, []string, error) {
	js, err := yamlx.ToJSON(data)
	if err != nil {
		return nil, nil, fmt.Errorf("parse: %w", err)
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(js))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil || doc == nil {
		return nil, nil, errors.New("parse: not a render.yaml (a map with services)")
	}
	c := &rconv{conv: newConv(), o: o, dbs: map[string]string{}, groups: map[string]string{}, apps: map[string]*rapp{}}
	project := o.Project
	env := o.Environment
	if env == "" {
		env = "production"
	}
	// Blueprints with projects: the environment of the requested name (or
	// the first one).
	if projects := asList(doc["projects"]); len(projects) > 0 {
		p := asMap(projects[0])
		if len(projects) > 1 {
			c.warn("", "%d projects: only the first (%s) is converted", len(projects), str(p["name"]))
		}
		if project == "" {
			project = compose.Name(str(p["name"]))
		}
		envs := asList(p["environments"])
		pick := map[string]any(nil)
		for _, e := range envs {
			if compose.Name(str(asMap(e)["name"])) == env {
				pick = asMap(e)
			}
		}
		if pick == nil && len(envs) > 0 {
			pick = asMap(envs[0])
			c.warn("", "no environment %s in project %s: its environment %s is converted", env, str(p["name"]), str(pick["name"]))
		}
		for _, k := range []string{"services", "databases", "envVarGroups"} {
			doc[k] = append(asList(doc[k]), asList(pick[k])...)
		}
	}
	if project == "" {
		return nil, nil, errors.New("project: give one (a render.yaml has no name)")
	}
	if err := app.ValidProject(project); err != nil {
		return nil, nil, err
	}
	if err := app.ValidSegment("environment", env); err != nil {
		return nil, nil, err
	}
	services, databases := asList(doc["services"]), asList(doc["databases"])
	if len(services) == 0 && len(databases) == 0 {
		return nil, nil, errors.New("no services or databases: not a render.yaml?")
	}
	for _, k := range []string{"previewsEnabled", "previews"} {
		if doc[k] != nil {
			c.warn("", "%s: PR previews are a project setting in flotila (previews); not converted", k)
		}
	}

	out := app.EnvironmentFile{Databases: map[string]map[string]any{}, Apps: map[string]map[string]any{}, EnvGroups: map[string]app.EnvGroupFile{}}

	// Databases and Key Value first: env refers to them.
	for _, v := range databases {
		d := asMap(v)
		n := str(d["name"])
		name := c.unique(n, "db")
		c.dbs[n] = name
		out.Databases[name] = c.database(n, d)
	}
	for _, v := range services {
		s := asMap(v)
		if t := str(s["type"]); t == "keyvalue" || t == "redis" {
			n := str(s["name"])
			name := c.unique(n, "redis")
			c.dbs[n] = name
			out.Databases[name] = c.keyValue(n, s)
		}
	}

	// Env groups.
	for _, v := range asList(doc["envVarGroups"]) {
		g := asMap(v)
		n := str(g["name"])
		gn := compose.Name(n)
		if gn == "" || c.groups[n] != "" {
			c.warn("", "env group %q: no name or twice: skipped", n)
			continue
		}
		if gn != n {
			c.warn(n, "env group named %s in flotila", gn)
		}
		c.groups[n] = gn
		vars := map[string]string{}
		c.envVars("env group "+n, asList(g["envVars"]), vars, nil, nil)
		ge := map[string]any{}
		for k, v := range vars {
			ge[k] = v
		}
		out.EnvGroups[gn] = app.EnvGroupFile{Env: ge}
	}

	// Services: names first (env refers to other services).
	var crons []map[string]any
	for _, v := range services {
		s := asMap(v)
		n, t := str(s["name"]), str(s["type"])
		switch t {
		case "keyvalue", "redis":
		case "cron":
			crons = append(crons, s)
		case "web", "worker", "pserv", "background_worker", "static":
			r := &rapp{name: c.unique(n, "app"), typ: t, links: map[string]*app.DBLink{}}
			c.apps[n] = r
			for _, d := range asList(s["domains"]) {
				d := strings.ToLower(strings.TrimSpace(str(d)))
				if app.ValidDomain(d) {
					r.domains = append(r.domains, d)
				} else {
					c.warn(n, "domain %q is not a valid domain: dropped", d)
				}
			}
		default:
			c.warn(n, "service type %q not known: skipped", t)
		}
	}
	for _, v := range services {
		s := asMap(v)
		if r := c.apps[str(s["name"])]; r != nil {
			c.service(str(s["name"]), s, r)
		}
	}
	for _, s := range crons {
		c.cron(str(s["name"]), s)
	}
	for _, n := range slices.Sorted(maps.Keys(c.apps)) {
		r := c.apps[n]
		for _, dn := range slices.Sorted(maps.Keys(r.links)) {
			r.a.Databases = append(r.a.Databases, *r.links[dn])
		}
		if len(r.a.Env) == 0 {
			r.a.Env = nil
		}
		out.Apps[r.name] = appEntry(r.a, r.counts)
	}
	if len(c.planOn) > 0 {
		c.warn("", "plans of %s: cpu and memory_mb reserve Render's instance size (1 CPU = 1000 MHz); right-size them once they run", strings.Join(c.planOn, ", "))
	}
	if slices.ContainsFunc(slices.Collect(maps.Values(c.apps)), func(r *rapp) bool { return r.a.Source != nil }) {
		c.warn("", "pushes build once the repository is connected (a GitHub App, GitLab or Gitea connection, or a deploy hook)")
	}
	if len(out.Databases) == 0 {
		out.Databases = nil
	}
	if len(out.EnvGroups) == 0 {
		out.EnvGroups = nil
	}
	c.finish()
	return &app.ProjectFile{Project: project, Environments: map[string]app.EnvironmentFile{env: out}}, c.warnings, nil
}

// database: a Postgres database.
func (c *rconv) database(n string, d map[string]any) map[string]any {
	e := map[string]any{"kind": "postgres"}
	if v := str(d["postgresMajorVersion"]); v != "" {
		if regexp.MustCompile(`^[0-9]{2}$`).MatchString(v) {
			e["version"] = v + "-alpine"
		} else {
			c.warn(n, "postgresMajorVersion %q not understood: flotila's default", v)
		}
	}
	plan := strings.ToLower(str(d["plan"]))
	if m := planMemRe.FindStringSubmatch(plan); m != nil {
		mb, _ := asInt(m[1])
		if m[2] == "gb" {
			mb *= 1024
		}
		e["memory_mb"] = max(mb, 64)
	} else if mb, ok := renderDBPlans[plan]; ok {
		e["memory_mb"] = mb
	} else if plan != "" {
		c.warn(n, "plan %s not known: flotila's default memory", plan)
	}
	if r := len(asList(d["readReplicas"])); r > 0 {
		e["replicas"] = min(r, 4)
		c.warn(n, "read replicas: %d replicas serve the read-only service; link apps with replica: true to read from them", min(r, 4))
	}
	if ha := asMap(d["highAvailability"]); ha != nil && str(ha["enabled"]) == "true" {
		if e["replicas"] == nil {
			e["replicas"] = 1
		}
		e["failover"] = map[string]any{} // on, after 60 s
		c.warn(n, "high availability: a replica with automatic failover (fenced when the primary's node is down)")
	}
	for _, k := range []string{"databaseName", "user"} {
		if d[k] != nil {
			c.warn(n, "%s %s: flotila's database is named like itself and its user is %s; links give apps the URL", k, str(d[k]), app.DBUser)
		}
	}
	if d["diskSizeGB"] != nil {
		c.warn(n, "diskSizeGB: flotila's volume grows with the node's disk (no size)")
	}
	if len(asList(d["ipAllowList"])) > 0 {
		c.warn(n, "ipAllowList: flotila databases are reachable only from linked apps (flotila proxy for you)")
	}
	c.warn(n, "data is not migrated: pg_dump the Render database and restore it into the new one (flotila proxy, or a dump through the database's shell)")
	return e
}

// keyValue: a Key Value (Valkey) or old Redis instance.
func (c *rconv) keyValue(n string, s map[string]any) map[string]any {
	kind := "valkey"
	if str(s["type"]) == "redis" {
		kind = "redis"
	}
	e := map[string]any{"kind": kind}
	if mb, ok := renderKVPlans[strings.ToLower(str(s["plan"]))]; ok {
		e["memory_mb"] = mb
	}
	if p := str(s["maxmemoryPolicy"]); p != "" {
		if slices.Contains(app.RedisPolicies, p) {
			e["redis"] = map[string]any{"maxmemory_policy": p}
		} else {
			c.warn(n, "maxmemoryPolicy %q not known: the default (noeviction)", p)
		}
	}
	if len(asList(s["ipAllowList"])) > 0 {
		c.warn(n, "ipAllowList: flotila databases are reachable only from linked apps")
	}
	return e
}

// runtime: the service's runtime (old Blueprints call it env).
func runtime(s map[string]any) string {
	if r := str(s["runtime"]); r != "" {
		return r
	}
	if str(s["type"]) == "static" {
		return "static"
	}
	return str(s["env"])
}

// build fills the app's image or source; origin identifies the code (a
// cron of the same code joins the app).
func (c *rconv) build(n string, s map[string]any, a *app.App) (origin string) {
	rt := runtime(s)
	root := cleanRel(str(s["rootDir"]))
	switch {
	case rt == "image":
		img := asMap(s["image"])
		a.Image = lit(str(img["url"]))
		if a.Image == "" {
			c.warn(n, "runtime image without image.url: set image")
		}
		if img["creds"] != nil {
			c.warn(n, "image credentials: add the registry's login under Registries (per host)")
		}
		return "image\x00" + a.Image
	case rt == "docker":
		a.Source = c.source(str(s["repo"]), str(s["branch"]), c.o)
		a.Source.Builder = app.BuilderDockerfile
		ctx := path.Join(root, cleanRel(str(s["dockerContext"])))
		df := path.Join(root, cleanRel(str(s["dockerfilePath"])))
		if df == "." || df == root {
			df = path.Join(root, "Dockerfile")
		}
		ctx = cleanRel(ctx)
		if ctx != "" {
			rel := strings.TrimPrefix(df, ctx+"/")
			if rel == df {
				c.warn(n, "dockerfilePath %s is outside the context %s: flotila reads the Dockerfile in the context", df, ctx)
				rel = "Dockerfile"
			}
			df = rel
		}
		a.Source.Context = ctx
		if df != "Dockerfile" {
			a.Source.Dockerfile = df
		}
	case rt == "static":
		a.Source = c.source(str(s["repo"]), str(s["branch"]), c.o)
		a.Source.Context = root
		st := &app.StaticSite{Command: lit(str(s["buildCommand"])), Dir: cleanRel(str(s["staticPublishPath"]))}
		if root != "" {
			st.Dir = cleanRel(strings.TrimPrefix(st.Dir, root+"/"))
		}
		for _, v := range asList(s["routes"]) {
			r := asMap(v)
			src, dst := str(r["source"]), str(r["destination"])
			switch {
			case str(r["type"]) == "rewrite" && (src == "/*" || src == "/**") && dst == "/index.html":
				st.SPA = true
			case str(r["type"]) == "redirect" && !strings.Contains(dst, "*") && !strings.Contains(dst, "/:"):
				st.Redirects = append(st.Redirects, app.StaticRedirect{From: src, To: dst, Code: 301})
			default:
				c.warn(n, "route %s %s → %s is not converted", str(r["type"]), src, dst)
			}
		}
		if s["headers"] != nil {
			c.warn(n, "headers are not converted: set them in the service's headers (set)")
		}
		a.Source.Builder = app.BuilderStatic
		a.Source.Static = st
	default:
		if rt != "" && !slices.Contains(renderNative, rt) {
			c.warn(n, "runtime %s: built with Railpack, which detects the language itself", rt)
		}
		a.Source = c.source(str(s["repo"]), str(s["branch"]), c.o)
		a.Source.Builder = app.BuilderRailpack
		a.Source.Context = root
		if b := strings.TrimSpace(str(s["buildCommand"])); b != "" {
			a.Source.BuildArgs = map[string]string{"RAILPACK_BUILD_CMD": lit(b)}
		}
	}
	if f := asMap(s["buildFilter"]); f != nil {
		for _, p := range asList(f["paths"]) {
			a.Source.WatchPaths = append(a.Source.WatchPaths, str(p))
		}
		for _, p := range asList(f["ignoredPaths"]) {
			a.Source.WatchPaths = append(a.Source.WatchPaths, "!"+str(p))
		}
	}
	b, _ := json.Marshal([]any{rt, a.Source.Repo, a.Source.Ref, a.Source.Context, a.Source.Dockerfile})
	return string(b)
}

func cleanRel(p string) string {
	p = strings.Trim(path.Clean("/"+strings.TrimSpace(p)), "/")
	return p
}

func (c *rconv) plan(n string, s map[string]any) (cpu, mem int) {
	plan := strings.ToLower(strings.TrimSpace(str(s["plan"])))
	if plan == "" {
		return 0, 0
	}
	r, ok := renderPlans[plan]
	if !ok {
		c.warn(n, "plan %s not known: flotila's default cpu and memory", plan)
		return 0, 0
	}
	if !slices.Contains(c.planOn, n) {
		c.planOn = append(c.planOn, n)
	}
	return r[0], r[1]
}

// service converts a web, worker, private or static service.
func (c *rconv) service(n string, s map[string]any, r *rapp) {
	a := &app.App{Env: map[string]string{}}
	r.a = a
	r.origin = c.build(n, s, a)
	rt := runtime(s)
	c.envVars(n, asList(s["envVars"]), a.Env, r, &a.EnvGroups)

	sv := app.Service{Name: "web"}
	switch r.typ {
	case "worker", "background_worker":
		sv.Name = "worker"
	default:
		sv.Port = RenderPort
		if v, ok := asInt(a.Env["PORT"]); ok && v > 0 && v < 65536 {
			sv.Port = v
		} else if a.Source == nil {
			a.Env["PORT"] = fmt.Sprint(RenderPort) // git builds get PORT from flotila
		}
		if rt == "static" {
			sv.Port = 8080
		}
		if r.typ == "pserv" {
			c.warn(n, "private service: no domain; other apps reach it at ${{%s.web.HOSTPORT}}", r.name)
		} else {
			sv.Domains = r.domains
			if len(sv.Domains) == 0 {
				c.warn(n, "no domain: add domains to the web service to reach it")
			}
		}
		if h := str(s["healthCheckPath"]); h != "" && rt != "static" {
			sv.Health = h
		}
		for _, v := range asList(s["ipAllowList"]) {
			if src := str(asMap(v)["source"]); src != "" && r.typ != "pserv" {
				sv.AllowIPs = append(sv.AllowIPs, src)
			}
		}
	}
	if rt != "static" {
		cmd := str(s["startCommand"])
		if rt == "docker" || rt == "image" {
			cmd = str(s["dockerCommand"])
		}
		sv.Command = command(cmd)
	}
	if p := strings.TrimSpace(str(s["preDeployCommand"])); p != "" {
		a.Release = command(p)
	}
	sv.CPU, sv.MemoryMB = c.plan(n, s)
	set := false
	if v, ok := asInt(s["numInstances"]); ok && s["numInstances"] != nil {
		sv.Count, set = min(max(v, 0), 100), true
	}
	if sc := asMap(s["scaling"]); sc != nil {
		mn, _ := asInt(sc["minInstances"])
		mx, _ := asInt(sc["maxInstances"])
		cpu, _ := asInt(sc["targetCPUPercent"])
		memp, _ := asInt(sc["targetMemoryPercent"])
		sv.Autoscale = &app.Autoscale{Min: max(mn, 1), Max: min(max(mx, mn, 1), 100), CPU: cpu, Memory: memp}
		if cpu == 0 && memp == 0 {
			sv.Autoscale.CPU = 70
		}
		c.warn(n, "scaling: autoscale between %d and %d instances (needs the autoscaler component)", sv.Autoscale.Min, sv.Autoscale.Max)
	}
	if d := asMap(s["disk"]); d != nil {
		vn := compose.Name(str(d["name"]))
		if vn == "" {
			vn = "data"
		}
		sv.Volumes = []app.Volume{{Name: vn, Path: str(d["mountPath"])}}
		c.warn(n, "disk %s at %s: a volume on one node (no size: it grows with the node's disk); its data is not migrated", vn, str(d["mountPath"]))
		if sv.Count > 1 {
			sv.Count = 1
		}
		if sv.Autoscale != nil {
			sv.Autoscale = nil
			c.warn(n, "scaling dropped: a service with a volume runs one instance")
		}
	}
	if v, ok := asInt(s["maxShutdownDelaySeconds"]); ok && s["maxShutdownDelaySeconds"] != nil {
		// Seconds between SIGTERM and SIGKILL (Render allows 1-300):
		// the shutdown's timeout.
		sv.Shutdown = &app.Shutdown{Timeout: strconv.Itoa(max(1, min(v, int(app.MaxShutdownTimeout.Seconds())))) + "s"}
	}
	for _, k := range []string{"region", "registryCredential"} {
		if s[k] != nil {
			c.warn(n, "%s is not converted", k)
		}
	}
	if s["pullRequestPreviewsEnabled"] != nil || s["previews"] != nil {
		c.warn(n, "previews: PR previews are a project setting in flotila (previews); not converted")
	}
	a.Services = []app.Service{sv}
	r.counts = []bool{set}
}

// cron: a cron job joins the app built from the same code, or becomes an
// app of its own whose only service runs no instance.
func (c *rconv) cron(n string, s map[string]any) {
	cmd := str(s["startCommand"])
	if rt := runtime(s); rt == "docker" || rt == "image" {
		cmd = str(s["dockerCommand"])
	}
	cr := app.Cron{Name: compose.Name(n), Schedule: strings.TrimSpace(str(s["schedule"])), Command: command(cmd)}
	if cr.Name == "" {
		cr.Name = "cron"
	}
	cr.CPU, cr.MemoryMB = c.plan(n, s)
	tmp := &app.App{Env: map[string]string{}}
	origin := c.build(n, s, tmp)
	var host *rapp
	for _, k := range slices.Sorted(maps.Keys(c.apps)) {
		if c.apps[k].origin == origin && c.apps[k].a != nil {
			host = c.apps[k]
			break
		}
	}
	if host != nil {
		if len(asList(s["envVars"])) > 0 {
			c.warn(n, "cron job of app %s: it runs with that app's env (its own envVars are not converted)", host.name)
		}
		for _, x := range host.a.Cron {
			if x.Name == cr.Name {
				cr.Name += "-2"
			}
		}
		host.a.Cron = append(host.a.Cron, cr)
		c.warn(n, "a cron entry of app %s (built from the same code)", host.name)
		return
	}
	r := &rapp{name: c.unique(n, "cron"), typ: "cron", links: map[string]*app.DBLink{}, a: tmp, origin: origin}
	c.apps[n] = r
	c.envVars(n, asList(s["envVars"]), tmp.Env, r, &tmp.EnvGroups)
	tmp.Services = []app.Service{{Name: "worker", Count: 0}}
	tmp.Cron = []app.Cron{cr}
	r.counts = []bool{true}
	c.warn(n, "cron job: app %s with the cron entry; its worker service runs no instance (count 0)", r.name)
	if len(cr.Command) == 0 {
		c.warn(n, "no startCommand: set the cron entry's command")
	}
}

// envVars converts envVars into env (values), links (fromDatabase,
// fromService of a Key Value), references (fromService envVarKey) and
// env groups (fromGroup). r and groups are nil for an env group.
func (c *rconv) envVars(subj string, list []any, env map[string]string, r *rapp, groups *[]string) {
	var generated, asked []string
	for _, v := range list {
		e := asMap(v)
		k := str(e["key"])
		if g := str(e["fromGroup"]); g != "" {
			switch {
			case groups == nil:
				c.warn(subj, "fromGroup %s inside a group: skipped", g)
			case c.groups[g] == "":
				c.warn(subj, "env group %s is not in the file: skipped", g)
			case !slices.Contains(*groups, c.groups[g]):
				*groups = append(*groups, c.groups[g])
			}
			continue
		}
		if k == "" || !c.envKey(subj, k) {
			continue
		}
		switch {
		case e["value"] != nil:
			env[k] = lit(str(e["value"]))
		case str(e["generateValue"]) == "true":
			env[k] = randomSecret()
			generated = append(generated, k)
		case str(e["sync"]) == "false":
			env[k] = c.placeholder(k)
			asked = append(asked, k)
		case e["fromDatabase"] != nil:
			ref := asMap(e["fromDatabase"])
			c.linkEnv(subj, k, str(ref["name"]), str(ref["property"]), r)
		case e["fromService"] != nil:
			ref := asMap(e["fromService"])
			name, typ := str(ref["name"]), str(ref["type"])
			if typ == "keyvalue" || typ == "redis" || (c.dbs[name] != "" && c.apps[name] == nil) {
				c.linkEnv(subj, k, name, str(ref["property"]), r)
				continue
			}
			c.serviceRef(subj, k, name, ref, env)
		default:
			c.warn(subj, "env %s has no value: skipped", k)
		}
	}
	if len(generated) > 0 {
		c.warn(subj, "env %s: generated random values (generateValue); the file holds them, so keep it private", strings.Join(generated, ", "))
	}
	if len(asked) > 0 {
		c.warn(subj, "env %s: sync: false (set in Render's dashboard): placeholders to fill in", strings.Join(asked, ", "))
	}
}

// linkEnv links the app to a database for one env key.
func (c *rconv) linkEnv(subj, key, name, prop string, r *rapp) {
	db := c.dbs[name]
	if r == nil {
		c.warn(subj, "env %s from %s: env groups cannot link databases: skipped (link it in each app)", key, name)
		return
	}
	if db == "" {
		c.warn(subj, "env %s: %s is not in the file: skipped", key, name)
		return
	}
	l := r.links[db]
	if l == nil {
		l = &app.DBLink{DB: db}
		r.links[db] = l
	}
	switch prop {
	case "connectionString", "":
		if l.Env != "" && l.Env != key {
			// One URL per link: a second name gets its own link.
			r.links[db+"\x00"+key] = &app.DBLink{DB: db, Env: key}
			return
		}
		l.Env = key
	case "host", "port", "hostport", "user", "password", "database":
		if l.EnvParts == nil {
			l.EnvParts = map[string]string{}
		}
		l.EnvParts[prop] = key
	default:
		c.warn(subj, "env %s: property %s of %s not known: skipped", key, prop, name)
	}
}

// serviceRef: a value of another service. envVarKey becomes a
// ${{app.KEY}} reference, host/port/hostport the service's address inside
// the cluster (${{app.web.HOSTPORT}}), like Render's private network.
func (c *rconv) serviceRef(subj, key, name string, ref map[string]any, env map[string]string) {
	t := c.apps[name]
	if t == nil {
		c.warn(subj, "env %s: service %s is not in the file: skipped", key, name)
		return
	}
	if k := str(ref["envVarKey"]); k != "" {
		env[key] = "${{" + t.name + "." + k + "}}"
		return
	}
	prop := str(ref["property"])
	if part, ok := map[string]string{"host": "HOST", "port": "PORT", "hostport": "HOSTPORT"}[prop]; ok {
		if t.typ == "worker" || t.typ == "background_worker" {
			env[key] = c.placeholder(key)
			c.warn(subj, "env %s: the %s of %s: a worker has no port in flotila; set %s", key, prop, name, key)
			return
		}
		env[key] = "${{" + t.name + ".web." + part + "}}"
		return
	}
	if len(t.domains) == 0 || t.typ == "pserv" {
		env[key] = c.placeholder(key)
		c.warn(subj, "env %s: the %s of %s: flotila apps reach each other through domains; give %s one and set %s", key, prop, name, t.name, key)
		return
	}
	switch prop {
	case "host":
		env[key] = t.domains[0]
	case "hostport":
		env[key] = t.domains[0] + ":443"
	case "port":
		env[key] = "443"
	default:
		env[key] = "https://" + t.domains[0]
	}
	c.warn(subj, "env %s: the %s of %s is its domain %s (https)", key, prop, name, t.domains[0])
}
