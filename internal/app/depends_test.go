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
		"none":          {},
		"self":          {deps: map[string][]Dependency{"web": {{Service: "web"}}}, err: "cannot wait for itself"},
		"unknown":       {deps: map[string][]Dependency{"worker": {{Service: "api"}}}, err: `no service "api"`},
		"worker":        {deps: map[string][]Dependency{"web": {{Service: "mailer"}}}, err: "has no port"},
		"db":            {deps: map[string][]Dependency{"web": {{Database: "redis"}}}, err: `database "redis" is not linked`},
		"db id":         {deps: map[string][]Dependency{"web": {{Database: "shop--prod--pg"}}}, err: "is not linked"},
		"both":          {deps: map[string][]Dependency{"web": {{Service: "admin", Database: "pg"}}}, err: "one service, one app or one database"},
		"empty":         {deps: map[string][]Dependency{"web": {{}}}, err: "one service, one app or one database"},
		"condition":     {deps: map[string][]Dependency{"web": {{Database: "pg", Condition: "ready"}}}, err: "healthy or started"},
		"twice":         {deps: map[string][]Dependency{"worker": {{Service: "web"}, {Service: "web", Condition: "started"}}}, err: "service web twice"},
		"other app":     {deps: map[string][]Dependency{"web": {{App: "auth"}, {App: "auth", Service: "grpc", Condition: "started"}}}},
		"other app svc": {deps: map[string][]Dependency{"worker": {{App: "auth", Service: "web"}, {Service: "web"}}}},
		"app and db":    {deps: map[string][]Dependency{"web": {{App: "auth", Database: "pg"}}}, err: "one service, one app or one database"},
		"app name":      {deps: map[string][]Dependency{"web": {{App: "Auth"}}}, err: "not a valid app name"},
		"app self":      {deps: map[string][]Dependency{"web": {{App: "api"}}}, err: "is this app"},
		"app twice":     {deps: map[string][]Dependency{"web": {{App: "auth"}, {App: "auth"}}}, err: "app auth twice"},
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

func TestDependsOtherApp(t *testing.T) {
	a := dependsApp(map[string][]Dependency{"web": {{Service: "auth.grpc"}, {Service: "admin"}}})
	a.Normalize()
	d := a.Services[0].DependsOn
	if d[0].App != "auth" || d[0].Service != "grpc" || d[0].Target() != "auth.grpc" || d[1].App != "" {
		t.Fatalf("normalized %+v", d)
	}
	if d[0].String() != "service grpc of app auth" || (Dependency{App: "auth"}).String() != "app auth" {
		t.Errorf("String %q", d[0].String())
	}
	if got := a.AppDependencies(); len(got) != 1 || got[0].App != "auth" {
		t.Errorf("AppDependencies %+v", got)
	}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	// Another app's services are no part of the app's own cycle check.
	a.Services[1].DependsOn = []Dependency{{App: "web"}}
	if c := a.dependCycle(); c != nil {
		t.Errorf("cycle %v", c)
	}
	dropped := a.DropDependencies(func(d Dependency) bool { return d.App != "" })
	if len(dropped) != 2 || dropped[0] != "service web: depends_on service grpc of app auth" || a.Services[1].DependsOn != nil {
		t.Errorf("dropped %v %+v", dropped, a.Services[1].DependsOn)
	}
}

func TestStartDependenciesWaitApps(t *testing.T) {
	a := dependsApp(map[string][]Dependency{"web": {{App: "auth", Consul: "shop--prod--auth-web"}}})
	a.WaitApps = []Dependency{{App: "auth", Service: "web", Consul: "shop--prod--auth-web"}, {App: "cdn", Service: "web", Consul: "shop--prod--cdn-web"}}
	ref := func(c string) *AddrEnv {
		return &AddrEnv{Segments: []string{"", ""}, Refs: []AddrRef{{Service: c, Part: "hostport"}}}
	}
	a.Resolved = &ResolvedEnv{
		Addrs:    map[string]*AddrEnv{"AUTH": ref("shop--prod--auth-web")},
		Services: map[string]*ServiceResolvedEnv{"admin": {Addrs: map[string]*AddrEnv{"CDN": ref("shop--prod--cdn-web")}}},
	}
	a.FilesResolved = &ResolvedFiles{Services: map[string][]ResolvedFile{"worker": {{DBs: []FileDBRef{{Addr: &AddrRef{Service: "shop--prod--cdn-web"}}}}}}}
	names := func(sv string) string {
		var out []string
		for _, d := range a.StartDependencies(a.Service(sv)) {
			out = append(out, d.Target())
		}
		return strings.Join(out, " ")
	}
	// web lists auth itself; admin references cdn only (its own env);
	// worker's file references cdn; mailer references auth (the app's env).
	for sv, want := range map[string]string{"web": "auth", "admin": "cdn.web", "worker": "auth.web cdn.web", "mailer": "auth.web"} {
		if got := names(sv); got != want {
			t.Errorf("%s: %q, want %q", sv, got, want)
		}
	}
}
