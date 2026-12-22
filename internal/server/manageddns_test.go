package server

import (
	"slices"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/edgedns"
	"github.com/pipozzz/flotila/internal/store"
)

func TestManagedDNSPlan(t *testing.T) {
	web := func(id string, domains ...string) *app.App {
		return &app.App{ID: id, Project: "shop", Services: []app.Service{{Name: "web", Domains: domains}}}
	}
	apps := []*app.App{
		web("shop--prod--web", "shop.example.com", "www.example.com", "old.example.com", "*.example.com"),
		web("shop--prod--api", "api.example.com", "shop.example.com"),
		web("shop--prod--x", "edge.example.com", "taken.example.org", "other.example.net", "dup.example.io", "legacy.example.net"),
	}
	now := time.Now()
	claims := map[string][]app.DomainClaim{
		"shop": {
			{Domain: "*.example.com", Status: app.ClaimVerified, Verified: now},
			{Domain: "old.example.com", Status: app.ClaimVerified, Grandfathered: true},
			{Domain: "taken.example.org", Status: app.ClaimVerified},
			{Domain: "other.example.net", Status: app.ClaimPending},
			{Domain: "dup.example.io", Status: app.ClaimVerified, Grandfathered: true},
			{Domain: "legacy.example.net", Status: app.ClaimVerified, Grandfathered: true},
		},
		"rival": {
			{Domain: "api.example.com", Status: app.ClaimVerified}, // narrower: the name is rival's
			{Domain: "dup.example.io", Status: app.ClaimVerified, Grandfathered: true},
		},
	}
	others := map[string]bool{"taken.example.org": true}
	plan := managedDNSPlan("shop", apps, others, claims, []string{"edge.example.com"}, nil)
	want := map[string]string{
		"shop.example.com":   "",
		"www.example.com":    "",
		"old.example.com":    "", // grandfathered, but the wildcard is proven
		"legacy.example.net": "grandfathered",
		"*.example.com":      "wildcard",
		"api.example.com":    "not_verified", // another project's narrower claim
		"edge.example.com":   "edge_name",
		"taken.example.org":  "shared",
		"other.example.net":  "not_verified", // pending
		"dup.example.io":     "not_verified", // two owners
	}
	for d, reason := range want {
		w := plan[d]
		if w == nil || w.Reason != reason {
			t.Errorf("%s: %+v, want reason %q", d, w, reason)
		}
		if reason != "" && dnsReasons[reason] == "" {
			t.Errorf("%s: no message for %q", d, reason)
		}
	}
	if len(plan) != len(want) {
		t.Fatalf("plan: %d names", len(plan))
	}
	if !slices.Equal(plan["shop.example.com"].Apps, []string{"shop--prod--api", "shop--prod--web"}) {
		t.Fatalf("apps: %v", plan["shop.example.com"].Apps)
	}
	// Another project never gets this project's names.
	if p := managedDNSPlan("rival", apps, nil, claims, nil, nil); p["shop.example.com"].Reason != "not_verified" || p["api.example.com"].Reason != "" {
		t.Fatalf("rival: %+v %+v", p["shop.example.com"], p["api.example.com"])
	}
	// The limit.
	var many []string
	for i := range dnsMaxNames + 3 {
		many = append(many, string(rune('a'+i/26))+string(rune('a'+i%26))+".example.com")
	}
	p := managedDNSPlan("shop", []*app.App{web("shop--prod--web", many...)}, nil, claims, nil, nil)
	n := 0
	for _, w := range p {
		if w.Reason == "limit" {
			n++
		}
	}
	if n != 3 || p[many[len(many)-1]].Reason != "limit" {
		t.Fatalf("over the limit: %d", n)
	}
	// Names with records keep their place: the last name has records, a
	// new name sorting before it must not push it out.
	have := map[string]bool{many[len(many)-1]: true}
	p = managedDNSPlan("shop", []*app.App{web("shop--prod--web", many...)}, nil, claims, nil, have)
	if p[many[len(many)-1]].Reason != "" || p[many[len(many)-4]].Reason != "limit" {
		t.Fatalf("kept name: %+v %+v", p[many[len(many)-1]], p[many[len(many)-4]])
	}
}

func TestEdgeTargets(t *testing.T) {
	now := time.Now()
	if _, r := edgeTargets(nil, now); r == "" {
		t.Fatal("no edge DNS")
	}
	d := &store.EdgeDNS{Enabled: true, Status: store.EdgeDNSStatus{Checked: now.Add(-time.Minute), Nodes: []edgedns.Node{
		{ID: "a", PublicIP: "203.0.113.2", InDNS: true},
		{ID: "b", PublicIP: "203.0.113.1", InDNS: true},
		{ID: "c", PublicIP: "203.0.113.3"},
	}}}
	if a, r := edgeTargets(d, now); r != "" || !slices.Equal(a, []string{"203.0.113.1", "203.0.113.2"}) {
		t.Fatalf("targets: %v %q", a, r)
	}
	d.Enabled = false
	if _, r := edgeTargets(d, now); r == "" {
		t.Fatal("off")
	}
	d.Enabled, d.Status.Checked = true, now.Add(-time.Hour)
	if _, r := edgeTargets(d, now); r == "" {
		t.Fatal("stale")
	}
}

func TestDNSBackoff(t *testing.T) {
	if nameBackoff(0) != 0 || nameBackoff(1) != time.Minute || nameBackoff(3) != 4*time.Minute || nameBackoff(40) != dnsMaxBackoff {
		t.Fatal("name backoff")
	}
	var b dnsBackoff
	now := time.Now()
	if _, w := b.wait(now); w {
		t.Fatal("waiting at start")
	}
	if u := b.hit(now); u.Sub(now) != time.Minute {
		t.Fatalf("first: %v", u.Sub(now))
	}
	if u := b.hit(now); u.Sub(now) != 2*time.Minute {
		t.Fatalf("second: %v", u.Sub(now))
	}
	if _, w := b.wait(now.Add(time.Minute)); !w {
		t.Fatal("not waiting")
	}
	for range 10 {
		b.hit(now)
	}
	if u, _ := b.wait(now); u.Sub(now) != dnsMaxBackoff {
		t.Fatalf("cap: %v", u.Sub(now))
	}
	b.ok()
	if u := b.hit(now); u.Sub(now) != time.Minute {
		t.Fatal("reset")
	}
}

// Another project's app on a name must not make this project delete the
// records it made (held as they are, a conflict); an unwanted name goes
// only on the second pass.
func TestManagedDNSRemovalsHoldShared(t *testing.T) {
	now := time.Now()
	owned := []edgedns.Record{{ID: "r1", Name: "shop.example.com", Content: "203.0.113.1"}}
	st := &store.ManagedDNS{Project: "shop", Manage: true, Records: map[string]*store.ManagedRecord{
		"shop.example.com": {Name: "shop.example.com", Provider: "cloudflare", Status: dnsOK, Owned: slices.Clone(owned)},
		"gone.example.com": {Name: "gone.example.com", Provider: "cloudflare", Status: dnsOK, Owned: slices.Clone(owned)},
	}}
	plan := map[string]*dnsWant{"shop.example.com": {Name: "shop.example.com", Apps: []string{"shop--prod--web"}, Reason: "shared"}}
	// No provider: any call would panic.
	r := &dnsRun{provider: "cloudflare", in: &dnsInputs{}, now: now, budget: dnsPassBudget}
	for pass := range 3 {
		out := r.removals(st, plan)
		rec := out["shop.example.com"]
		if rec == nil || rec.Status != dnsConflict || !rec.Unwanted.IsZero() || len(rec.Owned) != 1 {
			t.Fatalf("pass %d: shared %+v", pass, rec)
		}
		if g := out["gone.example.com"]; g == nil || g.Status != dnsRemoving || g.Unwanted.IsZero() {
			t.Fatalf("pass %d: unwanted %+v", pass, g)
		}
		st.Records = out
	}
}
