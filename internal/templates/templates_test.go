package templates

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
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
			if n != "blog-db" && !(tp.Name == "plausible" && n == "blog-events") && !((tp.Name == "outline" || tp.Name == "nextcloud") && n == "blog-redis") {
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
params: [{name: domain, required: true}, {name: key, secret: true}]
apps:
  "${name}":
    image: nginx
    env: {K: "${key}", U: "https://${domain}/"}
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
	if env["U"] != "https://d.io/" || len(env["K"].(string)) != 64 {
		t.Fatalf("env %v", env)
	}
	if _, err := Parse([]byte("name: y\napps:\n  a: {image: \"${nope}\"}\n")); err == nil {
		t.Fatal("unknown placeholder: no error")
	}
}

// TestBuiltinValid: every built-in template, expanded with its defaults,
// gives apps and databases that pass the same checks as a PUT.
func TestBuiltinValid(t *testing.T) {
	const proj, env = "p", "production"
	for _, tp := range Builtin() {
		dbs, apps, _, err := tp.Expand("x", map[string]string{"domain": "x.example.com"})
		if err != nil {
			t.Fatalf("%s: %v", tp.Name, err)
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
		if !strings.Contains(tp.Notes, "${domain}") {
			t.Errorf("%s: notes do not say where to sign in", tp.Name)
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
