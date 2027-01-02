package server

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/render"
)

// mixedNodes: an ARM machine and two x86 ones, and a pool of ARM nodes.
func mixedNodes() map[string]nodeArch {
	return map[string]nodeArch{
		"a": {"default", "arm64", true}, "b": {"default", "amd64", true}, "c": {"default", "amd64", true},
		"d": {"arm", "arm64", true}, "e": {"s390", "s390x", true},
	}
}

func TestBuildArchs(t *testing.T) {
	web := app.Service{Name: "web"}
	in := func(pool string) app.Service {
		return app.Service{Name: "web", Placement: &app.Placement{Pool: pool}}
	}
	for name, c := range map[string]struct {
		services []app.Service
		volumes  map[string]string
		must     string
		prefer   string
		err      string
	}{
		"anywhere":        {services: []app.Service{web}, must: "amd64 arm64", prefer: "amd64"},
		"volume on arm":   {services: []app.Service{web}, volumes: map[string]string{"web": "a"}, must: "arm64"},
		"arm pool":        {services: []app.Service{in("arm")}, must: "arm64"},
		"pool of nobody":  {services: []app.Service{in("new")}, must: "amd64 arm64", prefer: "amd64"},
		"no build node":   {services: []app.Service{in("s390")}, err: "set source.platforms to linux/s390x"},
		"volumes on both": {services: []app.Service{web, {Name: "db"}}, volumes: map[string]string{"web": "a", "db": "b"}, err: "different architectures"},
	} {
		must, prefer, err := buildArchs(&app.App{Services: c.services}, mixedNodes(), c.volumes, app.DefaultPool)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err != nil || strings.Join(must, " ") != c.must || prefer != c.prefer {
			t.Errorf("%s: %v %q %v", name, must, prefer, err)
		}
	}
	// A tie, and nodes that take no work, do not count.
	nodes := map[string]nodeArch{"a": {"default", "arm64", true}, "b": {"default", "amd64", false}}
	if must, prefer, err := buildArchs(&app.App{Services: []app.Service{web}}, nodes, nil, app.DefaultPool); err != nil || must != nil || prefer != "arm64" {
		t.Errorf("x86 node drained: %v %q %v", must, prefer, err)
	}
}

func TestSetImageArchs(t *testing.T) {
	s := &Server{build: render.BuildOpts{Registry: "reg:5000"}}
	arm := &registry.ImageConfig{Platforms: []string{"linux/arm64/v8"}}
	s.seedInspect("reg:5000/web:1", arm)
	s.seedInspect("armonly:1", arm)
	s.seedInspect("nginx:1", &registry.ImageConfig{Platforms: []string{"linux/amd64", "linux/arm64/v8", "linux/386", "windows/amd64"}})
	set := func(nodes map[string]nodeArch) {
		s.archs.pools, s.archs.nodes, s.archs.at = map[string]map[string]bool{}, nodes, time.Now()
	}
	get := func(a app.App) string {
		a.ImageArchs = []string{"stale"}
		s.setImageArchs(&a)
		return strings.Join(a.Archs(), " ")
	}
	one := map[string]nodeArch{"a": {"default", "arm64", true}}
	two := map[string]nodeArch{"a": {"default", "arm64", true}, "b": {"default", "amd64", true}}
	set(one)
	if g := get(app.App{Image: "reg:5000/web:1"}); g != "arm64" {
		t.Errorf("built, one architecture: %q", g)
	}
	if g := get(app.App{Image: "armonly:1"}); g != "" {
		t.Errorf("other image, one architecture: %q", g)
	}
	set(two)
	if g := get(app.App{Image: "armonly:1"}); g != "arm64" {
		t.Errorf("arm only image: %q", g)
	}
	if g := get(app.App{Image: "nginx:1"}); g != "" {
		t.Errorf("image for both: %q", g)
	}
	src := &app.GitSource{Repo: "https://github.com/acme/web", Platforms: []string{"linux/amd64"}}
	if g := get(app.App{Image: "reg:5000/web:1", Source: src}); g != "amd64" {
		t.Errorf("source.platforms: %q", g)
	}
	if g := app.ArchsOf([]string{"linux/arm/v7", "linux/arm/v6", "unknown/unknown", "linux"}); !slices.Equal(g, []string{"arm"}) {
		t.Errorf("ArchsOf: %v", g)
	}
}
