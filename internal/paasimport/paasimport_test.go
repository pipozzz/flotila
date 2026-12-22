package paasimport

import (
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/yamlx"
)

func init() { randomSecret = func() string { return "generated-secret" } }

// lookup walks a document by a dot path ("apps.web.services.0.port").
func lookup(t *testing.T, v any, p string) any {
	t.Helper()
	for _, k := range strings.Split(p, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

// roundTrip renders the file as flotila.yaml, reads it back as plan does
// and checks every app and database like a PUT.
func roundTrip(t *testing.T, f *app.ProjectFile, from string) map[string]any {
	t.Helper()
	out, err := YAML(f, from)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "# flotila project "+f.Project+", converted from "+from) {
		t.Fatalf("header: %s", out)
	}
	js, err := yamlx.ToJSON(out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var doc map[string]any
	if err := json.Unmarshal(js, &doc); err != nil {
		t.Fatal(err)
	}
	const proj = "p"
	for en, e := range f.Environments {
		for n, raw := range e.Databases {
			b, _ := json.Marshal(raw)
			var d app.Database
			if err := json.Unmarshal(b, &d); err != nil {
				t.Fatalf("database %s: %v", n, err)
			}
			d.ID, d.Project, d.Environment, d.Name = app.MakeID(proj, en, n), proj, en, n
			d.Normalize()
			d.Defaults()
			if err := d.Validate(); err != nil {
				t.Errorf("database %s: %v", n, err)
			}
		}
		for n, raw := range e.Apps {
			// The placeholder stands for a repository plan fills in.
			b, _ := json.Marshal(raw)
			b = []byte(strings.ReplaceAll(string(b), RepoPlaceholder, "https://github.com/acme/x"))
			b = []byte(strings.ReplaceAll(string(b), "${", "x{"))
			var a app.App
			if err := json.Unmarshal(b, &a); err != nil {
				t.Fatalf("app %s: %v", n, err)
			}
			var m map[string]any
			json.Unmarshal(b, &m)
			for i, s := range m["services"].([]any) {
				if _, ok := s.(map[string]any)["count"]; !ok {
					a.Services[i].Count = -1 // omitted: the default
				}
			}
			a.ID, a.Project, a.Environment, a.Name = app.MakeID(proj, en, n), proj, en, n
			for i, l := range a.Databases {
				d, ok := e.Databases[l.DB]
				if !ok {
					t.Fatalf("app %s links %s, not in the file", n, l.DB)
				}
				a.Databases[i].Kind = d["kind"].(string)
				if l.Env == "" {
					a.Databases[i].Env = app.Kinds[a.Databases[i].Kind].EnvVar
				}
				a.Databases[i].Name, a.Databases[i].DB = l.DB, app.MakeID(proj, en, l.DB)
			}
			a.Normalize()
			a.Defaults()
			if err := a.Validate(); err != nil {
				t.Errorf("app %s: %v", n, err)
			}
		}
	}
	return doc
}

func check(t *testing.T, doc map[string]any, warnings []string, env string, want map[string]any, warn []string) {
	t.Helper()
	e := lookup(t, doc, "environments."+env)
	for p, w := range want {
		got := lookup(t, e, p)
		if f, ok := w.(int); ok {
			w = float64(f)
		}
		if !reflect.DeepEqual(got, w) {
			t.Errorf("%s = %#v, want %#v", p, got, w)
		}
	}
	for _, w := range warn {
		found := false
		for _, x := range warnings {
			if strings.Contains(x, w) {
				found = true
			}
		}
		if !found {
			t.Errorf("no warning with %q in:\n%s", w, strings.Join(warnings, "\n"))
		}
	}
}

func read(t *testing.T, f string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestHeroku(t *testing.T) {
	tests := []struct {
		name              string
		procfile, appJSON string
		opts              Options
		project, env      string
		want              map[string]any
		warn              []string
	}{
		{name: "rails", procfile: "rails.Procfile", appJSON: "rails.app.json", opts: Options{Environment: "prod"},
			project: "shop-front", env: "prod",
			want: map[string]any{
				"apps.shop-front.source.repo":             "https://github.com/acme/shop-front",
				"apps.shop-front.source.builder":          "railpack",
				"apps.shop-front.image":                   nil,
				"apps.shop-front.release.0":               "bin/rails",
				"apps.shop-front.release.1":               "db:migrate",
				"apps.shop-front.services.0.name":         "web",
				"apps.shop-front.services.0.port":         HerokuPort,
				"apps.shop-front.services.0.count":        2,
				"apps.shop-front.services.0.cpu":          1000,
				"apps.shop-front.services.0.memory_mb":    1024,
				"apps.shop-front.services.0.command.0":    "bundle",
				"apps.shop-front.services.1.name":         "worker",
				"apps.shop-front.services.1.port":         nil,
				"apps.shop-front.services.1.memory_mb":    512,
				"apps.shop-front.services.1.count":        1,
				"apps.shop-front.services.2.name":         "clock",
				"apps.shop-front.services.2.count":        0,
				"apps.shop-front.services.3":              nil,
				"apps.shop-front.env.RAILS_ENV":           "production",
				"apps.shop-front.env.RAILS_LOG_TO_STDOUT": "enabled",
				"apps.shop-front.env.SECRET_KEY_BASE":     "generated-secret",
				"apps.shop-front.env.STRIPE_SECRET_KEY":   "${STRIPE_SECRET_KEY}",
				"apps.shop-front.env.SENTRY_DSN":          nil,
				"apps.shop-front.env.WEB_CONCURRENCY":     "2",
				"apps.shop-front.env.GREETING":            "Hello $${NAME}", // literal in flotila.yaml
				"apps.shop-front.databases.0.db":          "db",
				"apps.shop-front.databases.0.env":         "DATABASE_URL",
				"apps.shop-front.databases.1.db":          "redis",
				"apps.shop-front.databases.1.env":         "REDIS_URL",
				"databases.db.kind":                       "postgres",
				"databases.redis.kind":                    "redis",
				"databases.redis.version":                 "7-alpine",
			},
			warn: []string{
				"Shop Front: named shop-front", "SECRET_KEY_BASE: generated random values", "STRIPE_SECRET_KEY: required without a value",
				"SENTRY_DSN: optional", "plan premium-0 is not converted", "scheduler: Heroku Scheduler", "papertrail:choklad has no flotila equivalent",
				"Railpack, which detects", "acme/heroku-buildpack-imagemagick are not run", "formation urgent: no such process type",
				"postdeploy", "environments (test)", "shop-front: no domain", "placeholders ${STRIPE_SECRET_KEY}",
			}},
		{name: "procfile only", procfile: "node.Procfile", opts: Options{Project: "api", Repo: "git@github.com:acme/api.git", Branch: "dev"},
			project: "api", env: "production",
			want: map[string]any{
				"apps.web.source.repo":        "https://github.com/acme/api",
				"apps.web.source.ref":         "dev",
				"apps.web.services.0.command": []any{"sh", "-c", "node server.js --port $PORT"},
				"apps.web.services.0.count":   nil,
				"apps.web.databases":          nil,
				"databases":                   nil,
			}},
		{name: "no repository", procfile: "node.Procfile", opts: Options{Project: "api"}, project: "api", env: "production",
			want: map[string]any{"apps.web.source.repo": RepoPlaceholder},
			warn: []string{"no repository named", "placeholders ${GIT_REPO}"}},
		{name: "app.json only", appJSON: "rails.app.json", project: "shop-front", env: "production",
			want: map[string]any{
				"apps.shop-front.services.0.name":    "web",
				"apps.shop-front.services.0.command": nil,
				"apps.shop-front.services.0.count":   2,
			},
			warn: []string{"no Procfile", "formation worker: no such process type"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var pf, aj []byte
			if tc.procfile != "" {
				pf = read(t, tc.procfile)
			}
			if tc.appJSON != "" {
				aj = read(t, tc.appJSON)
			}
			f, warnings, err := Heroku(pf, aj, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if f.Project != tc.project {
				t.Fatalf("project %q", f.Project)
			}
			doc := roundTrip(t, f, "Heroku")
			check(t, doc, warnings, tc.env, tc.want, tc.warn)
		})
	}
}

func TestHerokuErrors(t *testing.T) {
	for name, tc := range map[string]struct{ procfile, appJSON string }{
		"nothing":     {},
		"no project":  {procfile: "web: x"},
		"bad json":    {appJSON: "{"},
		"bad project": {appJSON: `{"name": "-"}`},
	} {
		if _, _, err := Heroku([]byte(tc.procfile), []byte(tc.appJSON), Options{}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// Bad Procfile lines are warnings.
	_, w, err := Heroku([]byte("web: a\nnonsense\nweb: b\n"), nil, Options{Project: "p"})
	if err != nil || !strings.Contains(strings.Join(w, "\n"), "line 2") || !strings.Contains(strings.Join(w, "\n"), "web twice") {
		t.Fatalf("%v %v", err, w)
	}
}

func TestRender(t *testing.T) {
	f, warnings, err := Render(read(t, "render.yaml"), Options{Project: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	doc := roundTrip(t, f, "a Render Blueprint")
	check(t, doc, warnings, "production", map[string]any{
		// Databases.
		"databases.shop-db.kind":                 "postgres",
		"databases.shop-db.version":              "16-alpine",
		"databases.shop-db.memory_mb":            1024,
		"databases.shop-db.replicas":             1,
		"databases.cache.kind":                   "valkey",
		"databases.cache.memory_mb":              256,
		"databases.cache.redis.maxmemory_policy": "allkeys-lru",
		// Env groups.
		"env_groups.shared.env.LOG_LEVEL":      "info",
		"env_groups.shared.env.SESSION_SECRET": "generated-secret",
		// The Node web service: Railpack.
		"apps.api.source.repo":                          "https://github.com/acme/shop",
		"apps.api.source.ref":                           "main",
		"apps.api.source.context":                       "api",
		"apps.api.source.builder":                       "railpack",
		"apps.api.source.build_args.RAILPACK_BUILD_CMD": "npm ci && npm run build",
		"apps.api.source.watch_paths":                   []any{"api/**", "!api/**/*.md"},
		"apps.api.release":                              []any{"npm", "run", "migrate"},
		"apps.api.services.0.name":                      "web",
		"apps.api.services.0.port":                      RenderPort,
		"apps.api.services.0.domains":                   []any{"api.example.com"},
		"apps.api.services.0.health_path":               "/healthz",
		"apps.api.services.0.count":                     2,
		"apps.api.services.0.shutdown":                  map[string]any{"timeout": "60s"},
		"apps.api.services.0.cpu":                       1000,
		"apps.api.services.0.memory_mb":                 2048,
		"apps.api.services.0.command":                   []any{"npm", "start"},
		"apps.api.services.0.allow_ips":                 []any{"203.0.113.0/24"},
		"apps.api.env.NODE_ENV":                         "production",
		"apps.api.env.JWT_SECRET":                       "generated-secret",
		"apps.api.env.STRIPE_KEY":                       "${STRIPE_KEY}",
		"apps.api.env.DATABASE_URL":                     nil,
		"apps.api.env_groups":                           []any{"shared"},
		"apps.api.databases.0.db":                       "cache",
		"apps.api.databases.0.env":                      "REDIS_URL",
		"apps.api.databases.1.db":                       "shop-db",
		"apps.api.databases.1.env":                      "DATABASE_URL",
		"apps.api.databases.1.env_parts.host":           "PGHOST",
		"apps.api.cron.0.name":                          "nightly-report",
		"apps.api.cron.0.schedule":                      "0 3 * * *",
		"apps.api.cron.0.command":                       []any{"node", "scripts/report.js"},
		// The Docker worker.
		"apps.jobs.source.builder":     "dockerfile",
		"apps.jobs.source.context":     "worker",
		"apps.jobs.source.dockerfile":  "docker/Dockerfile",
		"apps.jobs.services.0.name":    "worker",
		"apps.jobs.services.0.port":    nil,
		"apps.jobs.services.0.command": []any{"python", "-m", "jobs"},
		"apps.jobs.services.0.cpu":     500,
		"apps.jobs.env.API_URL":        "api.example.com",
		"apps.jobs.env.API_TOKEN":      "${{api.JWT_SECRET}}",
		"apps.jobs.databases.0.db":     "shop-db",
		// The static site.
		"apps.site.source.builder":            "static",
		"apps.site.source.static.dir":         "dist",
		"apps.site.source.static.command":     "npm ci && npm run build",
		"apps.site.source.static.spa":         true,
		"apps.site.source.static.redirects.0": map[string]any{"from": "/old", "to": "/new", "code": 301.0},
		"apps.site.services.0.port":           8080,
		"apps.site.services.0.domains":        []any{"www.example.com"},
		// The private service from an image, with a disk.
		"apps.search.image":                "docker.io/getmeili/meilisearch:v1.10",
		"apps.search.source":               nil,
		"apps.search.services.0.port":      7700,
		"apps.search.services.0.domains":   nil,
		"apps.search.services.0.volumes.0": map[string]any{"name": "meili-data", "path": "/meili_data"},
		// The cron of an image: an app of its own.
		"apps.cleanup.image":            "ghcr.io/acme/cleanup:1.2",
		"apps.cleanup.services.0.count": 0,
		"apps.cleanup.cron.0.command":   []any{"cleanup", "--all"},
	}, []string{
		"API: named api", "not_a_domain", "previewsEnabled", "plans of API, jobs", "JWT_SECRET: generated random values",
		"STRIPE_KEY: sync: false", "API_URL: the host of API is its domain", "headers are not converted",
		"search: private service", "disk meili-data", "nightly-report: a cron entry of app api",
		"cleanup: cron job: app cleanup", "databaseName shop", "data is not migrated", "read replicas",
		"placeholders ${STRIPE_KEY}",
	})
}

func TestRenderProjects(t *testing.T) {
	f, warnings, err := Render(read(t, "render-projects.yaml"), Options{Environment: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	if f.Project != "my-project" {
		t.Fatalf("project %q", f.Project)
	}
	doc := roundTrip(t, f, "a Render Blueprint")
	check(t, doc, warnings, "staging", map[string]any{
		"apps.app.source.repo":        RepoPlaceholder,
		"apps.app.services.0.command": []any{"gunicorn", "app:app"},
		"apps.app.databases.0.db":     "db",
		"databases.db.memory_mb":      4096,
		"databases.db.replicas":       1,
		"databases.db.failover":       map[string]any{},
	}, []string{"no repository named", "high availability"})

	// Another environment name: the first one, with a warning.
	f, warnings, err = Render(read(t, "render-projects.yaml"), Options{Environment: "production"})
	if err != nil {
		t.Fatal(err)
	}
	doc = roundTrip(t, f, "a Render Blueprint")
	check(t, doc, warnings, "production", map[string]any{
		"apps.app.services.0.cpu":     4000,
		"apps.app.services.0.command": []any{"sh", "-c", "gunicorn app:app --bind 0.0.0.0:$PORT"},
	}, nil)
}

func TestRenderErrors(t *testing.T) {
	for name, in := range map[string]string{
		"not yaml":   "services: [",
		"no project": "services: [{type: web, name: a}]",
		"empty":      "foo: 1",
	} {
		o := Options{}
		if name == "empty" {
			o.Project = "p"
		}
		if _, _, err := Render([]byte(in), o); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestCommand(t *testing.T) {
	for in, want := range map[string][]string{
		"":                             nil,
		"npm start":                    {"npm", "start"},
		"gunicorn app:app -w 4":        {"gunicorn", "app:app", "-w", "4"},
		"node a.js && node b.js":       {"sh", "-c", "node a.js && node b.js"},
		"echo ${HOME}":                 {"sh", "-c", "echo $${HOME}"},
		"bundle exec rails s -p $PORT": {"sh", "-c", "bundle exec rails s -p $PORT"},
	} {
		if got := command(in); !reflect.DeepEqual(got, want) {
			t.Errorf("command(%q) = %q, want %q", in, got, want)
		}
	}
	if lit("${{api.KEY}} ${A} $${B}") != "${{api.KEY}} $${A} $$${B}" {
		t.Fatal(lit("${{api.KEY}} ${A} $${B}"))
	}
}
