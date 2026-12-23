package app

import (
	"strings"
	"testing"
)

func TestPolicyNodePoolsValidate(t *testing.T) {
	for _, c := range []struct {
		p      Policy
		global bool
		want   string
	}{
		{Policy{Name: "p", NodePools: []string{"default", "team-*", "{project}", "{project}-gpu", "g?u"}}, false, ""},
		{Policy{Name: "p", NodePools: []string{"a/b"}}, false, "node_pools"},
		{Policy{Name: "p", NodePools: []string{"[ab]"}}, false, "node_pools"},
		{Policy{Name: "p", NodePools: []string{""}}, false, "node_pools"},
		{Policy{Name: "p", NodePools: []string{"{proj}"}}, false, "node_pools"},
		{Policy{Name: "p", NodePools: []string{strings.Repeat("a", 129)}}, false, "node_pools"},
		{Policy{Name: "p", Projects: []string{"shop"}, NodePools: []string{"a"}}, false, "only in global"},
		{Policy{Name: "p", Projects: []string{"shop", "!ml"}, NodePools: []string{"a"}}, true, ""},
		{Policy{Name: "p", Projects: []string{"Bad Name"}, NodePools: []string{"a"}}, true, "projects"},
	} {
		err := c.p.validate(nil, c.global)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: %v, want %q", c.p, err, c.want)
		}
	}
	if err := ValidatePolicies([]Policy{{Name: "p", Projects: []string{"x"}, NoLatest: true}}, []string{"production"}); err == nil {
		t.Fatal("a project's policy names no projects")
	}
	if err := ValidateGlobalPolicies([]Policy{{Name: "p", Projects: []string{"x"}, NoLatest: true}}); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyNodePoolsCheck(t *testing.T) {
	p := &Policy{Name: "pools", NodePools: []string{"team-*"}}
	plain := &App{Image: "x:1", Services: []Service{{Name: "web", Port: 80}}}
	got := strings.Join(p.CheckApp(plain), "\n")
	if got != "service web: runs in node pool default, allowed: team-*" {
		t.Fatalf("no placement is the default pool:\n%s", got)
	}
	pinned := &App{Image: "x:1", Services: []Service{
		{Name: "web", Port: 80, Placement: &Placement{Pool: "team-a"}},
		{Name: "worker", Placement: &Placement{Pool: "team-a", Spread: "none"}},
	}}
	if v := p.CheckApp(pinned); len(v) != 0 {
		t.Fatalf("all in team-a: %v", v)
	}
	mixed := &App{Image: "x:1", Services: []Service{
		{Name: "web", Port: 80, Placement: &Placement{Pool: "team-a"}},
		{Name: "worker", Placement: &Placement{Pool: "team-b"}},
	}}
	if v := p.CheckApp(mixed); len(v) != 1 || !strings.Contains(v[0], "cron jobs") {
		t.Fatalf("two pools: one-off jobs run in default: %v", v)
	}
	pref := &App{Image: "x:1", Services: []Service{{Name: "web", Port: 80, Placement: &Placement{Pool: "team-a", Prefer: true}}}}
	if v := p.CheckApp(pref); len(v) != 1 || !strings.Contains(v[0], "service web: runs in node pool default") {
		t.Fatalf("preferred falls back to default: %v", v)
	}
	if v := (&Policy{Name: "d", NodePools: []string{"default", "team-a"}}).CheckApp(pref); len(v) != 0 {
		t.Fatalf("default allowed: %v", v)
	}
	if v := p.CheckDB(&Database{Kind: "postgres", Placement: &Placement{Pool: "team-db"}}); len(v) != 0 {
		t.Fatalf("db in team-db: %v", v)
	}
	if v := p.CheckDB(&Database{Kind: "postgres"}); len(v) != 1 || !strings.Contains(v[0], "node pool default") {
		t.Fatalf("db without placement: %v", v)
	}
	if v := (&Policy{Name: "x", NoLatest: true}).CheckDB(&Database{Kind: "postgres", Placement: &Placement{Pool: "gpu"}}); len(v) != 0 {
		t.Fatalf("no node_pools rule: %v", v)
	}
}

func TestForProject(t *testing.T) {
	global := []Policy{
		{Name: "own", Projects: []string{"!ml"}, NodePools: []string{"default", "{project}"}},
		{Name: "ml", Projects: []string{"ml"}, NodePools: []string{"default", "gpu-*"}},
		{Name: "tags", NoLatest: true},
	}
	own := []Policy{{Name: "mine", NodePools: []string{"{project}"}}}
	shop := ForProject(global, "shop", own)
	if len(shop) != 3 || shop[0].Name != "own" || shop[0].NodePools[1] != "shop" || shop[2].NodePools[0] != "shop" {
		t.Fatalf("shop: %+v", shop)
	}
	if global[0].NodePools[1] != "{project}" {
		t.Fatal("ForProject changed the global list")
	}
	ml := ForProject(global, "ml", nil)
	if len(ml) != 2 || ml[0].Name != "ml" {
		t.Fatalf("ml: %+v", ml)
	}
	// A project's own policy narrows, never widens: each one is checked.
	a := &App{Image: "x:1", Services: []Service{{Name: "web", Port: 80, Placement: &Placement{Pool: "other"}}}}
	wide := ForProject(global, "shop", []Policy{{Name: "wide", NodePools: []string{"*"}}})
	v := Evaluate(wide, "production", a.CheckPolicy)
	if len(v.Deny) == 0 || !strings.HasPrefix(v.Deny[0], "own: ") {
		t.Fatalf("widened: %+v", v)
	}
	if v := Evaluate(ForProject(global, "shop", nil), "production", (&App{Image: "x:1", Services: []Service{{Name: "web", Port: 80, Placement: &Placement{Pool: "shop"}}}}).CheckPolicy); !v.Empty() {
		t.Fatalf("own pool: %+v", v)
	}
	// A pool named like another project's does not match {project}.
	if v := Evaluate(ForProject(global, "shop", nil), "production", (&App{Image: "x:1", Services: []Service{{Name: "web", Port: 80, Placement: &Placement{Pool: "blog"}}}}).CheckPolicy); len(v.Deny) == 0 {
		t.Fatal("other project's pool allowed")
	}
}
