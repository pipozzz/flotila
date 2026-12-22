package app

import (
	"slices"
	"strings"
	"testing"
)

func TestPlatformsValidate(t *testing.T) {
	for _, c := range []struct {
		ps  []string
		err string
	}{
		{nil, ""},
		{[]string{"linux/amd64", "linux/arm64"}, ""},
		{[]string{"linux/arm/v7", "linux/arm/v6", "linux/386", "linux/riscv64"}, ""},
		{[]string{"linux/amd64", "linux/arm64", "linux/386", "linux/s390x", "linux/ppc64le"}, "at most 4"},
		{[]string{"windows/amd64"}, "unknown platform"},
		{[]string{"amd64"}, "unknown platform"},
		{[]string{"linux/arm64", "linux/arm64"}, "linux/arm64 twice"},
	} {
		a := &App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Source: &GitSource{Repo: "https://github.com/acme/web", Platforms: c.ps},
			Services: []Service{{Name: "web", Port: 3000}}}
		a.Defaults()
		err := a.Validate()
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%v: %v, want %q", c.ps, err, c.err)
		}
	}
	// A follower takes the platforms of the app it follows.
	f := &App{ID: "shop--prod--worker", Project: "shop", Environment: "prod", Name: "worker",
		Source: &GitSource{FromApp: "shop--prod--web", Platforms: []string{"linux/amd64"}}, Services: []Service{{Name: "worker"}}}
	if err := f.Validate(); err == nil || !strings.Contains(err.Error(), "platforms") {
		t.Errorf("follower: %v", err)
	}
}

func TestArchs(t *testing.T) {
	a := &App{Source: &GitSource{Repo: "https://github.com/acme/web", Platforms: []string{"linux/arm64", "linux/arm/v7", "linux/amd64", "linux/arm/v6"}}}
	if got := a.Archs(); !slices.Equal(got, []string{"amd64", "arm", "arm64"}) {
		t.Fatalf("archs %v", got)
	}
	if (&App{Image: "nginx"}).Archs() != nil || (&App{Source: &GitSource{FromApp: "x--y--z"}}).Archs() != nil {
		t.Fatal("archs without platforms")
	}
	if len(Platforms()) != len(PlatformArch) || !slices.IsSorted(Platforms()) {
		t.Fatal("Platforms")
	}
}
