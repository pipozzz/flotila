package templates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const regWhoami = `name: whoami
title: Whoami
version: 1.2.0
params:
  - {name: domain, required: true}
apps:
  "${name}":
    image: traefik/whoami:v1.10
    services: [{name: web, port: 80, domains: ["${domain}"]}]
`

// fakeRepo writes a registry repository and returns its directory.
func fakeRepo(t *testing.T, files map[string]string) string {
	dir := t.TempDir()
	for p, c := range files {
		f := filepath.Join(dir, p)
		os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestBaseURL(t *testing.T) {
	old := GitHubRaw
	defer func() { GitHubRaw = old }()
	GitHubRaw = "https://raw.example/"
	for _, c := range []struct{ url, ref, want string }{
		{"https://github.com/acme/flotila-templates", "", "https://raw.example/acme/flotila-templates/main/"},
		{"https://github.com/acme/tpl.git", "v1.0", "https://raw.example/acme/tpl/v1.0/"},
		{"https://example.com/reg/index.json", "", "https://example.com/reg/"},
		{"https://example.com/reg", "", "https://example.com/reg/"},
	} {
		got, err := BaseURL(c.url, c.ref)
		if err != nil || got != c.want {
			t.Errorf("BaseURL(%s, %s) = %s, %v; want %s", c.url, c.ref, got, err, c.want)
		}
	}
	for _, c := range [][2]string{{"ftp://x/y", ""}, {"https://example.com/r", "main"}, {"https://github.com/acme", ""}, {"https://github.com/a/b", "../x"}, {"https://u:p@example.com/", ""}} {
		if _, err := BaseURL(c[0], c[1]); err == nil {
			t.Errorf("BaseURL(%s, %s) should fail", c[0], c[1])
		}
	}
}

func TestBuildIndexAndFetch(t *testing.T) {
	dir := fakeRepo(t, map[string]string{"templates/whoami/template.yaml": regWhoami})
	idx, err := BuildIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	var ix Index
	json.Unmarshal(idx, &ix)
	if len(ix.Templates) != 1 || ix.Templates[0].Version != "1.2.0" || ix.Templates[0].Path != "templates/whoami/template.yaml" {
		t.Fatalf("index: %s", idx)
	}
	priv, pub := GenerateKey()
	sig, err := Sign(priv, idx)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"/index.json": string(idx), "/index.json.sig": string(sig), "/templates/whoami/template.yaml": regWhoami}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(c))
	}))
	defer srv.Close()
	base := srv.URL + "/"
	key, err := ParsePublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	f, err := Fetch(ctx, srv.Client(), base, key, nil)
	if err != nil || !f.Signed || string(f.Sources["whoami"]) != regWhoami || len(f.Problems) != 0 {
		t.Fatalf("fetch: %+v %v", f, err)
	}
	// What the caller has is not downloaded again.
	f, _ = Fetch(ctx, srv.Client(), base, key, func(n, sum string) bool { return sum == ix.Templates[0].SHA256 })
	if len(f.Sources) != 0 || len(f.Entries) != 1 {
		t.Fatalf("cached: %+v", f)
	}
	// Another key does not verify.
	_, other := GenerateKey()
	k2, _ := ParsePublicKey(other)
	if _, err := Fetch(ctx, srv.Client(), base, k2, nil); err == nil || !strings.Contains(err.Error(), "verify") {
		t.Fatalf("wrong key: %v", err)
	}
	// A file changed after the index: a problem of that template only.
	files["/templates/whoami/template.yaml"] = strings.Replace(regWhoami, "v1.10", "v1.11", 1)
	f, err = Fetch(ctx, srv.Client(), base, nil, nil)
	if err != nil || f.Problems["whoami"] == "" || f.Sources["whoami"] != nil {
		t.Fatalf("tampered: %+v %v", f, err)
	}
	// A bad index fails the fetch.
	files["/index.json"] = `{"schema": 1, "templates": [{"name": "x", "version": "1", "path": "../etc/passwd", "sha256": "` + strings.Repeat("a", 64) + `"}]}`
	if _, err := Fetch(ctx, srv.Client(), base, nil, nil); err == nil {
		t.Fatal("path with .. accepted")
	}
	files["/index.json"] = `{"schema": 2, "templates": []}`
	if _, err := Fetch(ctx, srv.Client(), base, nil, nil); err == nil {
		t.Fatal("schema 2 accepted")
	}
}

// A registry of many templates: files are downloaded several at a time,
// and a fetch cut short fails as a whole.
func TestFetchMany(t *testing.T) {
	const n = 3 * fetchParallel
	repo := map[string]string{}
	for i := range n {
		name := fmt.Sprintf("whoami-%d", i)
		repo["templates/"+name+"/template.yaml"] = strings.Replace(regWhoami, "name: whoami\n", "name: "+name+"\n", 1)
	}
	idx, err := BuildIndex(fakeRepo(t, repo))
	if err != nil {
		t.Fatal(err)
	}
	// The first fetchParallel files are answered only once all of them
	// have been asked for.
	var asked atomic.Int32
	full := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.json" {
			w.Write(idx)
			return
		}
		if asked.Add(1) == fetchParallel {
			close(full)
		}
		select {
		case <-full:
		case <-time.After(5 * time.Second):
			http.Error(w, "not parallel", 500)
			return
		}
		w.Write([]byte(repo[strings.TrimPrefix(r.URL.Path, "/")]))
	}))
	defer srv.Close()
	f, err := Fetch(context.Background(), srv.Client(), srv.URL+"/", nil, nil)
	if err != nil || len(f.Sources) != n || len(f.Entries) != n || len(f.Problems) != 0 {
		t.Fatalf("fetch: %+v %v", f, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/index.json" {
			w.Write(idx)
			return
		}
		cancel()
		<-r.Context().Done()
	}))
	defer cut.Close()
	if f, err := Fetch(ctx, cut.Client(), cut.URL+"/", nil, nil); f != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled fetch: %+v %v", f, err)
	}
}

func TestBuildIndexChecks(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no version":     {"templates/whoami/template.yaml": strings.Replace(regWhoami, "version: 1.2.0\n", "", 1)},
		"directory name": {"templates/other/template.yaml": regWhoami},
		"empty":          {"README.md": "x"},
	} {
		if _, err := BuildIndex(fakeRepo(t, files)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestExpandVersionLabel(t *testing.T) {
	tp, err := Parse([]byte(strings.Replace(regWhoami, "1.2.0", "1.2.0+b1", 1)))
	if err != nil {
		t.Fatal(err)
	}
	_, apps, _, err := tp.Expand("w", map[string]string{"domain": "w.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if l := apps["w"]["labels"].(map[string]any); l["template-version"] != "1.2.0-b1" || l["template"] != "whoami" {
		t.Fatalf("labels: %v", l)
	}
	if _, err := Parse([]byte(strings.Replace(regWhoami, "1.2.0", "1 2", 1))); err == nil {
		t.Fatal("version with a space accepted")
	}
}
