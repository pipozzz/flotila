package templates

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/yamlx"
)

func TestBuiltin(t *testing.T) {
	ts := Builtin()
	if len(ts) < 5 {
		t.Fatalf("%d builtin templates", len(ts))
	}
	for _, tp := range ts {
		vals := map[string]string{"domain": "a.example.com"}
		dbs, apps, notes, err := tp.Expand("blog", vals)
		if err != nil {
			t.Fatalf("%s: %v", tp.Name, err)
		}
		if strings.Contains(notes, "${") || len(apps) == 0 {
			t.Fatalf("%s: notes %q apps %v", tp.Name, notes, apps)
		}
		for n := range dbs {
			if n != "blog-db" && n != "blog-redis" && !(tp.Name == "plausible" && n == "blog-events") {
				t.Fatalf("%s: database %s", tp.Name, n)
			}
		}
		if apps["blog"]["labels"].(map[string]any)["template"] != tp.Name {
			t.Fatalf("%s: label", tp.Name)
		}
	}
}

func TestExpand(t *testing.T) {
	tp, err := Parse([]byte(`
name: x
params: [{name: domain, required: true}, {name: key, secret: true}, {name: app_key, secret: true, length: 33}]
apps:
  "${name}":
    image: nginx
    env: {K: "${key}", A: "${app_key}", U: "https://${domain}/"}
    services: [{name: web, port: 80, domains: ["${domain}"]}]
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := tp.Expand("a", nil); err == nil {
		t.Fatal("missing required param: no error")
	}
	_, apps, _, err := tp.Expand("a", map[string]string{"domain": "d.io"})
	if err != nil {
		t.Fatal(err)
	}
	env := apps["a"]["env"].(map[string]any)
	if env["U"] != "https://d.io/" || len(env["K"].(string)) != 64 || len(env["A"].(string)) != 33 {
		t.Fatalf("env %v", env)
	}
	for _, bad := range []string{"{name: k, length: 32}", "{name: k, secret: true, length: 8}", "{name: k, secret: true, length: 200}"} {
		if _, err := Parse([]byte("name: y\nparams: [" + bad + "]\napps:\n  a: {image: nginx}\n")); err == nil {
			t.Fatalf("%s: no error", bad)
		}
	}
	if _, err := Parse([]byte("name: y\napps:\n  a: {image: \"${nope}\"}\n")); err == nil {
		t.Fatal("unknown placeholder: no error")
	}
}

// TestBuiltinValid: every built-in template, expanded with its defaults,
// gives apps and databases that pass the same checks as a PUT.
func TestBuiltinValid(t *testing.T) {
	for _, tp := range Builtin() {
		// Every option of a param with options, each on its own.
		variants := []map[string]string{{"domain": "x.example.com"}}
		for _, p := range tp.Params {
			for _, o := range p.Options {
				if o != p.Default {
					variants = append(variants, map[string]string{"domain": "x.example.com", p.Name: o})
				}
			}
		}
		for _, values := range variants {
			builtinValid(t, tp, values)
		}
		if !strings.Contains(tp.Notes, "${domain}") {
			t.Errorf("%s: notes do not say where to sign in", tp.Name)
		}
	}
}

func builtinValid(t *testing.T, tp *Template, values map[string]string) {
	t.Helper()
	const proj, env = "p", "production"
	{
		dbs, apps, _, err := tp.Expand("x", values)
		if err != nil {
			t.Fatalf("%s %v: %v", tp.Name, values, err)
		}
		for n, raw := range dbs {
			b, _ := json.Marshal(raw)
			var d app.Database
			if err := json.Unmarshal(b, &d); err != nil {
				t.Fatalf("%s: database %s: %v", tp.Name, n, err)
			}
			d.ID, d.Project, d.Environment, d.Name = app.MakeID(proj, env, n), proj, env, n
			d.Normalize()
			d.Defaults()
			if err := d.Validate(); err != nil {
				t.Fatalf("%s: database %s: %v", tp.Name, n, err)
			}
		}
		for n, raw := range apps {
			b, _ := json.Marshal(raw)
			var a app.App
			if err := json.Unmarshal(b, &a); err != nil {
				t.Fatalf("%s: app %s: %v", tp.Name, n, err)
			}
			a.ID, a.Project, a.Environment, a.Name = app.MakeID(proj, env, n), proj, env, n
			for i := range a.Services {
				a.Services[i].Count = -1 // omitted: the default
			}
			for i, l := range a.Databases {
				if _, ok := dbs[l.DB]; !ok {
					t.Fatalf("%s: app %s links %s, not in the template", tp.Name, n, l.DB)
				}
				a.Databases[i].Kind = dbs[l.DB]["kind"].(string)
				if l.Env == "" { // as resolveLinks does
					a.Databases[i].Env = app.Kinds[a.Databases[i].Kind].EnvVar
				}
				a.Databases[i].Name = l.DB
				a.Databases[i].DB = app.MakeID(proj, env, l.DB)
			}
			a.Normalize()
			a.Defaults()
			if err := a.Validate(); err != nil {
				t.Fatalf("%s: app %s: %v", tp.Name, n, err)
			}
			for _, sv := range a.Services {
				if sv.Port > 0 && (sv.Health == "" || sv.Health == "/") && tp.Name != "ghost" && tp.Name != "uptime-kuma" {
					t.Errorf("%s: service %s has no health path", tp.Name, sv.Name)
				}
			}
		}
	}
}

// TestNewerTemplates: the templates of #412 pin a tag, keep their data on a
// volume and wire the param toggles into the env.
func TestNewerTemplates(t *testing.T) {
	byName := map[string]*Template{}
	for _, tp := range Builtin() {
		byName[tp.Name] = tp
	}
	for _, n := range []string{"grafana", "vaultwarden", "nextcloud", "mattermost", "pocketbase", "forgejo"} {
		tp := byName[n]
		if tp == nil {
			t.Fatalf("%s: not built in", n)
		}
		var version string
		for _, p := range tp.Params {
			if p.Name == "version" {
				version = p.Default
			}
		}
		if version == "" || version == "latest" || !strings.Contains(version, ".") {
			t.Errorf("%s: version %q is not a pinned tag", n, version)
		}
		_, apps, _, err := tp.Expand("x", map[string]string{"domain": "x.example.com"})
		if err != nil {
			t.Fatal(err)
		}
		svc := apps["x"]["services"].([]any)[0].(map[string]any)
		if vols, _ := svc["volumes"].([]any); len(vols) == 0 {
			t.Errorf("%s: no volume", n)
		}
	}
	_, apps, _, err := byName["vaultwarden"].Expand("x", map[string]string{"domain": "v.example.com", "signups": "false"})
	if err != nil {
		t.Fatal(err)
	}
	if env := apps["x"]["env"].(map[string]any); env["SIGNUPS_ALLOWED"] != "false" || env["DOMAIN"] != "https://v.example.com" {
		t.Fatalf("vaultwarden env %v", env)
	}
}

// TestMoreTemplates: the templates of #477 pin a tag, keep their files on a
// volume, link the databases the app reads in the shape it reads them and
// answer health checks on the host they accept.
func TestMoreTemplates(t *testing.T) {
	byName := map[string]*Template{}
	for _, tp := range Builtin() {
		byName[tp.Name] = tp
	}
	want := map[string][]string{
		"paperless": {"x-db", "x-redis"}, "nocodb": {"x-db"}, "baserow": {"x-db", "x-redis"},
		"docmost": {"x-db", "x-redis"}, "immich": {"x-db", "x-redis"}, "actual-budget": nil,
	}
	for n, wantDBs := range want {
		tp := byName[n]
		if tp == nil {
			t.Fatalf("%s: not built in", n)
		}
		var version string
		for _, p := range tp.Params {
			if p.Name == "version" {
				version = p.Default
			}
		}
		if version == "" || version == "latest" || !strings.Contains(version, ".") {
			t.Errorf("%s: version %q is not a pinned tag", n, version)
		}
		dbs, apps, notes, err := tp.Expand("x", map[string]string{"domain": "x.example.com"})
		if err != nil {
			t.Fatal(err)
		}
		if len(dbs) != len(wantDBs) {
			t.Errorf("%s: databases %v, want %v", n, dbs, wantDBs)
		}
		for _, d := range wantDBs {
			if dbs[d] == nil {
				t.Errorf("%s: no database %s", n, d)
			}
		}
		if !strings.Contains(notes, "https://x.example.com") {
			t.Errorf("%s: notes %q", n, notes)
		}
		svc := apps["x"]["services"].([]any)[0].(map[string]any)
		if vols, _ := svc["volumes"].([]any); len(vols) == 0 {
			t.Errorf("%s: no volume", n)
		}
		if !strings.Contains(apps["x"]["image"].(string), ":"+version) {
			t.Errorf("%s: image %v", n, apps["x"]["image"])
		}
	}

	_, apps, _, _ := byName["paperless"].Expand("x", map[string]string{"domain": "p.example.com", "ocr_language": "deu+eng"})
	env := apps["x"]["env"].(map[string]any)
	if env["PAPERLESS_URL"] != "https://p.example.com" || env["PAPERLESS_DBENGINE"] != "postgresql" || env["PAPERLESS_OCR_LANGUAGE"] != "deu+eng" ||
		len(env["PAPERLESS_SECRET_KEY"].(string)) != 64 {
		t.Fatalf("paperless env %v", env)
	}
	links := apps["x"]["databases"].([]any)
	if links[1].(map[string]any)["env"] != "PAPERLESS_REDIS" || links[0].(map[string]any)["env_parts"].(map[string]any)["password"] != "PAPERLESS_DBPASS" {
		t.Fatalf("paperless links %v", links)
	}
	// Django refuses other hosts once PAPERLESS_URL is set.
	if h := apps["x"]["services"].([]any)[0].(map[string]any)["health"].(map[string]any); h["host"] != "p.example.com" {
		t.Fatalf("paperless health %v", h)
	}

	dbs, apps, _, _ := byName["immich"].Expand("x", map[string]string{"domain": "i.example.com"})
	if ext, _ := dbs["x-db"]["extensions"].([]any); len(ext) != 1 || ext[0] != "vector" {
		t.Fatalf("immich database %v", dbs["x-db"])
	}
	links = apps["x"]["databases"].([]any)
	if links[0].(map[string]any)["env"] != "DB_URL" || links[1].(map[string]any)["env_parts"].(map[string]any)["host"] != "REDIS_HOSTNAME" {
		t.Fatalf("immich links %v", links)
	}
	var d app.Database
	b, _ := json.Marshal(dbs["x-db"])
	json.Unmarshal(b, &d)
	d.Kind = "postgres"
	d.Defaults()
	if !strings.HasPrefix(d.Image(), "pgvector/pgvector:pg") {
		t.Fatalf("immich database image %s", d.Image())
	}
}

// TestHelloMatchesExample: the demo template deploys what
// examples/hello/flotila.yaml describes (apart from the template's label
// and the ref param), so the gallery and the docs tour show the same app.
func TestHelloMatchesExample(t *testing.T) {
	var tp *Template
	for _, b := range Builtin() {
		if b.Name == "hello" {
			tp = b
		}
	}
	if tp == nil {
		t.Fatal("no built-in hello template")
	}
	dbs, apps, _, err := tp.Expand("hello", map[string]string{"domain": "hello.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../examples/hello/flotila.yaml")
	if err != nil {
		t.Fatal(err)
	}
	js, err := yamlx.ToJSON([]byte(strings.ReplaceAll(string(raw), "${HELLO_DOMAIN}", "hello.example.com")))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Environments map[string]struct {
			Databases map[string]any `json:"databases"`
			Apps      map[string]any `json:"apps"`
		} `json:"environments"`
	}
	if err := json.Unmarshal(js, &file); err != nil {
		t.Fatal(err)
	}
	prod := file.Environments["production"]
	tmplApp := apps["hello"]
	delete(tmplApp, "labels")
	canon := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	if got, want := canon(tmplApp), canon(prod.Apps["hello"]); got != want {
		t.Errorf("template app:\n%s\nflotila.yaml:\n%s", got, want)
	}
	if got, want := canon(dbs), canon(prod.Databases); got != want {
		t.Errorf("template databases:\n%s\nflotila.yaml:\n%s", got, want)
	}
}

func TestWhenAndOptions(t *testing.T) {
	src := `name: w
params:
  - {name: domain, required: true}
  - {name: extra, default: "false", options: ["false", "true"]}
apps:
  "${name}":
    image: nginx:1.27
    env:
      ON: {when: "${extra}", value: "yes", else: "no"}
      URL: {when: "${extra}", value: "${{${name}-x.INTERNAL_URL}}"}
      PLAIN: p
    services: [{name: web, port: 80, domains: ["${domain}"], env: {S: {when: "${extra}", value: "s"}}}]
  "${name}-x":
    when: "${extra}"
    image: busybox:1.37
databases:
  "${name}-db": {kind: redis, when: "${extra}"}
`
	tp, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	dbs, apps, _, err := tp.Expand("a", map[string]string{"domain": "a.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	env := apps["a"]["env"].(map[string]any)
	if len(apps) != 1 || len(dbs) != 0 || env["ON"] != "no" || env["URL"] != nil || env["PLAIN"] != "p" {
		t.Fatalf("off: apps %v dbs %v", apps, dbs)
	}
	if sv := apps["a"]["services"].([]any)[0].(map[string]any); len(sv["env"].(map[string]any)) != 0 {
		t.Fatalf("off: service env %v", sv["env"])
	}
	dbs, apps, _, err = tp.Expand("a", map[string]string{"domain": "a.example.com", "extra": "true"})
	if err != nil {
		t.Fatal(err)
	}
	env = apps["a"]["env"].(map[string]any)
	if len(apps) != 2 || len(dbs) != 1 || env["ON"] != "yes" || env["URL"] != "${{a-x.INTERNAL_URL}}" || apps["a-x"]["when"] != nil {
		t.Fatalf("on: apps %v dbs %v", apps, dbs)
	}
	if _, _, _, err := tp.Expand("a", map[string]string{"domain": "a.example.com", "extra": "maybe"}); err == nil || !strings.Contains(err.Error(), "one of false, true") {
		t.Fatalf("bad option: %v", err)
	}
	for _, bad := range []string{
		"name: b\nparams: [{name: p, default: x, options: [a, b]}]\napps: {a: {image: x}}",
		"name: b\nparams: [{name: p, secret: true, options: [a]}]\napps: {a: {image: x}}",
		"name: b\napps: {a: {image: x, when: \"false\"}}",
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
}

func TestOptionsDefaultFirst(t *testing.T) {
	tp, err := Parse([]byte(`name: o
params:
  - {name: mode, options: ["b", "a"]}
apps:
  "${name}":
    image: nginx:1.27
    env: {MODE: "${mode}"}
`))
	if err != nil {
		t.Fatal(err)
	}
	_, apps, _, err := tp.Expand("x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := apps["x"]["env"].(map[string]any)["MODE"]; got != "b" {
		t.Fatalf("MODE = %q, want the first option", got)
	}
}
