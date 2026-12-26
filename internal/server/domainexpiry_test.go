package server

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/rdap"
	"github.com/pipozzz/flotila/internal/rdap/rdaptest"
	"github.com/pipozzz/flotila/internal/store"
)

func TestNormalizeWarnDays(t *testing.T) {
	got, err := normalizeWarnDays([]int{7, 30, 7, 1})
	if err != nil || !slices.Equal(got, []int{30, 7, 1}) {
		t.Fatalf("got %v %v", got, err)
	}
	if got, err := normalizeWarnDays(nil); err != nil || got != nil {
		t.Fatalf("none: %v %v", got, err)
	}
	for _, bad := range [][]int{{0}, {366}, {1, 2, 3, 4, 5, 6, 7}} {
		if _, err := normalizeWarnDays(bad); err == nil {
			t.Errorf("%v must fail", bad)
		}
	}
}

func TestDomainLevel(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	warn := []int{30, 14, 7, 1}
	day := 24 * time.Hour
	for _, c := range []struct {
		r    store.DomainExpiry
		want string
	}{
		{store.DomainExpiry{State: store.DomainOK, Expires: now.Add(100 * day)}, "ok"},
		{store.DomainExpiry{State: store.DomainOK, Expires: now.Add(20 * day)}, "warn"},
		{store.DomainExpiry{State: store.DomainOK, Expires: now.Add(12 * time.Hour)}, "critical"},
		{store.DomainExpiry{State: store.DomainOK, Expires: now.Add(-day)}, "critical"},
		{store.DomainExpiry{State: store.DomainOK, Expires: now.Add(100 * day), Status: []string{"clientHold"}}, "critical"},
		{store.DomainExpiry{State: store.DomainUnknown}, "unknown"},
		{store.DomainExpiry{State: store.DomainError}, "warn"},
		{store.DomainExpiry{State: store.DomainError, Expires: now.Add(100 * day), LastOK: now.Add(-3 * day)}, "warn"},
		{store.DomainExpiry{State: store.DomainError, Expires: now.Add(100 * day), LastOK: now.Add(-day)}, "ok"},
	} {
		if got := domainLevel(&c.r, warn, now); got != c.want {
			t.Errorf("%+v: %s, want %s", c.r, got, c.want)
		}
	}
}

// Each warning step fires once; earlier steps stay firing (kept), owners
// get their own alerts, holds alert apart.
func TestDomainAlertObservations(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	uses := map[string]*domainUse{
		"example.com": {Domain: "example.com", Names: []string{"a.example.com", "apps.example.com", "b.example.com"},
			Projects: map[string]bool{"shop": true, "blog": true}, Cluster: true,
			byProj: map[string][]string{"shop": {"a.example.com"}, "blog": {"b.example.com"}}},
		"far.org": {Domain: "far.org", Names: []string{"far.org"}, Projects: map[string]bool{"shop": true}, byProj: map[string][]string{"shop": {"far.org"}}},
	}
	recs := map[string]*store.DomainExpiry{
		"example.com": {Domain: "example.com", State: store.DomainOK, Expires: now.Add(10 * day), Registrar: "Reg Inc", Status: []string{"clientHold", "active"}},
		"far.org":     {Domain: "far.org", State: store.DomainOK, Expires: now.Add(200 * day)},
	}
	obs, keep := domainAlertObservations(uses, recs, []int{30, 14, 7, 1}, now)
	var exp, hold []observation
	for _, o := range obs {
		switch o.kind {
		case "domain_expiring":
			exp = append(exp, o)
		case "domain_status":
			hold = append(hold, o)
		}
	}
	if len(exp) != 3 || len(hold) != 3 || len(keep) != 3 {
		t.Fatalf("expiring %+v holds %+v keep %v", exp, hold, keep)
	}
	slices.SortFunc(exp, func(a, b observation) int { return strings.Compare(a.target, b.target) })
	if exp[0].target != "example.com/_/2027-01-05@14" || exp[0].project != "" || exp[1].project != "blog" || exp[2].target != "example.com/shop/2027-01-05@14" {
		t.Fatalf("targets %+v", exp)
	}
	if d := exp[2].detail(0); !strings.Contains(d, "in 10 days") || !strings.Contains(d, "Reg Inc") || !strings.Contains(d, "a.example.com") || strings.Contains(d, "b.example.com") {
		t.Fatalf("detail %q", d)
	}
	if d := exp[0].detail(0); !strings.Contains(d, "apps.example.com") || strings.Contains(d, "a.example.com,") {
		t.Fatalf("cluster detail %q", d)
	}
	if !slices.Contains(keep, "domain_expiring/example.com/shop/2027-01-05@") {
		t.Fatalf("keep %v", keep)
	}
	if hold[0].target != "example.com/blog/clientHold" && hold[0].target != "example.com/shop/clientHold" && hold[0].target != "example.com/_/clientHold" {
		t.Fatalf("hold %+v", hold[0])
	}
	// The built-in rules turn them into conditions (no threshold).
	conds := conditions(builtinRules(), obs)
	if len(conds) != 6 {
		t.Fatalf("conditions %+v", conds)
	}
	// Past the 7-day step: a new key.
	recs["example.com"].Expires = now.Add(3 * day)
	obs, _ = domainAlertObservations(uses, recs, []int{30, 14, 7, 1}, now)
	if !slices.ContainsFunc(obs, func(o observation) bool { return o.target == "example.com/shop/2027-01-05@7" }) &&
		!slices.ContainsFunc(obs, func(o observation) bool { return strings.HasSuffix(o.target, "@7") }) {
		t.Fatalf("7 day step %+v", obs)
	}
	// Expired: step 0.
	recs["example.com"].Expires = now.Add(-day)
	obs, _ = domainAlertObservations(uses, recs, []int{30, 14, 7, 1}, now)
	if !slices.ContainsFunc(obs, func(o observation) bool {
		return strings.HasSuffix(o.target, "@0") && strings.Contains(o.detail(0), "expired on")
	}) {
		t.Fatalf("expired %+v", obs)
	}
	// Renewed and no holds: nothing.
	recs["example.com"].Expires, recs["example.com"].Status = now.Add(365*day), nil
	if obs, keep := domainAlertObservations(uses, recs, []int{30, 14, 7, 1}, now); len(obs) != 0 || len(keep) != 0 {
		t.Fatalf("renewed %+v %v", obs, keep)
	}
}

func TestLookupDomain(t *testing.T) {
	f := rdaptest.New("com", "xy")
	defer f.Close()
	exp := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
	f.Set("example.com", rdaptest.Domain{Registrar: "Reg", Expires: exp, Status: []string{"client transfer prohibited"}, Nameservers: []string{"ns1.example.net"}})
	f.Set("shop.co.xy", rdaptest.Domain{Registrar: "XY Reg", Expires: exp}) // co.xy: a suffix Registrable does not know
	s := &Server{rdap: &rdap.Client{HTTP: f.Client(), Bootstrap: f.BootstrapURL(), AllowHTTP: true}}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()

	r := s.lookupDomain(ctx, &domainUse{Domain: "example.com", Names: []string{"www.example.com"}}, nil, now)
	if r.State != store.DomainOK || r.Registrar != "Reg" || !r.Expires.Equal(exp) || !slices.Equal(r.Status, []string{"clientTransferProhibited"}) || !r.LastOK.Equal(now) {
		t.Fatalf("ok: %+v", r)
	}
	r = s.lookupDomain(ctx, &domainUse{Domain: "co.xy", Names: []string{"www.shop.co.xy"}}, nil, now)
	if r.State != store.DomainOK || r.LookedUp != "shop.co.xy" || r.Registrar != "XY Reg" {
		t.Fatalf("longer: %+v", r)
	}
	r = s.lookupDomain(ctx, &domainUse{Domain: "example.zz", Names: []string{"example.zz"}}, nil, now)
	if r.State != store.DomainUnknown || r.Error != "" {
		t.Fatalf("no RDAP: %+v", r)
	}
	r = s.lookupDomain(ctx, &domainUse{Domain: "nope.com", Names: []string{"nope.com"}}, nil, now)
	if r.State != store.DomainNotFound {
		t.Fatalf("not found: %+v", r)
	}
	// An error keeps the last answer.
	f.Close()
	old := &store.DomainExpiry{Domain: "example.com", State: store.DomainOK, Expires: exp, Registrar: "Reg", LastOK: now.Add(-24 * time.Hour)}
	r = s.lookupDomain(ctx, &domainUse{Domain: "example.com", Names: []string{"example.com"}}, old, now)
	if r.State != store.DomainError || r.Error == "" || !r.Expires.Equal(exp) || r.Registrar != "Reg" || !r.LastOK.Equal(old.LastOK) {
		t.Fatalf("error: %+v", r)
	}
	if !domainDue(r, now.Add(2*time.Hour)) || domainDue(r, now.Add(time.Minute)) {
		t.Fatal("an error is looked up again after an hour")
	}
	old.Checked = now.Add(-time.Hour)
	if domainDue(old, now) || !domainDue(old, now.Add(24*time.Hour)) || !domainDue(nil, now) {
		t.Fatal("due")
	}
}
