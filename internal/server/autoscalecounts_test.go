package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/store"
)

// The range of groups from before v0.90.0 is lowered by the pool's other
// nodes, once.
func TestMigrateGroupCounts(t *testing.T) {
	type M = map[string]any
	vars, done := fakeVars(t)
	defer done()
	u, err := url.Parse(vars.Address())
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/nodes" {
			proxy.ServeHTTP(w, r)
			return
		}
		json.NewEncoder(w).Encode([]M{
			{"ID": "1", "Name": "one", "Status": "ready"}, {"ID": "2", "Name": "two", "Status": "ready", "NodePool": "default"},
			{"ID": "3", "Name": "gone", "Status": "down"}, {"ID": "4", "Name": "old-0a0b0c", "Status": "ready"},
			{"ID": "5", "Name": "db", "Status": "ready", "NodePool": "db"},
		})
	}))
	defer srv.Close()
	nc, err := api.NewClient(&api.Config{Address: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{nomad: nc, store: store.New(nc)}
	for _, g := range []*store.ScalingGroup{
		{Name: "old", NodePool: "default", Min: 2, Max: 6, Desired: 3},
		{Name: "small", NodePool: "default", Min: 0, Max: 2, Desired: 1},
		{Name: "new", NodePool: "default", Min: 1, Max: 6, Desired: 2, CountsOwn: true},
	} {
		if err := s.store.PutGroup(g); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string][3]int{"old": {0, 4, 1}, "small": {0, 0, 0}, "new": {1, 6, 2}}
	for range 2 { // a second run changes nothing
		if err := s.migrateGroupCounts(); err != nil {
			t.Fatal(err)
		}
		for name, w := range want {
			g, err := s.store.GetGroup(name)
			if err != nil {
				t.Fatal(err)
			}
			if got := [3]int{g.Min, g.Max, g.Desired}; got != w || !g.CountsOwn {
				t.Errorf("%s: %v (own %v), want %v", name, got, g.CountsOwn, w)
			}
		}
	}
}
