package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestShellEntrypoint(t *testing.T) {
	for _, c := range []struct {
		entry []string
		want  bool
	}{
		{[]string{"/bin/bash", "-c"}, true},
		{[]string{"sh", "-c"}, true},
		{[]string{"/bin/sh", "-c", "exec x"}, false},
		{[]string{"/docker-entrypoint.sh", "-c"}, false},
		{nil, false},
	} {
		if got := isShellEntrypoint(c.entry); got != c.want {
			t.Errorf("%v: %v", c.entry, got)
		}
	}
	two, one, own := []string{"node", "a.js"}, []string{"npm run a"}, []string{"/bin/tini", "--"}
	svc := func(sv app.Service) *app.App { return &app.App{Services: []app.Service{sv}} }
	for name, c := range map[string]struct {
		app   *app.App
		extra [][]string
		want  bool
	}{
		"no command":        {svc(app.Service{}), nil, false},
		"one string":        {svc(app.Service{Command: one}), nil, false},
		"service":           {svc(app.Service{Command: two}), nil, true},
		"own entrypoint":    {svc(app.Service{Command: two, Entrypoint: own}), nil, false},
		"release":           {&app.App{Release: two, Services: []app.Service{{}}}, nil, true},
		"release own entry": {&app.App{Release: two, Services: []app.Service{{Entrypoint: own}}}, nil, false},
		"run":               {svc(app.Service{}), [][]string{two}, true},
		"init task":         {svc(app.Service{Sidecars: []app.Sidecar{{Command: two}}}), nil, true},
		"sidecar's image":   {svc(app.Service{Sidecars: []app.Sidecar{{Command: two, Image: "redis"}}}), nil, false},
	} {
		if got := needsShellEntrypoint(c.app, c.extra); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
