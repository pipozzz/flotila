package app

import (
	"slices"
	"testing"
)

func TestDomainClaimCovers(t *testing.T) {
	v := func(d string) DomainClaim { return DomainClaim{Domain: d, Status: ClaimVerified} }
	cases := []struct {
		claim, d string
		want     bool
	}{
		{"example.com", "example.com", true},
		{"example.com", "www.example.com", false}, // an exact claim is just that name
		{"example.com", "*.example.com", false},
		{"*.example.com", "www.example.com", true},
		{"*.example.com", "a.b.example.com", true},
		{"*.example.com", "*.example.com", true},
		{"*.example.com", "*.shop.example.com", true},
		{"*.example.com", "example.com", false}, // the apex needs its own claim
		{"*.example.com", "badexample.com", false},
		{"*.example.com", "www.badexample.com", false},
	}
	for _, c := range cases {
		cl := v(c.claim)
		if got := cl.Covers(c.d); got != c.want {
			t.Errorf("%s covers %s = %v, want %v", c.claim, c.d, got, c.want)
		}
	}
	p := DomainClaim{Domain: "example.com", Status: ClaimPending}
	if p.Covers("example.com") {
		t.Error("a pending claim covers nothing")
	}
}

func TestDomainOwners(t *testing.T) {
	v := func(d string) DomainClaim { return DomainClaim{Domain: d, Status: ClaimVerified} }
	claims := map[string][]DomainClaim{
		"zone":   {v("*.example.com"), v("example.com")},
		"shop":   {v("shop.example.com"), v("*.shop.example.com")},
		"legacy": {{Domain: "old.example.com", Status: ClaimVerified, Grandfathered: true}},
		"dup":    {{Domain: "old.example.com", Status: ClaimVerified, Grandfathered: true}},
	}
	cases := map[string][]string{
		"example.com":          {"zone"},
		"www.example.com":      {"zone"},
		"shop.example.com":     {"shop"}, // the narrower claim wins over zone's wildcard
		"api.shop.example.com": {"shop"},
		"old.example.com":      {"dup", "legacy"},
		"other.org":            nil,
	}
	for d, want := range cases {
		if got := DomainOwners(claims, d); !slices.Equal(got, want) {
			t.Errorf("owners of %s = %v, want %v", d, got, want)
		}
	}
}

func TestUnverifiedDomains(t *testing.T) {
	set := &DomainSettings{Require: true, FreeSuffixes: []string{"apps.example.net"}}
	claims := map[string][]DomainClaim{"shop": {{Domain: "shop.com", Status: ClaimVerified}, {Domain: "*.shop.com", Status: ClaimPending}}}
	got := UnverifiedDomains(set, claims, "shop", []string{"shop.com", "www.shop.com", "x.apps.example.net", "apps.example.net", "kept.org", "new.org"}, []string{"kept.org"})
	if want := []string{"www.shop.com", "new.org"}; !slices.Equal(got, want) {
		t.Errorf("unverified = %v, want %v", got, want)
	}
	if got := UnverifiedDomains(&DomainSettings{}, nil, "shop", []string{"new.org"}, nil); got != nil {
		t.Errorf("verification off: %v", got)
	}
	if got := UnverifiedDomains(set, claims, "blog", []string{"shop.com"}, nil); len(got) != 1 {
		t.Errorf("another project's claim: %v", got)
	}
}

func TestDomainSettings(t *testing.T) {
	s := DomainSettings{FreeSuffixes: []string{" .Apps.Example.NET", "apps.example.net"}}
	s.Normalize()
	if !slices.Equal(s.FreeSuffixes, []string{"apps.example.net"}) {
		t.Fatalf("normalized: %v", s.FreeSuffixes)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if !s.Free("*.x.apps.example.net") || s.Free("example.net") {
		t.Error("Free")
	}
	bad := DomainSettings{FreeSuffixes: []string{"*.x.com"}}
	if bad.Validate() == nil {
		t.Error("a wildcard suffix")
	}
	if ChallengeName("*.example.com") != "_flotila-challenge.example.com" || ChallengeName("a.example.com") != "_flotila-challenge.a.example.com" {
		t.Error("ChallengeName")
	}
	if !ValidClaimDomain("*.example.com") || ValidClaimDomain("*.*.example.com") || ValidClaimDomain("example") {
		t.Error("ValidClaimDomain")
	}
}
