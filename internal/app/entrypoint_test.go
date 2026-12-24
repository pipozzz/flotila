package app

import (
	"strings"
	"testing"
)

func TestEntrypointValidate(t *testing.T) {
	for _, c := range []struct {
		name string
		ep   []string
		want string
	}{
		{"image's", nil, ""},
		{"sh", []string{"sh", "-c"}, ""},
		{"empty list", []string{}, "1 to 32 items"},
		{"empty program", []string{"", "x"}, "first item"},
		{"too many", make([]string, 33), "1 to 32 items"},
		{"nul", []string{"sh", "a\x00b"}, "invalid entrypoint"},
		{"long", []string{"sh", strings.Repeat("a", 4097)}, "invalid entrypoint"},
	} {
		a := &App{ID: MakeID("shop", "staging", "api"), Project: "shop", Environment: "staging", Name: "api", Image: "busybox:1.37", Services: []Service{{Name: "web", Count: 1, Entrypoint: c.ep,
			Sidecars: []Sidecar{{Name: "side", Image: "busybox:1.37", Entrypoint: c.ep}}}},
			Cron: []Cron{{Name: "nightly", Schedule: "0 3 * * *", Command: []string{"x"}, Entrypoint: c.ep}}}
		if c.name == "too many" {
			for i := range c.ep {
				c.ep[i] = "x"
			}
		}
		a.Defaults()
		err := a.Validate()
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: no error", c.name)
			continue
		}
		// Service, sidecar and cron entry each report it.
		if n := strings.Count(err.Error(), c.want); n != 3 {
			t.Errorf("%s: %d × %q in %v", c.name, n, c.want, err)
		}
	}

	// A static site runs Caddy.
	a := &App{ID: MakeID("shop", "staging", "site"), Project: "shop", Environment: "staging", Name: "site", Source: &GitSource{Repo: "https://github.com/acme/site.git", Static: &StaticSite{}},
		Services: []Service{{Name: "web", Port: 8080, Count: 1, Entrypoint: []string{"sh"}}}}
	a.Defaults()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "no command or entrypoint") {
		t.Errorf("static: %v", err)
	}

	// One-off jobs take the first service's.
	a = &App{Services: []Service{{Name: "web", Entrypoint: []string{"sh", "-c"}}, {Name: "worker"}}}
	if e := a.BatchEntrypoint(); strings.Join(e, " ") != "sh -c" {
		t.Errorf("batch entrypoint %v", e)
	}
	if e := (&App{}).BatchEntrypoint(); e != nil {
		t.Errorf("no services: %v", e)
	}
}
