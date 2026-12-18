package app

import (
	"strings"
	"testing"
)

func TestStaticSite(t *testing.T) {
	site := func(s *StaticSite, cmd ...string) *App {
		a := &App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Source: &GitSource{Repo: "https://github.com/acme/site", Static: s},
			Services: []Service{{Name: "web", Port: 8080, Count: 1, Command: cmd}}}
		a.Defaults()
		return a
	}
	a := site(&StaticSite{Dir: "dist/", Command: " npm run build ", Redirects: []StaticRedirect{{From: "/old", To: "/new"}}})
	if g := a.Source; g.Builder != BuilderStatic || g.Static.Dir != "dist" || g.Static.Image != DefaultStaticImage || g.Static.Command != "npm run build" || g.Static.Redirects[0].Code != 301 {
		t.Fatalf("defaults: %+v %+v", g, g.Static)
	}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []*StaticSite{
		{Dir: "../up"}, {Dir: "a/../b"}, {Command: "x\nFLOTILA\ny"}, {Image: "Bad Image"},
		{Redirects: []StaticRedirect{{From: "old", To: "/new"}}},
		{Redirects: []StaticRedirect{{From: "/a b", To: "/new"}}},
		{Redirects: []StaticRedirect{{From: "/old", To: "javascript:x"}}},
		{Redirects: []StaticRedirect{{From: "/old", To: "/new {x}"}}},
		{Redirects: []StaticRedirect{{From: "/old", To: "/new", Code: 200}}},
	} {
		if err := site(bad).Validate(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if err := site(&StaticSite{}, "caddy", "run").Validate(); err == nil || !strings.Contains(err.Error(), "no command") {
		t.Errorf("a command: %v", err)
	}
	// Another builder drops the static settings; builder static alone gets them.
	b := &App{Source: &GitSource{Repo: "https://x/y", Builder: BuilderDockerfile, Static: &StaticSite{SPA: true}}}
	b.Defaults()
	if b.Source.Static != nil {
		t.Errorf("dockerfile builder kept static: %+v", b.Source.Static)
	}
	c := &App{Source: &GitSource{Repo: "https://x/y", Builder: BuilderStatic}}
	c.Defaults()
	if c.Source.Static == nil {
		t.Error("builder static without settings")
	}
}
