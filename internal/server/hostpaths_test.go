package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
)

// A host path backup is set or changed only by a global admin: a deployer
// or a project's admin cannot bind-mount a node's path into a job.
func TestHostPathBackupAllowed(t *testing.T) {
	vol := func(src string) *app.App {
		return &app.App{ID: "p--e--a", Backup: &app.Backup{Kind: "volume", Schedule: "@daily", Source: src}}
	}
	admin := identity{Name: "a", Role: auth.Admin, base: auth.Admin, baseAll: true}
	deployer := identity{Name: "d", Role: auth.Deployer, base: auth.Deployer, baseAll: true}
	projAdmin := identity{Name: "pa", Role: auth.Viewer, base: auth.Viewer, baseAll: true, ProjectRoles: map[string]auth.Role{"p": auth.Admin}}
	tokenAdmin := identity{Name: "t", Role: auth.Admin, base: auth.Admin, baseAll: false, baseIn: []string{"p"}, tokenLimited: true}
	other := &app.App{ID: "p--e--a", Backup: &app.Backup{Kind: "postgres", Schedule: "@daily", Source: "postgres://x"}}
	for _, c := range []struct {
		name   string
		id     identity
		a, old *app.App
		ok     bool
	}{
		{"admin sets", admin, vol("/srv/data"), nil, true},
		{"deployer sets", deployer, vol("/etc"), nil, false},
		{"project admin sets", projAdmin, vol("/srv/data"), nil, false},
		{"project-limited admin token", tokenAdmin, vol("/srv/data"), nil, false},
		{"deployer changes the path", deployer, vol("/root"), vol("/srv/data"), false},
		{"deployer switches kind", deployer, vol("/srv/data"), other, false},
		{"deployer keeps it", deployer, vol("/srv/data"), vol("/srv/data"), true},
		{"other kinds", deployer, other, nil, true},
		{"no backup", deployer, &app.App{}, vol("/srv/data"), true},
	} {
		if err := hostPathBackupAllowed(c.id, c.a, c.old); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	bad := vol("/srv/../etc")
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "clean host path") {
		t.Errorf("a path with ..: %v", err)
	}
	if err := vol("/srv/data").Validate(); err != nil && strings.Contains(err.Error(), "clean host path") {
		t.Errorf("a clean path: %v", err)
	}
}
