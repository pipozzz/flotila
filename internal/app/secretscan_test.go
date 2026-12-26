package app

import (
	"strings"
	"testing"
)

func TestSecretScanSource(t *testing.T) {
	g := &GitSource{Repo: "https://example.com/r.git"}
	if g.SecretScanMode() != SecretScanWarn {
		t.Fatal("default warn")
	}
	if (&GitSource{FromApp: "p--e--x"}).SecretScanMode() != SecretScanOff || (*GitSource)(nil).SecretScanMode() != SecretScanOff {
		t.Fatal("followers and image apps: off")
	}
	g.SecretScan = &SecretScan{Mode: "block", Ignore: []string{"testdata/", "0123456789abcdef", "**/*.pem"}}
	if errs := g.validateSecretScan(); len(errs) != 0 {
		t.Fatal(errs)
	}
	globs, hashes := g.SecretScanIgnore()
	if len(globs) != 2 || len(hashes) != 1 {
		t.Fatal(globs, hashes)
	}
	g.SecretScan = &SecretScan{Mode: "loud", Ignore: []string{"/etc/x", "../a", "a'b", "a[b]"}}
	if errs := g.validateSecretScan(); len(errs) != 5 {
		t.Fatal(errs)
	}
}

func TestSecretScanPolicy(t *testing.T) {
	p := Policy{Name: "scan", SecretScan: "block"}
	if err := p.Validate(nil); err != nil {
		t.Fatal(err)
	}
	if err := (&Policy{Name: "x", SecretScan: "maybe"}).Validate(nil); err == nil {
		t.Fatal("invalid mode accepted")
	}
	a := &App{Source: &GitSource{Repo: "https://example.com/r.git"}}
	if v := p.CheckApp(a); len(v) != 1 || !strings.Contains(v[0], "is warn, at least block") {
		t.Fatal(v)
	}
	a.Source.SecretScan = &SecretScan{Mode: "block"}
	if v := p.CheckApp(a); len(v) != 0 {
		t.Fatal(v)
	}
	p.SecretScan = "warn"
	a.Source.SecretScan.Mode = "off"
	if v := p.CheckApp(a); len(v) != 1 {
		t.Fatal(v)
	}
	if v := p.CheckApp(&App{Image: "nginx:1"}); len(v) != 0 {
		t.Fatal("image apps are not scanned", v)
	}
}

func TestSecRepoScan(t *testing.T) {
	for _, c := range []struct {
		f    SecretScanFacts
		want string
	}{
		{SecretScanFacts{Mode: "off"}, SecWarn},
		{SecretScanFacts{Mode: "warn"}, SecWarn},
		{SecretScanFacts{Mode: "warn", Build: "b", Status: "findings", Findings: 2, Where: []string{"a:1 (jwt)"}}, SecFail},
		{SecretScanFacts{Mode: "block", Build: "b", Status: "clean"}, SecPass},
		{SecretScanFacts{Mode: "warn", Build: "b", Status: "none"}, SecWarn},
	} {
		if got := secRepoScan(&c.f); got.Status != c.want {
			t.Errorf("%+v: %s", c.f, got.Status)
		}
	}
}
