package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/templates"
)

// The refresh goes on when the client that asked for it is gone (a closed
// tab, a proxy's timeout), and its outcome is saved.
func TestTemplateRegistryRefreshOutlivesRequest(t *testing.T) {
	repo := t.TempDir()
	f := filepath.Join(repo, "templates", "echo", "template.yaml")
	os.MkdirAll(filepath.Dir(f), 0o755)
	src := "name: echo\ntitle: Echo\nversion: \"1.0.0\"\napps:\n  \"${name}\":\n    image: traefik/whoami:v1.10\n    services: [{name: web, port: 80}]\n"
	if err := os.WriteFile(f, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := templates.BuildIndex(repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "index.json"), idx, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	files := http.FileServer(http.Dir(repo))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel() // the client leaves while the index is on its way
		files.ServeHTTP(w, r)
	}))
	defer srv.Close()
	old := templateHTTP
	templateHTTP = srv.Client()
	defer func() { templateHTTP = old }()

	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.store.PutTemplateRegistry(&store.TemplateRegistry{Name: "acme", URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(ctx, "POST", "/api/template-registries/acme/refresh", nil)
	r.SetPathValue("name", "acme")
	w := httptest.NewRecorder()
	s.postTemplateRegistryRefresh(w, r)
	if w.Code != 200 {
		t.Fatalf("refresh: %d %s", w.Code, w.Body)
	}
	if ctx.Err() == nil {
		t.Fatal("the request was not cancelled")
	}
	reg, err := s.store.GetTemplateRegistry("acme")
	if err != nil || reg.Error != "" || reg.Templates != 1 || reg.RefreshedAt.IsZero() {
		t.Fatalf("saved: %+v %v", reg, err)
	}
}
