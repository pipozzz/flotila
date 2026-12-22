package server

import (
	"testing"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestValidLogSearch(t *testing.T) {
	admin := identity{Name: "alice", Role: auth.Admin, base: auth.Admin, baseAll: true, need: auth.Viewer}
	viewer := identity{Name: "vic", Role: auth.Viewer, Projects: []string{"shop"}, base: auth.Viewer, baseIn: []string{"shop"}, need: auth.Viewer}
	deployer := identity{Name: "dee", Role: auth.Deployer, Projects: []string{"shop"}, base: auth.Deployer, baseIn: []string{"shop"}, need: auth.Viewer}
	ci := identity{Name: "ci:shop/deploy", Role: auth.Deployer, Projects: []string{"shop"}, base: auth.Deployer, baseIn: []string{"shop"}, need: auth.Viewer}
	for _, c := range []struct {
		name string
		id   identity
		ls   store.LogSearch
		ok   bool
	}{
		{"own", viewer, store.LogSearch{Name: " errors ", Project: "shop", Level: "error"}, true},
		{"own all projects", viewer, store.LogSearch{Name: "panics", Q: "panic"}, true},
		{"no name", viewer, store.LogSearch{Name: "  "}, false},
		{"long name", viewer, store.LogSearch{Name: string(make([]rune, 61))}, false},
		{"other project", viewer, store.LogSearch{Name: "x", Project: "other"}, false},
		{"platform by viewer", viewer, store.LogSearch{Name: "x", Scope: "platform"}, false},
		{"platform by admin", admin, store.LogSearch{Name: "x", Scope: "platform"}, true},
		{"bad range", viewer, store.LogSearch{Name: "x", Range: "2d"}, false},
		{"bad level", viewer, store.LogSearch{Name: "x", Level: "debug"}, false},
		{"shared by viewer", viewer, store.LogSearch{Name: "x", Shared: true, Project: "shop"}, false},
		{"shared by deployer", deployer, store.LogSearch{Name: "x", Shared: true, Project: "shop", Q: "timeout"}, true},
		{"shared without project", deployer, store.LogSearch{Name: "x", Shared: true}, false},
		{"shared platform", admin, store.LogSearch{Name: "x", Shared: true, Project: "shop", Scope: "all"}, false},
		{"shared elsewhere", deployer, store.LogSearch{Name: "x", Shared: true, Project: "other"}, false},
		{"private without account", ci, store.LogSearch{Name: "x", Project: "shop"}, false},
		{"shared by ci", ci, store.LogSearch{Name: "x", Shared: true, Project: "shop"}, true},
	} {
		ls := c.ls
		err := validLogSearch(c.id, &ls)
		if (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok %v", c.name, err, c.ok)
		}
	}
	ls := store.LogSearch{Name: " errors ", Scope: "apps", Trace: "ABC"}
	validLogSearch(admin, &ls)
	if ls.Name != "errors" || ls.Scope != "" || ls.Trace != "abc" {
		t.Errorf("not normalized: %+v", ls)
	}
}

func TestLogSearchRule(t *testing.T) {
	ls := &store.LogSearch{Name: "x", Project: "shop", Environment: "prod", App: "web", Service: "worker", Level: "warn", Q: "timeout", Range: "15m"}
	r, err := logSearchRule(ls, "shop-timeouts", 0)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != "log_match" || r.Project != "shop" || r.App != "web" || r.Log.Text != "timeout" || r.Log.Level != "warn" ||
		r.Log.Service != "worker" || r.Log.Window != 900 {
		t.Errorf("rule: %+v %+v", r, r.Log)
	}
	if err := validLogMatch(r); err != nil {
		t.Errorf("not a valid log_match: %v", err)
	}
	// The rule counts what the search finds.
	a, _ := logFilter(identity{Role: auth.Admin}, logSearchQuery(ls))
	b, _ := logFilter(identity{Role: auth.Admin}, logMatchQuery(r))
	if a != b {
		t.Errorf("filters differ:\n%s\n%s", a, b)
	}
	if r, _ := logSearchRule(&store.LogSearch{Q: "x", Range: "7d"}, "n", 0); r.Log.Window != 300 {
		t.Errorf("7d window: %d", r.Log.Window)
	}
	if _, err := logSearchRule(&store.LogSearch{Scope: "platform", Q: "x"}, "n", 0); err == nil {
		t.Error("platform search became a rule")
	}
	if _, err := logSearchRule(&store.LogSearch{Trace: "0123456789abcdef0123456789abcdef"}, "n", 0); err == nil {
		t.Error("trace search became a rule")
	}
}
