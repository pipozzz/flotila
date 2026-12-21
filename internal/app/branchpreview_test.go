package app

import (
	"strings"
	"testing"
)

func TestBranchSlug(t *testing.T) {
	for in, want := range map[string]string{
		"feature/Login":                   "feature-login",
		"fix--double__dash":               "fix-double-dash",
		"/x/":                             "x",
		"___":                             "branch",
		"1-numbers":                       "1-numbers",
		strings.Repeat("abcdefghij", 4):   "abcdefghijabcdefghijabcdefg",
		"feature/abcdefghijklmnopqrstu-v": "feature-abcdefghijklmnopqrs",
	} {
		got := BranchSlug(in)
		if got != want {
			t.Errorf("BranchSlug(%q) = %q, want %q", in, got, want)
		}
		if err := ValidSegment("environment", BranchEnvPrefix+got); err != nil {
			t.Errorf("%q: %v", in, err)
		}
	}
}

func TestBranchEnvs(t *testing.T) {
	a, b := BranchEnvs("feature/a"), BranchEnvs("feature-a")
	if a[0] != "br-feature-a" || b[0] != a[0] {
		t.Fatalf("first names: %v %v", a, b)
	}
	if a[1] == b[1] || !strings.HasPrefix(a[1], "br-feature-a-") {
		t.Fatalf("hashed names: %v %v", a, b)
	}
	long := BranchEnvs("renovate/some-very-long-dependency-name-1.2.3")
	for _, e := range append(append(a, b...), long...) {
		if err := ValidSegment("environment", e); err != nil {
			t.Error(err)
		}
		if !IsBranchPreviewEnv(e) || !IsPreviewEnv(e) || IsPRPreviewEnv(e) {
			t.Errorf("%s: kind", e)
		}
	}
	if !IsPreviewEnv("pr-12") || IsPreviewEnv("staging") || IsPreviewEnv("pr-x") {
		t.Fatal("IsPreviewEnv")
	}
}

func TestBranchMatch(t *testing.T) {
	pv := &Previews{Branches: []string{"feature/*", "release/**", "hotfix", "!feature/wip-*"}}
	for b, want := range map[string]bool{
		"feature/login":     true,
		"feature/a/b":       false,
		"feature/wip-thing": false,
		"release/1.2":       true,
		"release/1/2/3":     true,
		"hotfix":            true,
		"hotfix/x":          false,
		"main":              false,
		"":                  false,
	} {
		if got := pv.BranchMatch(b); got != want {
			t.Errorf("%q: %v", b, got)
		}
	}
	var none *Previews
	if none.BranchMatch("x") || none.BranchLimit() != DefaultMaxBranches {
		t.Fatal("nil previews")
	}
}

func TestBranchPreviewValidate(t *testing.T) {
	p := Project{Name: "shop", Environments: []string{"staging"},
		Previews: &Previews{From: "staging", Domain: "pv.example.com", Branches: []string{"feature/*"}, MaxBranches: 3}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Previews{
		{From: "staging", Domain: "pv.example.com", Branches: []string{"!feature/*"}},
		{From: "staging", Domain: "pv.example.com", Branches: []string{"a**"}},
		{From: "staging", Domain: "pv.example.com", Branches: []string{"x"}, MaxBranches: 51},
		{From: "staging", Domain: "pv.example.com", Branches: make([]string, 21)},
	} {
		p.Previews = &bad
		if err := p.Validate(); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

func TestEnvDomain(t *testing.T) {
	pv := &Previews{Domain: "pv.example.com"}
	if d := pv.PreviewDomain(3, "shop", "web"); d != "pr-3-shop.pv.example.com" {
		t.Fatal(d)
	}
	if d := pv.EnvDomain("br-feature-a", "shop", "api"); d != "br-feature-a-shop-api.pv.example.com" {
		t.Fatal(d)
	}
	d := pv.EnvDomain("br-abcdefghijabcdefghijabcdefg", "a-very-long-application-name", "worker-two")
	if l, _, _ := strings.Cut(d, "."); len(l) > 63 || strings.HasSuffix(l, "-") {
		t.Fatalf("label %q", l)
	}
}
