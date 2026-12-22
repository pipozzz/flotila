package paasimport

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/compose"
)

// HerokuPort is the port a Heroku web process gets: it listens on $PORT,
// which flotila sets to the service's port for git builds.
const HerokuPort = 5000

// herokuSizes: dyno sizes → cpu (MHz) and memory (MB), roughly.
var herokuSizes = map[string][2]int{
	"free": {500, 512}, "hobby": {500, 512}, "eco": {500, 512}, "basic": {500, 512},
	"standard-1x": {500, 512}, "standard-2x": {1000, 1024},
	"performance-m": {2000, 2560}, "performance-l": {8000, 14336},
	"performance-l-ram": {4000, 30720}, "performance-xl": {8000, 63488}, "performance-2xl": {16000, 129024},
	"private-s": {1000, 1024}, "private-m": {2000, 2560}, "private-l": {8000, 14336},
	"shield-s": {1000, 1024}, "shield-m": {2000, 2560}, "shield-l": {8000, 14336},
}

// herokuAddons: add-on services that become flotila databases: the kind,
// the flotila name and the config var Heroku sets (attachment name + _URL).
var herokuAddons = map[string]struct{ kind, name, attach string }{
	"heroku-postgresql": {"postgres", "db", "DATABASE"},
	"heroku-redis":      {"redis", "redis", "REDIS"},
	"rediscloud":        {"redis", "redis", "REDISCLOUD"},
	"jawsdb":            {"mysql", "mysql", "JAWSDB"},
	"jawsdb-maria":      {"mariadb", "mariadb", "JAWSDB_MARIA"},
	"cleardb":           {"mysql", "mysql", "CLEARDB_DATABASE"},
}

type herokuProc struct{ name, cmd string }

var procRe = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*:\s*(.*)$`)

// parseProcfile reads "type: command" lines.
func (c *conv) parseProcfile(b []byte) []herokuProc {
	var out []herokuProc
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		m := procRe.FindStringSubmatch(l)
		if m == nil || strings.TrimSpace(m[2]) == "" {
			c.warn("Procfile", "line %d is not \"type: command\": skipped", n)
			continue
		}
		if slices.ContainsFunc(out, func(p herokuProc) bool { return p.name == m[1] }) {
			c.warn("Procfile", "process type %s twice: the last one is used", m[1])
			out = slices.DeleteFunc(out, func(p herokuProc) bool { return p.name == m[1] })
		}
		out = append(out, herokuProc{m[1], strings.TrimSpace(m[2])})
	}
	return out
}

// herokuApp is app.json (the fields read).
type herokuApp struct {
	Name         string                     `json:"name"`
	Description  string                     `json:"description"`
	Repository   string                     `json:"repository"`
	Stack        string                     `json:"stack"`
	Image        string                     `json:"image"`
	Env          map[string]json.RawMessage `json:"env"`
	Addons       []json.RawMessage          `json:"addons"`
	Formation    json.RawMessage            `json:"formation"`
	Buildpacks   []struct{ URL string }     `json:"buildpacks"`
	Scripts      map[string]any             `json:"scripts"`
	Environments map[string]any             `json:"environments"`
}

type formation struct {
	Quantity *int   `json:"quantity"`
	Size     string `json:"size"`
}

// Heroku converts a Procfile and app.json (either may be empty, not both)
// into a flotila.yaml: one app built from git with Railpack, a service per
// process type (web with a port, the others workers, release the app's
// release command), add-on databases linked to it.
func Heroku(procfile, appJSON []byte, o Options) (*app.ProjectFile, []string, error) {
	c := newConv()
	var aj herokuApp
	if len(bytes.TrimSpace(appJSON)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(appJSON))
		dec.UseNumber()
		if err := dec.Decode(&aj); err != nil {
			return nil, nil, fmt.Errorf("app.json: %w", err)
		}
	}
	procs := c.parseProcfile(procfile)
	if len(bytes.TrimSpace(procfile)) == 0 && len(bytes.TrimSpace(appJSON)) == 0 {
		return nil, nil, errors.New("give a Procfile, an app.json or both")
	}
	project := o.Project
	if project == "" {
		project = compose.Name(aj.Name)
	}
	if project == "" {
		return nil, nil, errors.New("project: give one (app.json has no name)")
	}
	if err := app.ValidProject(project); err != nil {
		return nil, nil, err
	}
	env := o.Environment
	if env == "" {
		env = "production"
	}
	if err := app.ValidSegment("environment", env); err != nil {
		return nil, nil, err
	}

	out := app.EnvironmentFile{Databases: map[string]map[string]any{}, Apps: map[string]map[string]any{}}
	a := &app.App{Env: map[string]string{}}
	name := c.unique(aj.Name, "web")

	// Source: Heroku builds with buildpacks, flotila with Railpack (or the
	// Dockerfile of a container-stack app).
	a.Source = c.source(aj.Repository, "", o)
	a.Source.Builder = app.BuilderRailpack
	if aj.Stack == "container" {
		a.Source.Builder = app.BuilderDockerfile
		c.warn("app.json", "stack container: built from the repository's Dockerfile (heroku.yml is not read: its run commands become the Procfile's here, its build config is not converted)")
	}
	var official, custom []string
	for _, bp := range aj.Buildpacks {
		u := strings.TrimSpace(bp.URL)
		switch {
		case u == "":
		case strings.HasPrefix(u, "heroku/"), strings.HasPrefix(u, "https://github.com/heroku/heroku-buildpack-"):
			official = append(official, u)
		default:
			custom = append(custom, u)
		}
	}
	if len(official) > 0 {
		c.warn("app.json", "buildpacks %s: flotila builds with Railpack, which detects the language itself (read the first build's log)", strings.Join(official, ", "))
	}
	if len(custom) > 0 {
		c.warn("app.json", "buildpacks %s are not run: put their steps in a Dockerfile (builder dockerfile) or in source.build_args RAILPACK_BUILD_CMD", strings.Join(custom, ", "))
	}

	// Env.
	var generated, asked []string
	for _, k := range slices.Sorted(maps.Keys(aj.Env)) {
		if !c.envKey("app.json", k) {
			continue
		}
		var s string
		if json.Unmarshal(aj.Env[k], &s) == nil {
			a.Env[k] = lit(s)
			continue
		}
		var e struct {
			Value     any    `json:"value"`
			Required  *bool  `json:"required"`
			Generator string `json:"generator"`
		}
		if err := json.Unmarshal(aj.Env[k], &e); err != nil {
			c.warn("app.json", "env %s: not a string or an object: dropped", k)
			continue
		}
		switch {
		case e.Generator == "secret":
			a.Env[k] = randomSecret()
			generated = append(generated, k)
		case e.Generator != "":
			c.warn("app.json", "env %s: generator %q not known: set it by hand", k, e.Generator)
			a.Env[k] = c.placeholder(k)
		case e.Value != nil && str(e.Value) != "":
			a.Env[k] = lit(str(e.Value))
		case e.Required == nil || *e.Required: // required by default
			a.Env[k] = c.placeholder(k)
			asked = append(asked, k)
		default:
			c.warn("app.json", "env %s: optional, without a value: not set", k)
		}
	}
	if len(generated) > 0 {
		c.warn("app.json", "env %s: generated random values (generator: secret); the file holds them, so keep it private", strings.Join(generated, ", "))
	}
	if len(asked) > 0 {
		c.warn("app.json", "env %s: required without a value: placeholders to fill in", strings.Join(asked, ", "))
	}

	// Add-ons.
	for _, raw := range aj.Addons {
		var plan, as string
		var opts map[string]any
		if json.Unmarshal(raw, &plan) != nil {
			var x struct {
				Plan    string         `json:"plan"`
				As      string         `json:"as"`
				Options map[string]any `json:"options"`
			}
			if json.Unmarshal(raw, &x) != nil {
				c.warn("app.json", "an add-on that is not a string or an object: skipped")
				continue
			}
			plan, as, opts = x.Plan, x.As, x.Options
		}
		svc, tier, _ := strings.Cut(plan, ":")
		ad, ok := herokuAddons[svc]
		if !ok {
			switch svc {
			case "scheduler":
				c.warn("app.json", "add-on scheduler: Heroku Scheduler's jobs are not in app.json; add each as a cron entry of the app (cron: [{name, schedule, command}], schedules in UTC)")
			case "":
			default:
				c.warn("app.json", "add-on %s has no flotila equivalent: set the env it provided (its URL, keys) by hand", plan)
			}
			continue
		}
		attach := ad.attach
		if as != "" {
			attach = strings.ToUpper(as)
		}
		dbName := ad.name
		if as != "" && attach != ad.attach {
			dbName = strings.ToLower(as)
		}
		dbName = c.unique(dbName, ad.name)
		entry := map[string]any{"kind": ad.kind}
		if v := str(opts["version"]); v != "" {
			if !regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`).MatchString(v) {
				c.warn("app.json", "add-on %s: version %q not understood: flotila's default", plan, v)
			} else if ad.kind == "postgres" || app.RedisLike(ad.kind) {
				entry["version"] = v + "-alpine"
			} else {
				entry["version"] = v
			}
		}
		if tier != "" && !slices.Contains([]string{"essential-0", "essential-1", "essential-2", "mini", "hobby-dev", "kitefin", "ignite", "free", "leopard"}, tier) {
			c.warn("app.json", "add-on %s: plan %s is not converted: the database takes flotila's defaults (memory %d MB); set memory_mb and cpu", plan, tier, app.Kinds[ad.kind].MemoryMB)
		}
		out.Databases[dbName] = entry
		a.Databases = append(a.Databases, app.DBLink{DB: dbName, Env: attach + "_URL"})
		delete(a.Env, attach+"_URL")
		how := map[string]string{"postgres": "pg_dump the Heroku database and restore it through flotila proxy or the database's shell",
			"mysql": "mysqldump it and load the dump through flotila proxy", "mariadb": "mysqldump it and load the dump through flotila proxy",
			"redis": "it starts empty"}[ad.kind]
		c.warn("app.json", "add-on %s: database %s (%s) linked as %s_URL; its data is not migrated (%s)", plan, dbName, ad.kind, attach, how)
	}

	// Formation.
	forms := map[string]formation{}
	if len(aj.Formation) > 0 && string(aj.Formation) != "null" {
		if err := json.Unmarshal(aj.Formation, &forms); err != nil {
			var list []struct {
				Process string `json:"process"`
				formation
			}
			if json.Unmarshal(aj.Formation, &list) != nil {
				c.warn("app.json", "formation not understood: skipped")
			}
			for _, f := range list {
				forms[f.Process] = f.formation
			}
		}
	}

	// Processes.
	if len(procs) == 0 {
		procs = append(procs, herokuProc{name: "web"})
		c.warn("Procfile", "no Procfile: one web service with the start command Railpack detects")
	}
	var counts []bool
	seen := map[string]bool{}
	for _, p := range procs {
		if p.name == "release" {
			a.Release = command(p.cmd)
			continue
		}
		sv := app.Service{Name: compose.Name(p.name), Command: command(p.cmd)}
		if sv.Name == "" {
			sv.Name = "worker"
		}
		if p.name == "web" {
			sv.Port = HerokuPort
		} else if sv.Name == "web" {
			sv.Name = "web-worker"
		}
		for base, i := sv.Name, 2; seen[sv.Name]; i++ {
			sv.Name = fmt.Sprintf("%s-%d", base, i)
		}
		seen[sv.Name] = true
		set := false
		if f, ok := forms[p.name]; ok {
			if f.Quantity != nil {
				sv.Count, set = min(max(*f.Quantity, 0), 100), true
			}
			if f.Size != "" {
				if r, ok := herokuSizes[strings.ToLower(f.Size)]; ok {
					sv.CPU, sv.MemoryMB = r[0], r[1]
				} else {
					c.warn("app.json", "formation %s: size %s not known: flotila's defaults", p.name, f.Size)
				}
			}
		}
		if p.name != "web" && p.name != sv.Name {
			c.warn("Procfile", "process type %s is the service %s", p.name, sv.Name)
		}
		a.Services = append(a.Services, sv)
		counts = append(counts, set)
	}
	for _, k := range slices.Sorted(maps.Keys(forms)) {
		if !slices.ContainsFunc(procs, func(p herokuProc) bool { return p.name == k }) {
			c.warn("app.json", "formation %s: no such process type in the Procfile: skipped", k)
		}
	}
	if len(a.Services) == 0 { // only a release command
		a.Services = append(a.Services, app.Service{Name: "web", Port: HerokuPort})
		counts = append(counts, false)
	}
	if slices.ContainsFunc(a.Services, func(s app.Service) bool { return s.Port > 0 }) {
		c.warn(name, "no domain: add domains to the web service to reach it")
	}

	// Things app.json has that flotila does not need or has elsewhere.
	if s := str(aj.Scripts["postdeploy"]); s != "" {
		c.warn("app.json", "scripts.postdeploy %q (runs once after setup) is not converted: run it with flotila run once the app is up", s)
	}
	for _, k := range slices.Sorted(maps.Keys(aj.Scripts)) {
		if k != "postdeploy" {
			c.warn("app.json", "scripts.%s is not converted", k)
		}
	}
	if len(aj.Environments) > 0 {
		c.warn("app.json", "environments (%s) are not converted: PR previews are a project setting in flotila (previews)", strings.Join(slices.Sorted(maps.Keys(aj.Environments)), ", "))
	}
	if aj.Image != "" {
		c.warn("app.json", "image %s (Heroku CI) is not used", aj.Image)
	}
	c.warn("", "pushes build once the repository is connected (a GitHub App, GitLab or Gitea connection, or a deploy hook)")

	if len(a.Env) == 0 {
		a.Env = nil
	}
	out.Apps[name] = appEntry(a, counts)
	if len(out.Databases) == 0 {
		out.Databases = nil
	}
	c.finish()
	f := &app.ProjectFile{Project: project, Description: strings.TrimSpace(aj.Description), Environments: map[string]app.EnvironmentFile{env: out}}
	if r := []rune(f.Description); len(f.Description) > 200 {
		r = r[:min(len(r), 200)]
		for len(string(r)) > 200 {
			r = r[:len(r)-1]
		}
		f.Description = string(r)
	}
	return f, c.warnings, nil
}
