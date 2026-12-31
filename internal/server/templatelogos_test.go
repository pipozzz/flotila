package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/templates"
)

// A refresh keeps what the registry says about its projects, the list
// carries it, and logos are read once, only for templates that have one.
func TestTemplateUpstreamAndLogos(t *testing.T) {
	repo := t.TempDir()
	write := func(name, s string) {
		t.Helper()
		f := filepath.Join(repo, name)
		os.MkdirAll(filepath.Dir(f), 0o755)
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"echo", "plain"} {
		write("templates/"+n+"/template.yaml", "name: "+n+"\nversion: \"1.0.0\"\napps:\n  \"${name}\":\n    image: traefik/whoami:v1.10\n    services: [{name: web, port: 80}]\n")
	}
	idx, err := templates.BuildIndex(repo)
	if err != nil {
		t.Fatal(err)
	}
	write("index.json", string(idx))
	write("site/stats.json", `{"projects": {"echo": {"repo": "https://github.com/traefik/whoami", "stars": 1200, "logo": true},
		"plain": {"stars": 3, "logo": false}, "gone": {"stars": 9, "logo": true}}}`)
	logo := "RIFF\x04\x00\x00\x00WEBPlogo"
	write("site/logos/echo.webp", logo)
	write("site/logos/plain.webp", logo)
	var logoReads atomic.Int32
	files := http.FileServer(http.Dir(repo))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Ext(r.URL.Path) == ".webp" {
			logoReads.Add(1)
		}
		files.ServeHTTP(w, r)
	}))
	defer srv.Close()
	old := templateHTTP
	templateHTTP = srv.Client()
	defer func() { templateHTTP = old }()

	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	reg := &store.TemplateRegistry{Name: "acme", URL: srv.URL}
	if err := s.store.PutTemplateRegistry(reg); err != nil {
		t.Fatal(err)
	}
	if reg = s.refreshTemplateRegistry(t.Context(), reg); reg.Error != "" {
		t.Fatal(reg.Error)
	}
	list := func() map[string]*templates.Upstream {
		t.Helper()
		w := httptest.NewRecorder()
		s.listTemplates(w, httptest.NewRequest("GET", "/api/templates", nil))
		var ts []*templates.Template
		if err := json.Unmarshal(w.Body.Bytes(), &ts); err != nil {
			t.Fatalf("%d %v", w.Code, err)
		}
		out := map[string]*templates.Upstream{}
		for _, x := range ts {
			if x.Source == "acme" {
				out[x.Name] = x.Upstream
			}
		}
		return out
	}
	up := list()
	if e := up["echo"]; e == nil || e.Stars != 1200 || e.Repo != "https://github.com/traefik/whoami" || e.Logo != "/api/template-logos/acme/echo" {
		t.Fatalf("echo: %+v", e)
	}
	if p := up["plain"]; p == nil || p.Stars != 3 || p.Logo != "" {
		t.Fatalf("plain: %+v", p)
	}

	get := func(reg, name string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/", nil)
		r.SetPathValue("name", reg)
		r.SetPathValue("template", name)
		w := httptest.NewRecorder()
		s.getTemplateLogo(w, r)
		return w
	}
	for range 2 {
		if w := get("acme", "echo"); w.Code != 200 || w.Body.String() != logo || w.Header().Get("Content-Type") != "image/webp" {
			t.Fatalf("logo: %d %q %v", w.Code, w.Body, w.Header())
		}
	}
	for _, x := range [][2]string{{"acme", "plain"}, {"acme", "gone"}, {"acme", "../index"}, {"other", "echo"}} {
		if w := get(x[0], x[1]); w.Code != 404 {
			t.Errorf("%v: %d", x, w.Code)
		}
	}
	if n := logoReads.Load(); n != 1 {
		t.Errorf("read logos %d times", n)
	}

	// A refresh whose stats cannot be read keeps the last ones; without the
	// file they go, and with the registry too.
	write("site/stats.json", "broken")
	if s.refreshTemplateRegistry(t.Context(), reg); reg.Error != "" || list()["echo"] == nil {
		t.Fatalf("broken stats: %q %v", reg.Error, list())
	}
	os.Remove(filepath.Join(repo, "site/stats.json"))
	if s.refreshTemplateRegistry(t.Context(), reg); reg.Error != "" || list()["echo"] != nil {
		t.Fatalf("no stats: %q %v", reg.Error, list())
	}
}
