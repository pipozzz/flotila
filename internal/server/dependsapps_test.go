package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// dependsNomad: app records, jobs and their allocations.
type dependsNomad struct {
	vars   map[string]*api.Variable
	jobs   map[string]*api.Job
	allocs map[string][]*api.AllocationListStub
}

func newDependsServer(t *testing.T) (*Server, *dependsNomad) {
	t.Helper()
	n := &dependsNomad{vars: map[string]*api.Variable{}, jobs: map[string]*api.Job{}, allocs: map[string][]*api.AllocationListStub{}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/v1/var/"):
			v, ok := n.vars[strings.TrimPrefix(p, "/v1/var/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(v)
		case strings.HasPrefix(p, "/v1/job/") && strings.HasSuffix(p, "/allocations"):
			al := n.allocs[strings.TrimSuffix(strings.TrimPrefix(p, "/v1/job/"), "/allocations")]
			if al == nil {
				al = []*api.AllocationListStub{}
			}
			json.NewEncoder(w).Encode(al)
		case strings.HasPrefix(p, "/v1/job/"):
			j, ok := n.jobs[strings.TrimPrefix(p, "/v1/job/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(j)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &Server{nomad: c, store: store.New(c), token: "root-token"}, n
}

func (n *dependsNomad) app(a *app.App) {
	b, _ := json.Marshal(a)
	n.vars["flotila/apps/"+a.ID] = &api.Variable{Path: "flotila/apps/" + a.ID, Items: api.VariableItems{"spec": string(b)}}
}

func depApp(name string, svcs ...app.Service) *app.App {
	return &app.App{ID: app.MakeID("shop", "prod", name), Name: name, Project: "shop", Environment: "prod", Image: "nginx", Services: svcs}
}

func TestCheckAppDepends(t *testing.T) {
	s, n := newDependsServer(t)
	n.app(depApp("api", app.Service{Name: "web", Port: 8080}, app.Service{Name: "worker"},
		app.Service{Name: "grpc", Port: 9000, DependsOn: []app.Dependency{{App: "front"}}}))
	n.app(depApp("jobs", app.Service{Name: "worker"}))
	// mail -> queue -> (none): a chain, no cycle.
	n.app(depApp("queue", app.Service{Name: "web", Port: 80}))
	n.app(depApp("mail", app.Service{Name: "web", Port: 80, DependsOn: []app.Dependency{{App: "queue"}}}))
	// x -> y -> x already stored (before this check): not front's to fix.
	n.app(depApp("x", app.Service{Name: "web", Port: 80, DependsOn: []app.Dependency{{App: "y"}}}))
	n.app(depApp("y", app.Service{Name: "web", Port: 80, DependsOn: []app.Dependency{{App: "x"}}}))

	for name, c := range map[string]struct {
		deps []app.Dependency
		err  string
	}{
		"first port":   {deps: []app.Dependency{{App: "api"}}},
		"named":        {deps: []app.Dependency{{App: "mail", Service: "web", Condition: "started"}}},
		"chain":        {deps: []app.Dependency{{App: "mail"}, {App: "x"}}},
		"missing":      {deps: []app.Dependency{{App: "nope"}}, err: `no app "nope" in shop/prod`},
		"no service":   {deps: []app.Dependency{{App: "api", Service: "admin"}}, err: `app "api" has no service "admin"`},
		"no port":      {deps: []app.Dependency{{App: "api", Service: "worker"}}, err: "service worker of app \"api\" has no port"},
		"no port app":  {deps: []app.Dependency{{App: "jobs"}}, err: `app "jobs" has no service with a port`},
		"cycle":        {deps: []app.Dependency{{App: "api", Service: "grpc"}}, err: "cycle across apps: front.web -> api.grpc -> front.web"},
		"cycle at web": {deps: []app.Dependency{{App: "api"}}, err: ""}, // api.web waits for nothing
	} {
		a := depApp("front", app.Service{Name: "web", Port: 3000, DependsOn: c.deps})
		err := s.checkAppDepends(a)
		switch {
		case c.err == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: got %v, want %q", name, err, c.err)
		}
	}

	// A cycle through the app's own services and another app.
	a := depApp("front", app.Service{Name: "web", Port: 3000, DependsOn: []app.Dependency{{Service: "admin"}}},
		app.Service{Name: "admin", Port: 3001, DependsOn: []app.Dependency{{App: "api", Service: "grpc"}}})
	if err := s.checkAppDepends(a); err == nil || !strings.Contains(err.Error(), "front.web -> front.admin -> api.grpc -> front.web") {
		t.Errorf("own services: %v", err)
	}
}

func TestResolveAppDepends(t *testing.T) {
	s, n := newDependsServer(t)
	n.app(depApp("api", app.Service{Name: "worker"}, app.Service{Name: "web", Port: 8080}))
	n.app(depApp("auth", app.Service{Name: "web", Port: 80}))
	n.app(depApp("peer", app.Service{Name: "web", Port: 80}))
	yes := true
	starting := func(id string, waitsFor ...string) {
		tg := &api.TaskGroup{Name: new("web")}
		if len(waitsFor) > 0 {
			t := &api.Task{Name: render.DependsTask}
			for _, w := range waitsFor {
				t.Templates = append(t.Templates, &api.Template{EmbeddedTmpl: new(`{{ range service "` + w + `" }}{{ end }}`)})
			}
			tg.Tasks = []*api.Task{t}
		}
		n.jobs[id] = &api.Job{ID: new(id), TaskGroups: []*api.TaskGroup{tg}}
		n.allocs[id] = []*api.AllocationListStub{{ClientStatus: "pending", DesiredStatus: "run"}}
	}
	starting("shop--prod--api")
	starting("shop--prod--peer", "shop--prod--front-web|any")
	// auth runs healthy: nothing to wait for.
	n.jobs["shop--prod--auth"] = &api.Job{ID: new("shop--prod--auth")}
	n.allocs["shop--prod--auth"] = []*api.AllocationListStub{{ClientStatus: "running", DesiredStatus: "run",
		DeploymentStatus: &api.AllocDeploymentStatus{Healthy: &yes}}}

	a := depApp("front",
		app.Service{Name: "web", Port: 3000, DependsOn: []app.Dependency{{App: "api"}, {App: "gone"}}},
		app.Service{Name: "worker"})
	a.Resolved = &app.ResolvedEnv{Addrs: map[string]*app.AddrEnv{
		"API":  {Refs: []app.AddrRef{{Service: "shop--prod--api-web", App: "api", Svc: "web"}}},
		"AUTH": {Refs: []app.AddrRef{{Service: "shop--prod--auth-web", App: "auth", Svc: "web"}}},
		"PEER": {Refs: []app.AddrRef{{Service: "shop--prod--peer-web", App: "peer", Svc: "web"}}},
	}, Services: map[string]*app.ServiceResolvedEnv{"worker": {}}}
	s.resolveAppDepends(a)
	if d := a.Services[0].DependsOn; d[0].Consul != "shop--prod--api-web" || d[1].Consul != "" {
		t.Fatalf("explicit %+v", d)
	}
	// api is starting (waited for), auth healthy, peer waits for front.
	if len(a.WaitApps) != 1 || a.WaitApps[0].Consul != "shop--prod--api-web" || a.WaitApps[0].App != "api" {
		t.Fatalf("WaitApps %+v", a.WaitApps)
	}
	// web lists api already; worker has its own (empty) env: no address.
	if deps := a.StartDependencies(&a.Services[0]); len(deps) != 2 {
		t.Errorf("web %+v", deps)
	}
	if deps := a.StartDependencies(&a.Services[1]); len(deps) != 0 {
		t.Errorf("worker %+v", deps)
	}
	job := render.AppJob(a)
	web := job.TaskGroups[0]
	if web.Tasks[0].Name != render.DependsTask || len(web.Tasks[0].Templates) != 1 ||
		!strings.Contains(*web.Tasks[0].Templates[0].EmbeddedTmpl, `service "shop--prod--api-web"`) {
		t.Fatalf("web tasks %+v", web.Tasks[0])
	}
	if w := job.TaskGroups[1]; len(w.Tasks) != 1 {
		t.Errorf("worker waits: %+v", w.Tasks)
	}
	if waits, apps := dependsWaits(job, "web"); len(waits) != 1 || waits[0] != "app api" || len(apps) != 1 || apps[0] != "api" {
		t.Errorf("explain %v %v", waits, apps)
	}

	// Without explicit depends_on, the reference alone waits.
	b := depApp("front", app.Service{Name: "web", Port: 3000})
	b.Resolved = a.Resolved
	s.resolveAppDepends(b)
	deps := b.StartDependencies(&b.Services[0])
	if len(deps) != 1 || deps[0].String() != "service web of app api" {
		t.Fatalf("implicit %+v", deps)
	}
}

func TestExplainDependsOnApp(t *testing.T) {
	a := depApp("front", app.Service{Name: "web", Port: 3000, Health: "/", Count: 1, CPU: 100, MemoryMB: 64,
		DependsOn: []app.Dependency{{App: "api", Service: "web", Consul: "shop--prod--api-web"}, {Service: "admin"}}},
		app.Service{Name: "admin", Port: 3001, Health: "/", Count: 1, CPU: 100, MemoryMB: 64})
	job := render.AppJob(a)
	// What Nomad answers: args as []any.
	b, _ := json.Marshal(job)
	var back api.Job
	json.Unmarshal(b, &back)
	v := uint64(0)
	back.Version = &v
	al := &api.AllocationListStub{ID: "a1", TaskGroup: "web", ClientStatus: "failed",
		TaskStates: map[string]*api.TaskState{render.DependsTask: {Events: []*api.TaskEvent{{Type: api.TaskTerminated, ExitCode: 1}}}}}
	e := explainFrom(&back, &back, 0, &api.Deployment{ID: "d1", Status: "failed"}, nil, []*api.AllocationListStub{al})
	if e.Kind != "depends_on" || !strings.Contains(e.Reason, "service web of app api, service admin") || !strings.Contains(e.Hint, "check api first") {
		t.Fatalf("%+v", e)
	}
}

func TestOrderAppsDependsOn(t *testing.T) {
	mk := func(name string, deps ...any) change {
		return change{Kind: "app", ID: "p--prod--" + name, env: "prod", name: name,
			body: map[string]any{"services": []any{map[string]any{"name": "web", "depends_on": deps}}}}
	}
	cs := []change{
		mk("front", map[string]any{"app": "api"}),
		mk("worker", map[string]any{"service": "front.web"}),
		mk("api"),
	}
	orderApps(cs)
	var got []string
	for _, c := range cs {
		got = append(got, c.name)
	}
	if strings.Join(got, " ") != "api front worker" {
		t.Fatalf("order %v", got)
	}
}
