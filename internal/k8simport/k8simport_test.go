package k8simport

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

// lookup walks a document by a dot path ("apps.web.services.0.port").
func lookup(v any, p string) any {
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

// convert reads a testdata file, renders the flotila.yaml, reads it back
// and checks every app and database like a PUT.
func convert(t *testing.T, file string, o Options) (map[string]any, []string) {
	t.Helper()
	b, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	f, warnings, err := Convert(b, o)
	if err != nil {
		t.Fatal(err)
	}
	return roundTrip(t, f), warnings
}

func roundTrip(t *testing.T, f *app.ProjectFile) map[string]any {
	t.Helper()
	out, err := YAML(f)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out), "# flotila project "+f.Project+", converted from Kubernetes manifests") {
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
			b, _ := json.Marshal(raw)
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

func check(t *testing.T, doc map[string]any, warnings []string, want map[string]any, warn []string) {
	t.Helper()
	e := lookup(doc, "environments.production")
	for p, w := range want {
		got := lookup(e, p)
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

func TestWeb(t *testing.T) {
	doc, warnings := convert(t, "web.yaml", Options{})
	if doc["project"] != "shop" {
		t.Errorf("project = %v, want the namespace", doc["project"])
	}
	check(t, doc, warnings, map[string]any{
		"apps.shop.image":                                  "ghcr.io/acme/shop:1.4.2",
		"apps.shop.env.RAILS_ENV":                          "production",
		"apps.shop.env.SECRET_KEY_BASE":                    "super-secret-key-base",
		"apps.shop.env.CACHE_PREFIX":                       "production-cache", // $(RAILS_ENV) filled
		"apps.shop.env.POD_NAME":                           nil,
		"apps.shop.env.REDIS_URL":                          nil, // a link now
		"apps.shop.databases.0.db":                         "redis",
		"databases.redis.kind":                             "redis",
		"apps.shop.services.0.name":                        "web",
		"apps.shop.services.0.port":                        3000, // the Service's targetPort http
		"apps.shop.services.0.count":                       3,
		"apps.shop.services.0.cpu":                         250,
		"apps.shop.services.0.memory_mb":                   512,
		"apps.shop.services.0.memory_max_mb":               1024,
		"apps.shop.services.0.command":                     []any{"bundle", "exec", "puma", "-C", "config/puma.rb"},
		"apps.shop.services.0.domains":                     []any{"shop.example.com", "www.shop.example.com"},
		"apps.shop.services.0.health.path":                 "/up",
		"apps.shop.services.0.health.interval":             "5s",
		"apps.shop.services.0.health.timeout":              "2s",
		"apps.shop.services.0.health.failures":             5,
		"apps.shop.services.0.health.grace":                "20s",
		"apps.shop.services.0.container.user":              "1000:1000",
		"apps.shop.services.0.container.tmpfs.0":           map[string]any{"path": "/app/tmp", "size_mb": float64(64)},
		"apps.shop.services.0.shutdown.timeout":            "45s",
		"apps.shop.services.0.extra_ports.0.port":          9394,
		"apps.shop.services.0.sidecars.0.name":             "nginx",
		"apps.shop.services.0.sidecars.0.image":            "nginx:1.27-alpine",
		"apps.shop.services.0.sidecars.0.cpu":              50,
		"apps.shop.services.0.files.0.path":                "/app/config/settings.yml",
		"apps.shop.services.0.files.0.mode":                "0440",
		"apps.shop.services.0.files.0.content":             "host: $${HOST}\ncache: $(CACHE_PREFIX)\n", // plan reads $${ as a literal ${
		"apps.shop.services.0.files.1.path":                "/etc/shop/tls/cert.pem",
		"apps.shop.services.0.files.1.secret":              true,
		"apps.shop.services.0.container.read_only":         true,
		"apps.shop.services.0.container.cap_drop.0":        "ALL",
		"apps.shop.services.0.container.no_new_privileges": true,
		"apps.shop.services.1.name":                        "shop-worker",
		"apps.shop.services.1.count":                       2,
		"apps.shop.services.1.health.type":                 "command",
		"apps.shop.services.1.health.command":              []any{"pgrep", "-f", "sidekiq"},
		"apps.shop.services.1.health.interval":             "30s",
	}, []string{
		"Secret shop-secrets: its values are written into this flotila.yaml",
		"env POD_NAME comes from the pod's fields",
		"emptyDir cache dropped",
		"nodeSelector not converted",
		"HorizontalPodAutoscaler not converted",
		"annotations nginx.ingress.kubernetes.io/proxy-body-size dropped",
		"tls: flotila gets certificates",
		"one app shop with services web, shop-worker",
	})
	// The literal ${HOST} is escaped in the file, so plan keeps it.
	f, _, _ := Convert(mustRead(t, "web.yaml"), Options{})
	y, _ := YAML(f)
	if !strings.Contains(string(y), "host: $${HOST}") {
		t.Errorf("${HOST} not kept literal:\n%s", y)
	}
}

func TestPostgresStatefulSet(t *testing.T) {
	doc, warnings := convert(t, "postgres.yaml", Options{Project: "billing", Environment: "production"})
	check(t, doc, warnings, map[string]any{
		"databases.postgres.kind":                         "postgres",
		"databases.postgres.version":                      "16.4",
		"databases.postgres.memory_mb":                    2048,
		"apps.billing-api.env":                            nil, // every DB_* value became a link part
		"apps.billing-api.databases.0.db":                 "postgres",
		"apps.billing-api.databases.0.env_parts.host":     "DB_HOST",
		"apps.billing-api.databases.0.env_parts.password": "DB_PASSWORD",
		"apps.billing-api.databases.0.env_parts.user":     "DB_USER",
		"apps.billing-api.services.0.port":                8000,
		"apps.billing-api.services.0.domains":             []any{"example.com"},
		"apps.billing-api.services.0.path":                "/billing",
		"apps.billing-api.services.0.strip_prefix":        true,
		"apps.billing-api.services.0.health.type":         "tcp",
		"apps.billing-api.services.0.volumes.0.name":      "billing-uploads",
		"apps.billing-api.services.0.volumes.0.path":      "/srv/uploads",
		"apps.billing-api.services.0.volumes.0.seed":      nil, // a claim is not filled from the image
		"apps.billing-api.services.0.count":               1,
	}, []string{
		"containers exporter, fix-perms dropped: flotila runs the database itself",
		"data in postgres-data is not migrated",
		"its size and storage class are not kept",
		"2 replicas with volumes",
	})
}

func TestCronJobs(t *testing.T) {
	doc, warnings := convert(t, "cronjob.yaml", Options{Project: "blog"})
	check(t, doc, warnings, map[string]any{
		"apps.blog.services.0.port":           8080,
		"apps.blog.cron.0.name":               "blog-sitemap",
		"apps.blog.cron.0.schedule":           "30 3 * * *",
		"apps.blog.cron.0.time_zone":          "Europe/Bratislava",
		"apps.blog.cron.0.entrypoint":         []any{"./bin/blog"},
		"apps.blog.cron.0.command":            []any{"sitemap", "--ping"},
		"apps.blog.cron.0.memory_mb":          128,
		"apps.uptime-report.image":            "curlimages/curl:8.10.1",
		"apps.uptime-report.services.0.count": 0,
		"apps.uptime-report.cron.0.schedule":  "0 * * * *",
		"apps.uptime-report.cron.0.suspended": true,
		"apps.uptime-report.cron.0.command.0": "sh",
	}, []string{
		"a cron entry blog-sitemap of the app of Deployment/blog",
		"an app of its own with no running instance",
		"type LoadBalancer",
		"command names a cluster DNS name",
	})
}

func TestMigrations(t *testing.T) {
	doc, warnings := convert(t, "migrate.yaml", Options{})
	if doc["project"] != "notes" {
		t.Errorf("project = %v", doc["project"])
	}
	check(t, doc, warnings, map[string]any{
		"databases.db.kind":                          "postgres",
		"apps.notes.databases.0.db":                  "db",
		"apps.notes.env":                             nil,
		"apps.notes.release":                         []any{"python", "manage.py", "migrate"},
		"apps.notes.services.1":                      nil, // the Job is no service
		"apps.notes.services.0.command.0":            "gunicorn",
		"apps.notes.services.0.health.host":          "notes.internal",
		"apps.notes.services.0.health.grace":         "1m", // the startup probe's 30 × 2s
		"apps.notes.services.0.sidecars.0.name":      "cloudsql-proxy",
		"apps.notes.services.0.sidecars.0.lifecycle": "sidecar",
		"apps.notes.services.0.sidecars.1.lifecycle": "init",
		"apps.notes.services.0.sidecars.1.image":     "busybox:1.36",
	}, []string{
		"runs as the release command of notes",
		"Job/notes-seed-demo: a one-off task: not converted",
	})
}

func mustRead(t *testing.T, f string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestErrorsAndEdges(t *testing.T) {
	for _, in := range []string{"", "---\n---\n", "foo: 1", "kind: ConfigMap\nmetadata: {name: x}\n", "[1"} {
		if _, _, err := Convert([]byte(in), Options{Project: "p"}); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
	// No namespace and no project: the caller must name one.
	dep := "kind: Deployment\nmetadata: {name: web}\nspec: {template: {spec: {containers: [{name: web, image: nginx:1.27}]}}}\n"
	if _, _, err := Convert([]byte(dep), Options{}); err == nil || !strings.Contains(err.Error(), "project") {
		t.Errorf("no project: %v", err)
	}
	f, w, err := Convert([]byte(dep+"---\nkind: Widget\nmetadata: {name: a}\n---\nkind: Widget\nmetadata: {name: b}\n"), Options{Project: "p", Environment: "staging"})
	if err != nil {
		t.Fatal(err)
	}
	doc := roundTrip(t, f)
	if lookup(doc, "environments.staging.apps.web.image") != "nginx:1.27" {
		t.Errorf("%v", doc)
	}
	if !strings.Contains(strings.Join(w, "\n"), "kinds not converted: Widget (2)") {
		t.Errorf("warnings: %v", w)
	}
}

func TestQuantity(t *testing.T) {
	for in, want := range map[string]float64{"250m": 0.25, "1": 1, "1.5": 1.5, "512Mi": 512 << 20, "1G": 1e9, "2Gi": 2 << 30, "1e3": 1000, ".5": 0.5} {
		if got, ok := quantity(in); !ok || got != want {
			t.Errorf("%s = %v %v, want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "x", "1Zi", "-1", "1e99"} {
		if _, ok := quantity(in); ok {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestSchedule(t *testing.T) {
	for in, want := range map[string][2]string{
		"*/5 * * * *":                   {"*/5 * * * *", ""},
		"@daily":                        {"0 0 * * *", ""},
		"TZ=UTC 0 1 * * 1":              {"0 1 * * 1", "UTC"},
		"CRON_TZ=Europe/Prague @weekly": {"0 0 * * 0", "Europe/Prague"},
	} {
		e, tz, ok := schedule(in)
		if !ok || e != want[0] || tz != want[1] {
			t.Errorf("%q = %q %q %v", in, e, tz, ok)
		}
	}
	if _, _, ok := schedule("@reboot"); ok {
		t.Error("@reboot accepted")
	}
}

func TestHostRewrite(t *testing.T) {
	c := &conv{}
	c.alias("postgres", "billing", "postgres")
	c.alias("pg-primary", "billing", "postgres")
	for in, want := range map[string]string{
		"postgres.billing.svc.cluster.local":            "postgres",
		"postgres://u:p@postgres.billing.svc:5432/x":    "postgres://u:p@postgres:5432/x",
		"postgres-0.postgres.billing.svc.cluster.local": "postgres",
		"postgres://u:p@pg-primary:5432/x":              "postgres://u:p@postgres:5432/x",
		"pg-primary":                                    "postgres",
		"postgres.billing.example.com":                  "postgres.billing.example.com",
		"mypostgres.billing.svc":                        "mypostgres.billing.svc",
	} {
		if got := c.rewriteHosts(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}

func TestDaemonSetGlobal(t *testing.T) {
	f, warnings, err := Convert([]byte(`apiVersion: apps/v1
kind: DaemonSet
metadata: {name: agent, namespace: ops}
spec:
  selector: {matchLabels: {app: agent}}
  template:
    metadata: {labels: {app: agent}}
    spec:
      containers:
        - {name: agent, image: ghcr.io/acme/agent:1.0}
`), Options{})
	if err != nil {
		t.Fatal(err)
	}
	y, _ := YAML(f)
	if !strings.Contains(string(y), "mode: global") {
		t.Fatalf("no global mode:\n%s\n%v", y, warnings)
	}
	if strings.Contains(strings.Join(warnings, "\n"), "DaemonSet runs one instance per node") {
		t.Fatalf("stale warning: %v", warnings)
	}
}
