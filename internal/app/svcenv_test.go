package app

import (
	"reflect"
	"strings"
	"testing"
)

func TestFlatEnv(t *testing.T) {
	env := map[string]string{"A": "1"}
	svcs := map[string]map[string]string{"worker": {"QUEUE": "high"}, "web": {"A": "2"}}
	flat := FlatEnv(env, svcs)
	if want := map[string]string{"A": "1", "worker:QUEUE": "high", "web:A": "2"}; !reflect.DeepEqual(flat, want) {
		t.Fatalf("flat %v", flat)
	}
	e, s := SplitFlatEnv(flat)
	if !reflect.DeepEqual(e, env) || !reflect.DeepEqual(s, svcs) {
		t.Fatalf("split %v %v", e, s)
	}
	if svc, k := SplitServiceEnvKey("A"); svc != "" || k != "A" {
		t.Fatalf("app key: %q %q", svc, k)
	}
}

func TestServiceEnvValidate(t *testing.T) {
	a := &App{ID: "p--e--x", Name: "x", Project: "p", Environment: "e", Image: "x:1",
		Services: []Service{{Name: "worker", Count: 1, Env: map[string]string{"QUEUE": "high"}}}}
	a.Defaults()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	if !a.HasServiceEnv() || !a.DerivedEnv() {
		t.Fatal("service env is derived env")
	}
	a.Services[0].Env["bad-name"] = "x"
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "bad-name") {
		t.Fatalf("bad name: %v", err)
	}
	delete(a.Services[0].Env, "bad-name")
	a.Databases = []DBLink{{DB: "p--e--db", Kind: "postgres", Env: "QUEUE"}}
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "both set and linked") {
		t.Fatalf("linked: %v", err)
	}
	a.Databases = nil
	a.Services[0].Env = map[string]string{"X": "${{secret:vault:kv/x#y}}"}
	if !a.HasSecretRefs() {
		t.Fatal("secret ref in a service's env")
	}
	a.Services[0].Env = map[string]string{"X": "${{api.URL}}"}
	if !a.HasEnvRefs() {
		t.Fatal("app ref in a service's env")
	}
}

func TestServiceLinks(t *testing.T) {
	a := &App{Databases: []DBLink{{DB: "p--e--main", Env: "DATABASE_URL"}}}
	if l := a.ServiceLinks("web"); len(l) != 1 {
		t.Fatalf("unresolved: %v", l)
	}
	a.Resolved = &ResolvedEnv{Env: map[string]string{"A": "1"}, Links: []DBLink{{DB: "p--e--cache", Env: "REDIS_URL"}},
		Services: map[string]*ServiceResolvedEnv{"worker": {Env: map[string]string{"A": "1", "Q": "x"}, Links: []DBLink{{DB: "p--e--jobs", Env: "JOBS_URL"}}}}}
	if l := a.ServiceLinks("web"); len(l) != 2 || l[1].DB != "p--e--cache" {
		t.Fatalf("web: %v", l)
	}
	if l := a.ServiceLinks("worker"); len(l) != 2 || l[1].DB != "p--e--jobs" {
		t.Fatalf("worker: %v", l)
	}
	if l := a.AllLinks(); len(l) != 3 {
		t.Fatalf("all: %v", l)
	}
	if env, _ := a.Resolved.ForService("worker"); env["Q"] != "x" {
		t.Fatalf("worker env %v", env)
	}
	d1 := *a.Resolved
	d1.SetDigest()
	d2 := d1
	d2.Services = map[string]*ServiceResolvedEnv{"worker": {Env: map[string]string{"A": "1", "Q": "y"}}}
	d2.SetDigest()
	if d1.Digest == d2.Digest {
		t.Fatal("digest ignores a service's env")
	}
}

func TestRepoFileRefusesServiceEnv(t *testing.T) {
	a := &App{ID: "p--e--x", Name: "x", Project: "p", Environment: "e", Image: "x:1",
		Services: []Service{{Name: "web", Port: 80, Count: 1}}}
	if _, _, err := ApplyRepoConfig(a, []byte("services:\n  - name: web\n    env:\n      A: b\n")); err == nil || !strings.Contains(err.Error(), "env") {
		t.Fatalf("service env from the repository: %v", err)
	}
}
