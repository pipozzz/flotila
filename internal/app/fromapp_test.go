package app

import (
	"strings"
	"testing"
)

func TestFromAppValidate(t *testing.T) {
	for _, c := range []struct {
		src GitSource
		err string
	}{
		{GitSource{FromApp: "shop--staging--web"}, ""},
		{GitSource{FromApp: "shop--prod--api"}, ""},
		{GitSource{FromApp: "shop--prod--worker"}, "not the app itself"},
		{GitSource{FromApp: "other--prod--web"}, "an app of project shop"},
		{GitSource{FromApp: "web"}, "the ID of an app"},
		{GitSource{FromApp: "shop--prod--Web"}, "the ID of an app"},
		{GitSource{FromApp: "shop--staging--web", Repo: "https://github.com/acme/web"}, "no other source settings"},
		{GitSource{FromApp: "shop--staging--web", Upload: true}, "no other source settings"},
		{GitSource{FromApp: "shop--staging--web", WatchPaths: []string{"a/**"}}, "no other source settings"},
	} {
		a := &App{ID: "shop--prod--worker", Project: "shop", Environment: "prod", Name: "worker", Source: &c.src,
			Services: []Service{{Name: "worker", Command: []string{"bin/worker"}}}}
		a.Defaults()
		err := a.Validate()
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%+v: %v, want %q", c.src, err, c.err)
		}
	}
	// Defaults leave a follower's source alone (no ref, builder or
	// Dockerfile of its own).
	a := &App{Source: &GitSource{FromApp: "shop--staging--web"}}
	a.Defaults()
	if a.Source.Ref != "" || a.Source.Builder != "" || a.Source.Dockerfile != "" {
		t.Fatalf("defaults: %+v", a.Source)
	}
	if a.FollowsApp() != "shop--staging--web" || a.Builds() {
		t.Fatal("follower")
	}
	if g := (&App{Source: &GitSource{Repo: "https://x.example/r"}}); g.FollowsApp() != "" || !g.Builds() {
		t.Fatal("git app")
	}
	if (&App{Image: "nginx"}).Builds() || (*App)(nil).FollowsApp() != "" {
		t.Fatal("image app")
	}
}
