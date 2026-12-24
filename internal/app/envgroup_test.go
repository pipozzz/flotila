package app

import (
	"errors"
	"testing"
)

func TestEnvRefs(t *testing.T) {
	refs := EnvRefs("https://${{api.DOMAIN}}/x?k=${{ keys.API_KEY }}")
	if len(refs) != 2 || refs[0] != (EnvRef{Name: "api", Key: "DOMAIN"}) || refs[1] != (EnvRef{Name: "keys", Key: "API_KEY"}) {
		t.Fatalf("refs: %+v", refs)
	}
	if r, ok := WholeEnvRef(" ${{db.URL}} "); !ok || r != (EnvRef{Name: "db", Key: "URL"}) {
		t.Fatalf("whole: %v %+v", ok, r)
	}
	if _, ok := WholeEnvRef("x${{db.URL}}"); ok {
		t.Fatal("embedded ref is not whole")
	}
	if len(EnvRefs("${{Api.URL}} ${api.URL} {{api.URL}}")) != 0 {
		t.Fatal("not references")
	}
	out, err := ReplaceEnvRefs("a=${{x.A}},b=${{y.B}}", func(r EnvRef) (string, error) {
		if r.Name == "y" {
			return "", errors.New("no y")
		}
		return "1", nil
	})
	if out != "a=1,b=" || err == nil {
		t.Fatalf("replace: %q %v", out, err)
	}
}

func TestEnvRefsService(t *testing.T) {
	refs := EnvRefs("http://${{api.worker.HOSTPORT}}/v1 ${{ api.url }} ${{api.web-2.PORT}}")
	want := []EnvRef{{"api", "worker", "HOSTPORT"}, {"api", "", "url"}, {"api", "web-2", "PORT"}}
	if len(refs) != len(want) {
		t.Fatalf("refs: %+v", refs)
	}
	for i := range want {
		if refs[i] != want[i] {
			t.Fatalf("ref %d: %+v, want %+v", i, refs[i], want[i])
		}
	}
	if r, ok := WholeEnvRef("${{api.worker.HOST}}"); !ok || r.String() != "${{api.worker.HOST}}" {
		t.Fatalf("whole: %v %+v", ok, r)
	}
	if len(EnvRefs("${{api.Worker.HOST}} ${{api.worker.x.HOST}}")) != 0 {
		t.Fatal("not references")
	}
}

func TestDerivedEnv(t *testing.T) {
	a := &App{Env: map[string]string{"A": "plain"}}
	if a.DerivedEnv() {
		t.Fatal("plain env is not derived")
	}
	a.Env["B"] = "${{api.URL}}"
	if !a.DerivedEnv() {
		t.Fatal("reference makes it derived")
	}
	b := &App{EnvGroups: []string{"shared"}}
	if !b.DerivedEnv() {
		t.Fatal("group makes it derived")
	}
	if b.RunEnv() != nil {
		t.Fatal("unresolved: own env")
	}
	b.Resolved = &ResolvedEnv{Env: map[string]string{"K": "v"}, Links: []DBLink{{DB: "p--e--db"}}}
	if b.RunEnv()["K"] != "v" || len(b.Links()) != 1 {
		t.Fatal("resolved env and links")
	}
	b.Resolved.SetDigest()
	d := b.Resolved.Digest
	b.Resolved.Env["K"] = "w"
	if b.Resolved.SetDigest(); b.Resolved.Digest == d {
		t.Fatal("digest follows the env")
	}
}

func TestEnvGroupValidate(t *testing.T) {
	g := &EnvGroup{Project: "shop", Name: "mail", Env: map[string]string{"SMTP_HOST": "x"}}
	if err := g.Validate(); err != nil {
		t.Fatal(err)
	}
	g.Env["bad-key"] = "x"
	g.Environment = "Prod"
	if err := g.Validate(); err == nil {
		t.Fatal("bad key and environment")
	}
	a := &App{EnvGroups: []string{"mail", "mail"}}
	if err := a.Validate(); err == nil {
		t.Fatal("duplicate group")
	}
}

func TestRefValue(t *testing.T) {
	a := &App{Services: []Service{{Name: "web", Domains: []string{"api.example.com"}}}}
	if v, ok := a.RefValue("URL"); !ok || v != "https://api.example.com" {
		t.Fatal(v)
	}
	if _, ok := (&App{}).RefValue("URL"); ok {
		t.Fatal("no domain, no URL")
	}
}
