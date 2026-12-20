package app

import (
	"strings"
	"testing"
)

func dependsApp(deps map[string][]Dependency) *App {
	a := &App{ID: "shop--prod--api", Project: "shop", Environment: "prod", Name: "api", Image: "nginx",
		Databases: []DBLink{{DB: "shop--prod--pg", Env: "DATABASE_URL", Kind: "postgres"}}}
	for _, n := range []string{"web", "admin", "worker", "mailer"} {
		sv := Service{Name: n, Port: 8080, Count: 1, Health: "/", CPU: 100, MemoryMB: 64, DependsOn: deps[n]}
		if n == "worker" || n == "mailer" {
			sv.Port, sv.Health = 0, ""
		}
		a.Services = append(a.Services, sv)
	}
	return a
}

func TestDependsValidate(t *testing.T) {
	for name, tc := range map[string]struct {
		deps map[string][]Dependency
		err  string
	}{
		"ok": {deps: map[string][]Dependency{
			"worker": {{Service: "web"}, {Database: "pg", Condition: "started"}},
			"web":    {{Database: "pg", Condition: "healthy"}},
			"admin":  {{Service: "web", Condition: "started"}},
		}},
		"none":      {},
		"self":      {deps: map[string][]Dependency{"web": {{Service: "web"}}}, err: "cannot wait for itself"},
		"unknown":   {deps: map[string][]Dependency{"worker": {{Service: "api"}}}, err: `no service "api"`},
		"worker":    {deps: map[string][]Dependency{"web": {{Service: "mailer"}}}, err: "has no port"},
		"db":        {deps: map[string][]Dependency{"web": {{Database: "redis"}}}, err: `database "redis" is not linked`},
		"db id":     {deps: map[string][]Dependency{"web": {{Database: "shop--prod--pg"}}}, err: "is not linked"},
		"both":      {deps: map[string][]Dependency{"web": {{Service: "admin", Database: "pg"}}}, err: "one service or one database"},
		"empty":     {deps: map[string][]Dependency{"web": {{}}}, err: "one service or one database"},
		"condition": {deps: map[string][]Dependency{"web": {{Database: "pg", Condition: "ready"}}}, err: "healthy or started"},
		"twice":     {deps: map[string][]Dependency{"worker": {{Service: "web"}, {Service: "web", Condition: "started"}}}, err: "service web twice"},
		"cycle": {deps: map[string][]Dependency{"web": {{Service: "admin"}}, "admin": {{Service: "web"}}},
			err: "cycle: web -> admin -> web"},
	} {
		err := dependsApp(tc.deps).Validate()
		switch {
		case tc.err == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("%s: got %v, want %q", name, err, tc.err)
		}
	}
}

func TestDependsLongCycle(t *testing.T) {
	a := dependsApp(nil)
	a.Services = append(a.Services, Service{Name: "api", Port: 80, Count: 1, Health: "/", CPU: 100, MemoryMB: 64})
	a.Services[0].DependsOn = []Dependency{{Service: "admin"}} // web -> admin
	a.Services[1].DependsOn = []Dependency{{Service: "api"}}   // admin -> api
	a.Services[4].DependsOn = []Dependency{{Service: "web"}}   // api -> web
	if c := strings.Join(a.dependCycle(), " "); c != "web admin api web" {
		t.Fatalf("cycle %q", c)
	}
	a.Services[4].DependsOn = nil
	if c := a.dependCycle(); c != nil {
		t.Fatalf("no cycle, got %v", c)
	}
}

func TestRenameDependency(t *testing.T) {
	a := dependsApp(map[string][]Dependency{"worker": {{Database: "pg"}, {Service: "web"}}})
	if !a.RenameDependency("pg", "pg-restored") || a.Services[2].DependsOn[0].Database != "pg-restored" || a.Services[2].DependsOn[1].Service != "web" {
		t.Fatalf("%+v", a.Services[2].DependsOn)
	}
	if a.RenameDependency("pg", "x") {
		t.Fatal("nothing to rename")
	}
	if DBName("shop--prod--pg") != "pg" || DBName("legacy") != "legacy" {
		t.Fatal("DBName")
	}
}
