package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

// A record written a moment ago is not on a server that lags behind yet:
// what follows the write must still find it (a restore from the trash was
// refused as "in the trash"; an app would not find the add-on just made).
func TestSavedRecordOnLaggingServer(t *testing.T) {
	vars, done := fakeVars(t)
	defer done()
	u, err := url.Parse(vars.Address())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Query().Has("stale") && strings.HasPrefix(r.URL.Path, "/v1/var/flotila/") {
			http.NotFound(w, r)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer srv.Close()
	nc, err := api.NewClient(&api.Config{Address: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{nomad: nc, store: store.New(nc)}
	const id = "shop--prod--web"
	if err := s.store.PutRecordItems(store.TrashApp, id, map[string]string{"spec": `{"name":"web","image":"nginx"}`}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutRecordItems(store.TrashDB, id, map[string]string{"spec": `{"name":"web","kind":"postgres"}`}); err != nil {
		t.Fatal(err)
	}
	if a, err := s.store.Get(id); err != nil || a.Image != "nginx" {
		t.Fatalf("Get: %v %v", a, err)
	}
	if a, err := s.store.GetSpec(id); err != nil || a.Image != "nginx" {
		t.Fatalf("GetSpec: %v %v", a, err)
	}
	if d, err := s.store.GetDB(id); err != nil || d.Kind != "postgres" {
		t.Fatalf("GetDB: %v %v", d, err)
	}
	if a, err := s.savedApp(id); err != nil || a.Image != "nginx" {
		t.Fatalf("savedApp: %v %v", a, err)
	}
	if d, err := s.savedDB(id); err != nil || d.Kind != "postgres" {
		t.Fatalf("savedDB: %v %v", d, err)
	}
	if _, err := s.store.Get("shop--prod--nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a missing app: %v", err)
	}
}
