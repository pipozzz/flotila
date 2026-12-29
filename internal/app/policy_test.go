package app

import (
	"slices"
	"strings"
	"testing"
)

func TestPolicyValidate(t *testing.T) {
	envs := []string{"staging", "production"}
	for _, c := range []struct {
		p    Policy
		want string
	}{
		{Policy{Name: "prod", Environments: []string{"production"}, MinInstances: 2}, ""},
		{Policy{Name: "Bad", NoLatest: true}, "lowercase"},
		{Policy{Name: "x", Mode: "maybe", NoLatest: true}, "deny or warn"},
		{Policy{Name: "x", Environments: []string{"qa"}, NoLatest: true}, `no environment "qa"`},
		{Policy{Name: "x", Registries: []string{"ghcr.io/acme@x"}}, "image prefix"},
		{Policy{Name: "x"}, "no rule"},
	} {
		err := c.p.Validate(envs)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: %v, want %q", c.p, err, c.want)
		}
	}
	if err := ValidatePolicies([]Policy{{Name: "a", Digest: true}, {Name: "a", Digest: true}}, nil); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate: %v", err)
	}
	if err := (&Policy{Name: "a", Environments: []string{"anything"}, Digest: true}).Validate(nil); err != nil {
		t.Fatalf("global list: any environment: %v", err)
	}
}

func TestPolicyCheck(t *testing.T) {
	a := &App{Image: "nginx:latest", Services: []Service{
		{Name: "web", Port: 80, Count: 1, CPU: 2000, MemoryMB: 256, Domains: []string{"x.example.com"}},
		{Name: "worker", Count: 1, CPU: 100, MemoryMB: 128, Volumes: []Volume{{Name: "data", Path: "/data"}}},
	}}
	p := Policy{Name: "prod", Registries: []string{"ghcr.io/acme/"}, NoLatest: true, MinInstances: 2, Verify: true, MaxCPU: 1000, Backups: true}
	got := strings.Join(p.CheckApp(a), "\n")
	for _, want := range []string{"not from ghcr.io/acme/", "not latest", "web: 1 instances, at least 2", "web: set verify", "web: 2000 MHz", "worker: has volumes"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "worker: 1 instances") {
		t.Error("workers have no minimum")
	}
	ok := &App{Image: "ghcr.io/acme/web@sha256:abc", Services: []Service{{Name: "web", Port: 80, Count: 3, Verify: &Verify{Path: "/"}, Domains: []string{"x"}}}}
	if v := (&Policy{Name: "p", Registries: []string{"ghcr.io/acme/"}, NoLatest: true, Digest: true, MinInstances: 2, Verify: true}).CheckApp(ok); len(v) != 0 {
		t.Fatalf("pinned: %v", v)
	}
	git := &App{Image: "registry.internal/p--e--web:20261219", Source: &GitSource{Repo: "https://github.com/acme/web"}}
	if v := p.CheckApp(git); len(v) != 0 {
		t.Fatalf("built images are flotila's: %v", v)
	}
	if v := (&Policy{Name: "d", Digest: true}).CheckApp(&App{Image: "nginx:1.27"}); len(v) != 1 {
		t.Fatalf("digest: %v", v)
	}
	scaled := &App{Image: "x:1", Services: []Service{{Name: "web", Port: 80, Count: 5, Autoscale: &Autoscale{Min: 1, Max: 5}}}}
	if v := (&Policy{Name: "m", MinInstances: 2}).CheckApp(scaled); len(v) != 1 {
		t.Fatalf("autoscaled counts its minimum: %v", v)
	}

	d := &Database{Kind: "postgres", CPU: 500, MemoryMB: 4096}
	if v := (&Policy{Name: "b", Backups: true, MaxMemoryMB: 2048}).CheckDB(d); len(v) != 2 {
		t.Fatalf("db: %v", v)
	}
	rep := &Policy{Name: "r", Replicas: true}
	if err := rep.validate(nil, false); err != nil {
		t.Error(err)
	}
	for _, c := range []struct {
		d    Database
		want int
	}{{Database{Kind: "postgres"}, 1}, {Database{Kind: "mongodb", Replicas: 2}, 0}, {Database{Kind: "redis"}, 0}} {
		if v := rep.CheckDB(&c.d); len(v) != c.want {
			t.Errorf("replicas, %s with %d: %v", c.d.Kind, c.d.Replicas, v)
		}
	}
	if v := (&Policy{Name: "b", Backups: true}).CheckDB(&Database{Kind: "meilisearch"}); len(v) != 0 {
		t.Fatalf("kinds without backups: %v", v)
	}
}

func TestEvaluate(t *testing.T) {
	ps := []Policy{
		{Name: "prod", Environments: []string{"production"}, MinInstances: 2},
		{Name: "tags", Mode: PolicyWarn, NoLatest: true},
	}
	a := &App{Image: "nginx", Services: []Service{{Name: "web", Port: 80, Count: 1}}}
	v := Evaluate(ps, "production", func(p *Policy) []string { return p.CheckApp(a) })
	if len(v.Deny) != 1 || !strings.HasPrefix(v.Deny[0], "prod: ") || len(v.Warn) != 1 || !strings.HasPrefix(v.Warn[0], "tags: ") {
		t.Fatalf("%+v", v)
	}
	if v := Evaluate(ps, "staging", func(p *Policy) []string { return p.CheckApp(a) }); len(v.Deny) != 0 || len(v.Warn) != 1 {
		t.Fatalf("staging: %+v", v)
	}
	if v.Error() == nil || Evaluate(nil, "x", nil).Error() != nil {
		t.Fatal("Error")
	}
}

func TestContainerPolicy(t *testing.T) {
	p := Policy{Name: "hard", Container: &ContainerPolicy{ReadOnly: true, NoNewPrivileges: true, CapDropAll: true}}
	if err := p.Validate(nil); err != nil {
		t.Fatal(err)
	}
	if err := (&Policy{Name: "none", Container: &ContainerPolicy{}}).Validate(nil); err == nil {
		t.Fatal("an empty container rule is no rule")
	}
	yes := true
	a := &App{Name: "web", Image: "x:1", Services: []Service{
		{Name: "web", Container: &Container{ReadOnly: true, CapDrop: []string{"ALL"}, NoNewPrivileges: &yes},
			Sidecars: []Sidecar{{Name: "log", Container: &Container{ReadOnly: true}}}},
		{Name: "worker", Container: &Container{CapDrop: []string{"NET_RAW"}}},
	}}
	got := p.CheckApp(a)
	want := []string{
		"service web: sidecar log: set container.no_new_privileges",
		`service web: sidecar log: set container.cap_drop to ["ALL"]`,
		"service worker: set container.read_only (a read-only root filesystem)",
		"service worker: set container.no_new_privileges",
		`service worker: set container.cap_drop to ["ALL"]`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	ts := NonRootTargets(&App{Image: "x:1", Services: []Service{{Name: "web", Container: &Container{User: "1000"},
		Sidecars: []Sidecar{{Name: "a"}, {Name: "b", Image: "y:1"}}}}})
	if len(ts) != 2 || ts[0].Image != "x:1" || ts[0].Where != "service web: sidecar a: " || ts[1].Image != "y:1" {
		t.Fatalf("%+v", ts)
	}
	for u, root := range map[string]bool{"": true, "root": true, "0": true, "0:0": true, "root:wheel": true, "1000": false, "node": false, "1000:0": false} {
		if RootUser(u) != root {
			t.Fatalf("%q", u)
		}
	}
}
