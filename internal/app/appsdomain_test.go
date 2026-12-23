package app

import (
	"regexp"
	"strings"
	"testing"
)

var labelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func TestAppsDomainLabel(t *testing.T) {
	for _, c := range []struct{ project, env, name, svc, want string }{
		{"shop", "production", "web", "web", "web-production-shop"},
		{"shop", "staging", "api", "", "api-staging-shop"},
		{"shop", "staging", "api", "admin", "admin-api-staging-shop"},
		{"", "", "Legacy_App", "web", "legacy-app"},
		{"", "", "", "", "app"},
	} {
		if got := AppsDomainLabel(c.project, c.env, c.name, c.svc); got != c.want {
			t.Errorf("%+v: got %q", c, got)
		}
	}
	long := strings.Repeat("a", 30)
	l := AppsDomainLabel(long, long, long, "web")
	if len(l) > 63 || !labelRe.MatchString(l) || !strings.HasPrefix(l, long+"-") {
		t.Fatalf("long label %q (%d)", l, len(l))
	}
	if l2 := AppsDomainLabel(long, long, long+"b"[:0], "web"); l2 != l {
		t.Fatalf("not stable: %q %q", l, l2)
	}
	if other := AppsDomainLabel(long, long, strings.Repeat("a", 29)+"b", "web"); other == l {
		t.Fatal("two long names, one label")
	}
	// A cut that ends at a dash drops it.
	x := AppsDomainLabel(strings.Repeat("p", 30), strings.Repeat("e", 30), strings.Repeat("n", 23), "web")
	if !labelRe.MatchString(x) || strings.Contains(x, "--") {
		t.Fatalf("cut at a dash: %q", x)
	}
	alt := AppsDomainAlt("web-production-shop", "shop--production--web", "web")
	if alt == "web-production-shop" || !labelRe.MatchString(alt) || alt != AppsDomainAlt("web-production-shop", "shop--production--web", "web") {
		t.Fatalf("alt %q", alt)
	}
	if a2 := AppsDomainAlt(l, "x", "web"); len(a2) > 63 || !labelRe.MatchString(a2) {
		t.Fatalf("long alt %q", a2)
	}
}

func TestAppsDomainNames(t *testing.T) {
	ad := "apps.example.com"
	for d, under := range map[string]bool{"x.apps.example.com": true, "apps.example.com": true, "*.apps.example.com": true, "a.b.apps.example.com": true, "xapps.example.com": false, "example.com": false} {
		if UnderAppsDomain(ad, d) != under {
			t.Errorf("UnderAppsDomain(%s) != %v", d, under)
		}
	}
	if UnderAppsDomain("", "x.example.com") {
		t.Error("off: nothing under it")
	}
	if err := AppsDomainName(ad, "shop.apps.example.com"); err != nil {
		t.Error(err)
	}
	for _, d := range []string{"apps.example.com", "a.b.apps.example.com", "*.apps.example.com"} {
		if AppsDomainName(ad, d) == nil {
			t.Errorf("%s accepted", d)
		}
	}
	if AppsDomainName(ad, "shop.example.com") != nil {
		t.Error("other names are not its business")
	}
	if NormalizeAppsDomain(" *.Apps.Example.com. ") != ad {
		t.Error("normalize")
	}
	for _, bad := range []string{"localhost", "-x.example.com", "a b.com", strings.Repeat("a.", 100) + "com"} {
		if ValidateAppsDomain(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if ValidateAppsDomain(ad) != nil || ValidateAppsDomain("") != nil {
		t.Error("valid refused")
	}
	a := &App{Services: []Service{{Name: "web", Domains: []string{"AUTO"}}}}
	if !a.HasAutoDomain() {
		t.Error("auto")
	}
}
