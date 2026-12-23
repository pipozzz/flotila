package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pipozzz/flotila/internal/seal"
)

func chdir(t *testing.T, dir string) {
	t.Helper()
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
}

func TestDefaultApp(t *testing.T) {
	t.Setenv("FLOTILA_APP", "")
	t.Setenv("FLOTILA_URL", "https://admin.example.com")
	root := t.TempDir()
	sub := filepath.Join(root, "src", "web")
	os.MkdirAll(sub, 0o755)
	chdir(t, sub)
	a := newAppFlags("status", false)
	if _, err := a.appID(); err == nil || !strings.Contains(err.Error(), "flotila link") {
		t.Fatalf("no default: %v", err)
	}
	// flotila.yaml with one app.
	os.WriteFile(filepath.Join(sub, "flotila.yaml"), []byte("project: shop\nenvironments:\n  production:\n    apps:\n      web:\n        image: nginx\n"), 0o644)
	if id, err := a.appID(); err != nil || id != "shop--production--web" {
		t.Fatalf("yaml: %q %v", id, err)
	}
	// Two apps: no default from the file.
	os.WriteFile(filepath.Join(sub, "flotila.yaml"), []byte("project: shop\nenvironments:\n  production:\n    apps:\n      web: {}\n      worker: {}\n"), 0o644)
	if id := yamlApp(); id != "" {
		t.Fatalf("two apps: %q", id)
	}
	// A link in a parent directory wins over the file.
	if _, err := writeLink(root, appLink{URL: "https://admin.example.com", Project: "blog", Environment: "staging", App: "ghost"}); err != nil {
		t.Fatal(err)
	}
	if id, from := implicitApp(); id != "blog--staging--ghost" || !strings.HasSuffix(from, filepath.Join(".flotila", "link")) {
		t.Fatalf("link: %q %q", id, from)
	}
	// A link to another server is not used.
	t.Setenv("FLOTILA_URL", "https://other.example.com")
	if id, _ := implicitApp(); id != "" {
		t.Fatalf("link of another server used: %q", id)
	}
	t.Setenv("FLOTILA_URL", "https://admin.example.com")
	// -a and FLOTILA_APP win over both.
	*a.app = "shop/prod/api"
	if id, _ := a.appID(); id != "shop--prod--api" {
		t.Fatalf("-a: %q", id)
	}
	t.Setenv("FLOTILA_APP", "x/y/z")
	if id, _ := newAppFlags("status", false).appID(); id != "x--y--z" {
		t.Fatalf("FLOTILA_APP: %q", id)
	}
	chdir(t, root)
	if err := cmdUnlink(nil); err != nil {
		t.Fatal(err)
	}
	if _, p := findLink(); p != "" {
		t.Fatalf("still linked: %s", p)
	}
	if _, err := os.Stat(filepath.Join(root, ".flotila")); !os.IsNotExist(err) {
		t.Fatal("empty .flotila left behind")
	}
}

func TestEnsureGitignore(t *testing.T) {
	dir := t.TempDir()
	if added, err := ensureGitignore(dir); !added || err != nil {
		t.Fatalf("new: %v %v", added, err)
	}
	if added, _ := ensureGitignore(dir); added {
		t.Fatal("added twice")
	}
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("node_modules"), 0o644)
	ensureGitignore(dir)
	b, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if !strings.HasPrefix(string(b), "node_modules\n") || !gitignored(filepath.Join(dir, ".gitignore")) {
		t.Fatalf("appended: %q", b)
	}
}

// The browser login against a fake server: request, two polls pending,
// then the token sealed to the CLI's key.
func TestBrowserLogin(t *testing.T) {
	var polls atomic.Int32
	var pub string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/cli-auth":
			var m map[string]string
			json.NewDecoder(r.Body).Decode(&m)
			pub = m["public_key"]
			w.WriteHeader(201)
			json.NewEncoder(w).Encode(map[string]any{"code": "BCDF-GHJK", "secret": "s3cret", "url": "http://ui/#/cli-auth?code=BCDF-GHJK", "interval": 1})
		case "/api/cli-auth/poll":
			var m map[string]string
			json.NewDecoder(r.Body).Decode(&m)
			if m["secret"] != "s3cret" || m["code"] != "BCDF-GHJK" {
				w.WriteHeader(404)
				return
			}
			if polls.Add(1) < 2 {
				w.WriteHeader(202)
				json.NewEncoder(w).Encode(map[string]string{"status": "pending"})
				return
			}
			sealed, err := seal.Seal(pub, "FLOTILA_TOKEN", "", "flotila_ada.0123456789.secret")
			if err != nil {
				t.Error(err)
			}
			json.NewEncoder(w).Encode(map[string]string{"status": "approved", "sealed_token": sealed, "user": "ada"})
		}
	}))
	defer ts.Close()
	var opened []string
	old := openBrowser
	openBrowser = func(u string) error { opened = append(opened, u); return nil }
	t.Cleanup(func() { openBrowser = old })
	tok, err := browserLogin(ts.URL, true)
	if err != nil || tok != "flotila_ada.0123456789.secret" {
		t.Fatalf("token %q %v", tok, err)
	}
	if len(opened) != 1 || opened[0] != "http://ui/#/cli-auth?code=BCDF-GHJK" {
		t.Fatalf("opened %v", opened)
	}
	if _, err := browserLogin(ts.URL+"/nothing", false); err == nil {
		t.Fatal("no server, no error")
	}
}
