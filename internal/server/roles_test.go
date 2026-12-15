package server

import (
	"slices"
	"testing"

	"github.com/pipozzz/flotila/internal/auth"
)

func TestIdentityRoles(t *testing.T) {
	// A viewer everywhere with a deployer binding in shop.
	v := identity{base: auth.Viewer, baseAll: true, ProjectRoles: map[string]auth.Role{"shop": auth.Deployer}}
	if v.roleIn("shop") != auth.Deployer || v.roleIn("blog") != auth.Viewer || v.global() != auth.Viewer {
		t.Fatalf("viewer+binding: %s %s %s", v.roleIn("shop"), v.roleIn("blog"), v.global())
	}
	v.need = auth.Deployer
	if !v.sees("shop") || v.sees("blog") {
		t.Fatal("deploy route: shop yes, blog no")
	}
	if got := v.projectsAllowing(auth.Deployer); !slices.Equal(got, []string{"shop"}) {
		t.Fatalf("projectsAllowing: %v", got)
	}

	// A deployer limited to shop, with a viewer binding in blog: blog is
	// visible but not deployable.
	d := identity{base: auth.Deployer, baseIn: []string{"shop"}, Projects: []string{"blog", "shop"},
		ProjectRoles: map[string]auth.Role{"blog": auth.Viewer}}
	if !d.sees("blog") || d.sees("other") {
		t.Fatal("reads: blog yes, other no")
	}
	d.need = auth.Deployer
	if d.sees("blog") || !d.sees("shop") {
		t.Fatal("deploys: shop yes, blog no")
	}
	if got := d.projectsAllowing(auth.Deployer); !slices.Equal(got, []string{"shop"}) {
		t.Fatalf("projectsAllowing: %v", got)
	}

	// Nothing allowed: a sentinel, never "all".
	n := identity{base: auth.Viewer, baseAll: true}
	if got := n.projectsAllowing(auth.Deployer); !slices.Equal(got, []string{noProjects}) {
		t.Fatalf("none: %v", got)
	}
	// A global deployer: all.
	g := identity{base: auth.Deployer, baseAll: true}
	if got := g.projectsAllowing(auth.Deployer); got != nil {
		t.Fatalf("all: %v", got)
	}
	// A token limited to projects is a viewer outside them.
	tl := identity{base: auth.Admin, baseIn: []string{"shop"}, tokenLimited: true}
	if tl.global() != auth.Viewer || tl.roleIn("shop") != auth.Admin || tl.roleIn("blog") != "" {
		t.Fatal("limited token")
	}
	// Workers: deployer in their projects.
	w := worker("watch:x", "watch", []string{"shop"})
	if !w.sees("shop") || w.sees("blog") || !worker("webhook:a", "webhook", nil).sees("blog") {
		t.Fatal("workers")
	}
}

func TestIdentityBest(t *testing.T) {
	v := identity{base: auth.Viewer, baseAll: true, ProjectRoles: map[string]auth.Role{"shop": auth.Deployer}}
	if v.best() != auth.Deployer {
		t.Fatalf("best: %s", v.best())
	}
	v.need = auth.Deployer
	if v.everywhere() {
		t.Fatal("a viewer with one binding is not a deployer everywhere")
	}
	v.need = auth.Viewer
	if !v.everywhere() {
		t.Fatal("reads: everywhere")
	}
	tl := identity{base: auth.Admin, baseIn: []string{"shop"}, tokenLimited: true, need: auth.Viewer}
	if tl.everywhere() || tl.best() != auth.Admin {
		t.Fatal("limited token")
	}
}
