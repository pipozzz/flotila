package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestFromAppHelpers(t *testing.T) {
	if p := onePort(&app.App{Services: []app.Service{{Name: "web", Port: 3000}, {Name: "worker"}, {Name: "api", Port: 3000}}}); p != 3000 {
		t.Fatalf("one port: %d", p)
	}
	if p := onePort(&app.App{Services: []app.Service{{Name: "web", Port: 3000}, {Name: "api", Port: 8080}}}); p != 0 {
		t.Fatalf("two ports: %d", p)
	}
	if !strings.Contains(followerError("shop--staging--web").Error(), "shop--staging--web") {
		t.Fatal("follower error")
	}
	// Apply creates followers after the apps they follow.
	cs := []change{
		{Kind: "app", ID: "shop--staging--worker", env: "staging", name: "worker", body: map[string]any{"source": map[string]any{"from_app": "shop--staging--web"}}},
		{Kind: "app", ID: "shop--staging--web", env: "staging", name: "web", body: map[string]any{"source": map[string]any{"repo": "https://github.com/acme/web"}}},
	}
	orderApps(cs)
	if cs[0].name != "web" || cs[1].name != "worker" {
		t.Fatalf("followers after their source: %s, %s", cs[0].name, cs[1].name)
	}
}

// TestOrderAppsRefs: apply saves an app after the apps of its environment
// that its values reference (a save refuses a reference to a missing app),
// keeps the file's order otherwise, and does not loop on a cycle.
func TestOrderAppsRefs(t *testing.T) {
	mk := func(env, name string, env2 map[string]any) change {
		return change{Kind: "app", ID: "p--" + env + "--" + name, env: env, name: name, body: map[string]any{"image": "x", "env": env2}}
	}
	names := func(cs []change) string {
		var out []string
		for _, c := range cs {
			out = append(out, c.env+"/"+c.name)
		}
		return strings.Join(out, " ")
	}
	cs := []change{
		mk("prod", "front", map[string]any{"API": "${{back.INTERNAL_URL}}", "EXP": "http://${{exp.HOSTPORT}}/x"}),
		mk("prod", "back", map[string]any{"X": "1"}),
		mk("prod", "exp", map[string]any{"U": "${{back.URL}}"}),
		mk("prod", "other", nil),
		mk("stage", "back", nil),
	}
	orderApps(cs)
	if got := names(cs); got != "prod/back prod/exp prod/front prod/other stage/back" {
		t.Fatalf("order: %s", got)
	}
	// Service addresses in files count too; another environment's app of
	// the same name does not.
	cs = []change{
		{Kind: "app", ID: "p--stage--a", env: "stage", name: "a", body: map[string]any{"services": []any{map[string]any{"files": []any{map[string]any{"content": "url: ${{b.web.HOSTPORT}}"}}}}}},
		mk("prod", "b", nil),
		mk("stage", "b", nil),
	}
	orderApps(cs)
	if got := names(cs); got != "prod/b stage/b stage/a" {
		t.Fatalf("files: %s", got)
	}
	// A cycle keeps the file's order.
	cs = []change{
		mk("prod", "x", map[string]any{"A": "${{y.URL}}"}),
		mk("prod", "y", map[string]any{"A": "${{x.URL}}"}),
	}
	orderApps(cs)
	if got := names(cs); got != "prod/x prod/y" {
		t.Fatalf("cycle: %s", got)
	}
}
