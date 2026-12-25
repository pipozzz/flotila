package server

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/gitforge"
	"github.com/pipozzz/flotila/internal/gitforge/forgetest"
	"github.com/pipozzz/flotila/internal/github"
	"github.com/pipozzz/flotila/internal/github/ghtest"
	"github.com/pipozzz/flotila/internal/yamlx"
)

func TestDetectRepoGitHubPublic(t *testing.T) {
	fake := ghtest.New()
	fs := httptest.NewServer(fake)
	defer fs.Close()
	oldAPI, oldRaw := github.API, github.Raw
	github.API, github.Raw = fs.URL, fs.URL+"/raw"
	defer func() { github.API, github.Raw = oldAPI, oldRaw }()

	fake.Repo("acme/shop", "trunk")
	fake.PutFile("acme/shop", "trunk", "package.json", `{"scripts":{"start":"node server.js"}}`)
	fake.PutFile("acme/shop", "trunk", ".env.example", "DATABASE_URL=postgres://localhost/shop\n")
	fake.PutFile("acme/shop", "trunk", "README.md", "# shop")
	fake.PutFile("acme/shop", "trunk", "api/Dockerfile", "FROM golang\nEXPOSE 9000\n")
	fake.PutFile("acme/shop", "trunk", "api/flotila.yaml", "services:\n  - name: api\n    port: 9000\n  - name: worker\n")
	src := ghFiles{c: ghClient(), owner: "acme", repo: "shop"}

	// Private: no anonymous access.
	if _, err := detectRepo(context.Background(), src, "", ""); !github.NotFound(err) {
		t.Fatalf("private repository read anonymously: %v", err)
	}
	fake.Public("acme/shop")
	d, err := detectRepo(context.Background(), src, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if d.Ref != "trunk" || d.Stack.Kind != "node" || d.Stack.Port != 3000 || d.Stack.DB != "postgres" ||
		!slices.Equal(d.Files, []string{".env.example", "package.json"}) || d.Config != "" {
		t.Fatalf("root: %+v", d)
	}
	v := buildDetectView("https://github.com/acme/shop", "", "", "public", "", d, "", "")
	if v.Name != "shop" || v.Database == nil || v.Database.EnvVar != "DATABASE_URL" || v.App["source"].(map[string]any)["ref"] != "trunk" {
		t.Fatalf("view: %+v", v)
	}

	// A subdirectory with an app's repository config.
	d, err = detectRepo(context.Background(), src, "trunk", "api")
	if err != nil {
		t.Fatal(err)
	}
	if d.Stack.Kind != "dockerfile" || d.Stack.Port != 9000 || d.Config != "api/flotila.yaml" {
		t.Fatalf("api: %+v", d)
	}
	v = buildDetectView("https://github.com/acme/shop", "trunk", "api", "public", "", d, "", "")
	srcBody := v.App["source"].(map[string]any)
	svcs := v.App["services"].([]any)
	if v.Name != "api" || srcBody["context"] != "api" || srcBody["config_path"] != "api/flotila.yaml" || v.Config.Kind != "app" ||
		len(svcs) != 2 || svcs[0].(map[string]any)["port"] != 9000 || svcs[1].(map[string]any)["port"] != nil {
		t.Fatalf("api view: %+v", v)
	}
	if _, err := detectRepo(context.Background(), src, "trunk", "missing"); !github.NotFound(err) {
		t.Fatalf("missing directory: %v", err)
	}
}

func TestDetectRepoForges(t *testing.T) {
	for _, kind := range []string{gitforge.GitLab, gitforge.Gitea} {
		fake := forgetest.New(kind, "tok", "ann")
		fs := httptest.NewServer(fake)
		fake.Repo("team/site", "main")
		fake.PutFile("team/site", "main", "index.html", "<h1>hi</h1>")
		fake.PutFile("team/site", "main", "docs/a.md", "x")
		fake.PutFile("team/site", "main", "flotila.yaml", "project: old\nenvironments:\n  production:\n    apps: {site: {image: nginx}}\n")

		authed := forgeFiles{gitforge.New(kind, fs.URL, "tok"), "team/site"}
		d, err := detectRepo(context.Background(), authed, "", "")
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if d.Ref != "main" || d.Stack.Kind != "static" || d.Stack.Builder != "static" || d.Config != "flotila.yaml" ||
			!slices.Equal(d.Files, []string{"flotila.yaml", "index.html"}) {
			t.Fatalf("%s: %+v", kind, d)
		}
		v := buildDetectView(fs.URL+"/team/site", "", "", "git", "gl", d, "shop", "staging")
		if v.Config == nil || v.Config.Kind != "project" || v.App["source"].(map[string]any)["git"] != "gl" {
			t.Fatalf("%s view: %+v", kind, v)
		}
		js, _ := yamlx.ToJSON([]byte(v.Config.File))
		if !strings.Contains(string(js), `"project":"shop"`) || !strings.Contains(string(js), `"staging":`) || strings.Contains(string(js), "production") {
			t.Fatalf("%s project file: %s", kind, js)
		}

		anon := forgeFiles{&gitforge.Forge{Kind: kind, URL: fs.URL}, "team/site"}
		if _, err := detectRepo(context.Background(), anon, "", ""); !gitforge.NotFound(err) {
			t.Fatalf("%s: private repository read anonymously: %v", kind, err)
		}
		fake.Public("team/site")
		if d, err := detectRepo(context.Background(), anon, "", ""); err != nil || d.Stack.Kind != "static" {
			t.Fatalf("%s public: %+v %v", kind, d, err)
		}
		fs.Close()
	}
}

func TestProjectFileFor(t *testing.T) {
	two := []byte("project: x\nenvironments:\n  staging: {}\n  production: {}\n")
	if _, p := projectFileFor(two, "y", "dev"); !strings.Contains(p, "production, staging") {
		t.Fatalf("several environments: %q", p)
	}
	f, p := projectFileFor(two, "y", "staging")
	if js, _ := yamlx.ToJSON([]byte(f)); p != "" || !strings.Contains(string(js), `"project":"y"`) || !strings.Contains(string(js), "production") {
		t.Fatalf("kept: %s %q", js, p)
	}
	if _, p := projectFileFor([]byte("{"), "", ""); p == "" {
		t.Fatal("invalid YAML accepted")
	}
}

func TestDetectInputs(t *testing.T) {
	for _, c := range []struct {
		ref, path string
		ok        bool
	}{
		{"main", "", true}, {"feature/x", "apps/web", true}, {"a..b", "", false}, {"main", "../etc", false},
		{"main", "a//b", false}, {"main; rm", "", false}, {"", "a b", false},
	} {
		if err := checkDetectInput(c.ref, c.path); (err == nil) != c.ok {
			t.Errorf("%q %q: %v, want ok %v", c.ref, c.path, err, c.ok)
		}
	}
}
