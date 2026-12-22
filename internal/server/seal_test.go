package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/seal"
)

func TestOpenSealed(t *testing.T) {
	k1, _ := seal.NewKey()
	k2, _ := seal.NewKey()
	must := func(pub, key, project, v string) string {
		s, err := seal.Seal(pub, key, project, v)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	keys := func() ([]seal.Key, error) { return []seal.Key{k2, k1}, nil }
	doc := func() *iacDoc {
		d, err := parseDoc([]byte(`
project: shop
env_groups:
  mail: {env: {SMTP_PASSWORD: "` + must(k1.Public, "SMTP_PASSWORD", "", "mailpw") + `", SMTP_HOST: smtp.example.com}}
environments:
  prod:
    env_groups:
      stripe: {env: {STRIPE_KEY: "` + must(k2.Public, "STRIPE_KEY", "shop", "sk_live") + `"}}
    apps:
      web:
        image: nginx
        env: {DB_PASSWORD: "` + must(k2.Public, "DB_PASSWORD", "shop", "dbpw") + `", PLAIN: x, N: 3}
        services:
          - name: web
            port: 80
            env: {TOKEN: "` + must(k2.Public, "TOKEN", "", "tok") + `"}
`))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	d := doc()
	n, ids, err := openSealed(d, keys)
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 || len(ids) != 2 {
		t.Fatalf("n=%d ids=%v", n, ids)
	}
	app := d.Environments["prod"].Apps["web"]
	if app["env"].(map[string]any)["DB_PASSWORD"] != "dbpw" || app["env"].(map[string]any)["PLAIN"] != "x" {
		t.Fatalf("app env %v", app["env"])
	}
	if svc := app["services"].([]any)[0].(map[string]any); svc["env"].(map[string]any)["TOKEN"] != "tok" {
		t.Fatalf("service env %v", svc["env"])
	}
	if d.EnvGroups["mail"].Env["SMTP_PASSWORD"] != "mailpw" || d.Environments["prod"].EnvGroups["stripe"].Env["STRIPE_KEY"] != "sk_live" {
		t.Fatal("groups not opened")
	}
	note := openSealedNote(n, ids)
	for _, v := range []string{"dbpw", "tok", "mailpw", "sk_live"} {
		if strings.Contains(note, v) {
			t.Fatal("note shows a value")
		}
	}

	// No sealed values: the keys are never read.
	plain, _ := parseDoc([]byte("project: shop\nenvironments: {prod: {apps: {web: {image: nginx, env: {A: b}, services: [{name: web}]}}}}\n"))
	if n, _, err := openSealed(plain, func() ([]seal.Key, error) { return nil, errors.New("read") }); err != nil || n != 0 {
		t.Fatalf("%d %v", n, err)
	}

	// Refusals: another key name, another project, an unknown key.
	for _, c := range []struct{ val, want string }{
		{must(k1.Public, "OTHER", "", "v"), "sealed for the key OTHER"},
		{must(k1.Public, "DB_PASSWORD", "blog", "v"), "sealed for the project blog"},
		{must(func() string { k, _ := seal.NewKey(); return k.Public }(), "DB_PASSWORD", "", "v"), "does not open"},
		{"sealed:v9:abc", "unknown sealed format"},
	} {
		d := doc()
		d.Environments["prod"].Apps["web"]["env"].(map[string]any)["DB_PASSWORD"] = c.val
		_, _, err := openSealed(d, keys)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "app prod/web: env DB_PASSWORD") {
			t.Errorf("%s: %v", c.want, err)
		}
	}
}
