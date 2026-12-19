package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/yamlx"
)

func dirWith(t *testing.T, files map[string]string) string {
	t.Helper()
	d := t.TempDir()
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(d, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestDetectStack(t *testing.T) {
	for _, c := range []struct {
		files   map[string]string
		kind    string
		port    int
		builder string
	}{
		{map[string]string{"Dockerfile": "FROM nginx\nEXPOSE 80\n", "package.json": "{}"}, "dockerfile", 80, "auto"},
		{map[string]string{"Dockerfile": "FROM scratch\n"}, "dockerfile", 8080, "auto"},
		{map[string]string{"package.json": `{"scripts":{"start":"node server.js"}}`}, "node", 3000, "auto"},
		{map[string]string{"package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"vite":"^6"}}`}, "static", 8080, "static"},
		{map[string]string{"go.mod": "module x\n"}, "go", 8080, "auto"},
		{map[string]string{"requirements.txt": "flask\n"}, "python", 8000, "auto"},
		{map[string]string{"pyproject.toml": ""}, "python", 8000, "auto"},
		{map[string]string{"Gemfile": ""}, "ruby", 3000, "auto"},
		{map[string]string{"index.html": "<h1>hi</h1>"}, "static", 8080, "static"},
		{map[string]string{"README.md": ""}, "unknown", 8080, "auto"},
	} {
		st := detectStack(dirWith(t, c.files))
		if st.Kind != c.kind || st.Port != c.port || st.Builder != c.builder {
			t.Errorf("%v: %+v, want %s %d %s", c.files, st, c.kind, c.port, c.builder)
		}
	}
}

func TestDetectDB(t *testing.T) {
	for _, c := range []struct {
		files map[string]string
		kind  string
	}{
		{map[string]string{".env.example": "PORT=3000\nDATABASE_URL=postgres://u:p@localhost/app\n"}, "postgres"},
		{map[string]string{".env.example": "DATABASE_URL=\"mysql://root@db/app\"\n"}, "mysql"},
		{map[string]string{".env.sample": "export REDIS_URL=redis://localhost\n"}, "redis"},
		{map[string]string{".env.example": "MONGODB_URL=mongodb://x\n"}, "mongodb"},
		{map[string]string{".env.example": "DATABASE_URL=\n"}, "postgres"},
		{map[string]string{"compose.yaml": "services:\n  web: {build: .}\n  db: {image: 'postgres:17'}\n"}, "postgres"},
		{map[string]string{"docker-compose.yml": "services:\n  cache:\n    image: docker.io/library/redis:7\n"}, "redis"},
		{map[string]string{"docker-compose.yml": "services:\n  m:\n    image: mongo:8\n"}, "mongodb"},
		{map[string]string{".env.example": "SECRET=x\n"}, ""},
	} {
		if kind, why := detectDB(dirWith(t, c.files)); kind != c.kind || (kind != "" && why == "") {
			t.Errorf("%v: %q (%s), want %q", c.files, kind, why, c.kind)
		}
	}
}

func TestHTTPSRemote(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:acme/shop.git\n":         "https://github.com/acme/shop",
		"ssh://git@gitlab.example.com/a/b/c.git": "https://gitlab.example.com/a/b/c",
		"https://github.com/acme/shop.git":       "https://github.com/acme/shop",
		"https://github.com/acme/shop/":          "https://github.com/acme/shop",
		"https://user:tok@github.com/acme/shop":  "",
		"/srv/git/shop.git":                      "",
		"http://github.com/acme/shop":            "",
	} {
		if got := httpsRemote(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestSegment(t *testing.T) {
	for in, want := range map[string]string{"My_Shop": "my-shop", "shop": "shop", "2048": "app-2048", "a--b": "a-b", strings.Repeat("x", 40): strings.Repeat("x", 30)} {
		if got := segment(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestInitProjectFile(t *testing.T) {
	p := initPlan{Project: "shop", Env: "production", Name: "web", Domain: "shop.example.com", DBName: "db",
		Stack: stack{Kind: "node", Port: 3000, Builder: "auto", DB: "postgres"}}
	b, err := p.projectFile()
	if err != nil {
		t.Fatal(err)
	}
	j, err := yamlx.ToJSON(b)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	json.Unmarshal(j, &doc)
	env := doc["environments"].(map[string]any)["production"].(map[string]any)
	a := env["apps"].(map[string]any)["web"].(map[string]any)
	if doc["project"] != "shop" || env["databases"].(map[string]any)["db"].(map[string]any)["kind"] != "postgres" ||
		a["source"].(map[string]any)["upload"] != true || a["databases"].([]any)[0].(map[string]any)["db"] != "db" {
		t.Fatalf("file:\n%s", b)
	}
	// The API body links the database by its ID; a repo replaces upload.
	p.Repo, p.Ref = "https://github.com/acme/shop", "main"
	body := p.appBody()
	if body["databases"].([]any)[0].(map[string]any)["db"] != "shop--production--db" || body["source"].(map[string]any)["repo"] != p.Repo || body["source"].(map[string]any)["upload"] != nil {
		t.Fatalf("body: %v", body)
	}
}
