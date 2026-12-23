package server

import (
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestNodePoolPolicies(t *testing.T) {
	var down atomic.Bool
	nc, _, done := fakeFeatureNomad(t, nil, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}

	put := func(body string) int {
		w := httptest.NewRecorder()
		s.putGlobalPolicies(w, httptest.NewRequest("PUT", "/api/policies", strings.NewReader(body)))
		return w.Code
	}
	if c := put(`{"policies":[{"name":"pools","node_pools":["a/b"]}]}`); c != 422 {
		t.Fatalf("bad pattern: %d", c)
	}
	if c := put(`{"policies":[{"name":"pools","projects":["!ml"],"node_pools":["default","{project}"]},{"name":"ml","projects":["ml"],"node_pools":["gpu"]}]}`); c != 200 {
		t.Fatalf("put: %d", c)
	}
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"},
		Policies: []app.Policy{{Name: "wide", NodePools: []string{"*"}}}}); err != nil {
		t.Fatal(err)
	}
	ps, err := s.policiesFor("shop")
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].Name != "pools" || ps[0].NodePools[1] != "shop" || ps[1].Name != "wide" {
		t.Fatalf("shop: %+v", ps)
	}
	gpu := &app.App{Name: "web", Project: "shop", Environment: "production", Image: "x:1",
		Services: []app.Service{{Name: "web", Port: 80, Placement: &app.Placement{Pool: "gpu"}}}}
	if v := appViolations(ps, gpu); len(v.Deny) != 1 || !strings.Contains(v.Deny[0], "pools: service web: runs in node pool gpu") {
		t.Fatalf("the project's wide policy must not lift the global one: %+v", v)
	}
	if v := dbViolations(ps, &app.Database{Kind: "postgres", Project: "shop", Environment: "production", Placement: &app.Placement{Pool: "shop"}}); !v.Empty() {
		t.Fatalf("own pool: %+v", v)
	}
	ml, _ := s.policiesFor("ml")
	if len(ml) != 1 || ml[0].Name != "ml" {
		t.Fatalf("ml: %+v", ml)
	}
	gpu.Project = "ml"
	if v := appViolations(ml, gpu); !v.Empty() {
		t.Fatalf("ml: %+v", v)
	}
}
