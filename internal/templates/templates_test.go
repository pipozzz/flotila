package templates

import (
	"strings"
	"testing"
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
			if n != "blog-db" && !(tp.Name == "plausible" && n == "blog-events") {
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
