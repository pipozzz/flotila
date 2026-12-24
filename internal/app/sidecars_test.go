package app

import (
	"strings"
	"testing"
)

func sidecarApp(scs ...Sidecar) App {
	return App{ID: MakeID("shop", "staging", "api"), Name: "api", Project: "shop", Environment: "staging", Image: "x",
		Services: []Service{{Name: "web", Count: -1, Sidecars: scs}}}
}

func TestSidecarValidate(t *testing.T) {
	long := strings.Repeat("a", 30)
	for _, c := range []struct {
		name string
		scs  []Sidecar
		want string
	}{
		{"ok", []Sidecar{{Name: "proxy", Image: "envoyproxy/envoy:v1.31"}, {Name: "migrate", Image: "busybox:1.37", Lifecycle: "init", Command: []string{"sh", "-c", "echo hi"}},
			{Name: "flush", Image: "ghcr.io/org/tool@sha256:abc", Lifecycle: "post_stop", Env: map[string]string{"MODE": "x", "lower_ok": "y"}, InheritEnv: new(true)}}, ""},
		{"main task", []Sidecar{{Name: "app", Image: "x"}}, "reserved"},
		{"waiter", []Sidecar{{Name: "depends-on", Image: "x"}}, "reserved"},
		{"twice", []Sidecar{{Name: "p", Image: "x"}, {Name: "p", Image: "y"}}, "twice"},
		{"name", []Sidecar{{Name: "Proxy", Image: "x"}}, "lowercase"},
		{"long name", []Sidecar{{Name: "abcdefghijklmnopqrstu", Image: "x"}}, "at most 20"},
		{"no image: the app's", []Sidecar{{Name: "p", Lifecycle: "init"}, {Name: "q"}, {Name: "r", Lifecycle: "post_stop"}}, ""},
		{"bad image", []Sidecar{{Name: "p", Image: "two words"}}, "image"},
		{"lifecycle", []Sidecar{{Name: "p", Image: "x", Lifecycle: "poststart"}}, "lifecycle"},
		{"env name", []Sidecar{{Name: "p", Image: "x", Env: map[string]string{"1X": "y"}}}, "invalid env name"},
		{"env value", []Sidecar{{Name: "p", Image: "x", Env: map[string]string{"X": "a\x00b"}}}, "no NUL"},
		{"resources", []Sidecar{{Name: "p", Image: "x", CPU: 5}}, "cpu >= 10"},
		{"too many", []Sidecar{{Name: "a", Image: "x"}, {Name: "b", Image: "x"}, {Name: "c", Image: "x"}, {Name: "d", Image: "x"}, {Name: "e", Image: "x"}, {Name: "f", Image: "x"}}, "at most 5"},
	} {
		a := sidecarApp(c.scs...)
		a.Defaults()
		err := a.Validate()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// The variable path of the sidecar's pull credentials stays within 128.
	a := App{ID: MakeID(long, long, long), Name: long, Project: long, Environment: long, Image: "x",
		Services: []Service{{Name: "web", Count: 1, Sidecars: []Sidecar{{Name: "proxy-sidecar-abcdef", Image: "x"}}}}}
	a.Defaults()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "too long together") {
		t.Errorf("long path: %v", err)
	}
}

func TestSidecarDefaultsAndSize(t *testing.T) {
	a := sidecarApp(Sidecar{Name: "proxy", Image: "x", Lifecycle: "sidecar"}, Sidecar{Name: "migrate", Image: "x", Lifecycle: "init", CPU: 1000, MemoryMB: 64},
		Sidecar{Name: "flush", Image: "x", Lifecycle: "post_stop", CPU: 50, MemoryMB: 1024})
	a.Defaults()
	sv := &a.Services[0]
	if sv.Sidecars[0].Lifecycle != "" || sv.Sidecars[0].CPU != DefaultSidecarCPU || sv.Sidecars[0].MemoryMB != DefaultSidecarMemoryMB {
		t.Fatalf("defaults %+v", sv.Sidecars[0])
	}
	// proxy 100/128 runs with the app (200/256); migrate (1000 MHz) runs
	// before it, flush (1024 MB) after: the larger phase counts.
	if c, m := sv.GroupCPU(), sv.GroupMemoryMB(); c != 100+1000 || m != 128+1024 {
		t.Fatalf("group %d MHz %d MB", c, m)
	}
	u := AppUsage(&a)
	if u.CPU != 2*1100 || u.MemoryMB != 2*1152 {
		t.Fatalf("usage %+v", u)
	}
	if a.TaskService("migrate") != "web" || a.TaskService("app") != "web" || a.TaskService("nope") != "" || a.TaskService("depends-on") != "" {
		t.Fatal("TaskService")
	}
	plain := Service{CPU: 200, MemoryMB: 256}
	if plain.GroupCPU() != 200 || plain.GroupMemoryMB() != 256 {
		t.Fatal("no sidecars")
	}
}

func TestPolicySidecarImages(t *testing.T) {
	a := &App{Image: "ghcr.io/org/api:1", Services: []Service{{Name: "web", Count: 1, CPU: 100, MemoryMB: 64,
		Sidecars: []Sidecar{{Name: "proxy", Image: "docker.io/envoy:latest"}}}}}
	p := &Policy{Registries: []string{"ghcr.io/"}, NoLatest: true}
	out := strings.Join(p.CheckApp(a), "\n")
	if !strings.Contains(out, "service web: sidecar proxy: image docker.io/envoy:latest is not from ghcr.io/") ||
		!strings.Contains(out, "sidecar proxy: image docker.io/envoy:latest: give a version tag") || strings.Contains(out, "api:1") {
		t.Fatalf("violations:\n%s", out)
	}
}
