package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestAppJobSidecars(t *testing.T) {
	a := &app.App{ID: "shop--prod--api", Project: "shop", Environment: "prod", Name: "api", Image: "nginx",
		Env:       map[string]string{"SECRET": "x"},
		Databases: []app.DBLink{{DB: "shop--prod--pg", Env: "DATABASE_URL", Kind: "postgres"}},
		Services: []app.Service{{Name: "web", Port: 8080, Count: 1, Health: "/", CPU: 100, MemoryMB: 64,
			DependsOn: []app.Dependency{{Database: "pg"}},
			Sidecars: []app.Sidecar{
				{Name: "proxy", Image: "envoyproxy/envoy:v1.31", CPU: 100, MemoryMB: 128, Env: map[string]string{"LEVEL": "${info}"}},
				{Name: "flush", Image: "busybox:1.37", Lifecycle: app.LifecyclePostStop, CPU: 20, MemoryMB: 32},
				{Name: "migrate", Image: "ghcr.io/org/migrate:2", Lifecycle: app.LifecycleInit, CPU: 50, MemoryMB: 64,
					Command: []string{"sh", "-c", "echo ${DATABASE_URL} >/alloc/x"}, InheritEnv: ptr(true)},
			}}}}
	tg := AppJob(a).TaskGroups[0]
	var names []string
	for _, t := range tg.Tasks {
		names = append(names, t.Name)
	}
	if got := strings.Join(names, ","); got != "depends-on,proxy,migrate,app,flush" {
		t.Fatalf("tasks %s", got)
	}
	proxy, migrate, flush := tg.Tasks[1], tg.Tasks[2], tg.Tasks[4]
	if proxy.Lifecycle == nil || proxy.Lifecycle.Hook != "prestart" || !proxy.Lifecycle.Sidecar {
		t.Errorf("proxy lifecycle %+v", proxy.Lifecycle)
	}
	if migrate.Lifecycle == nil || migrate.Lifecycle.Hook != "prestart" || migrate.Lifecycle.Sidecar {
		t.Errorf("migrate lifecycle %+v", migrate.Lifecycle)
	}
	if flush.Lifecycle == nil || flush.Lifecycle.Hook != "poststop" {
		t.Errorf("flush lifecycle %+v", flush.Lifecycle)
	}
	if proxy.Config["image"] != "envoyproxy/envoy:v1.31" || *proxy.Resources.CPU != 100 || *proxy.Resources.MemoryMB != 128 {
		t.Errorf("proxy %v %+v", proxy.Config, proxy.Resources)
	}
	if proxy.Env["LEVEL"] != "$${info}" {
		t.Errorf("proxy env %v", proxy.Env)
	}
	// Without inherit_env: only its pull credentials, from its own path.
	if len(proxy.Templates) != 1 || !strings.Contains(*proxy.Templates[0].EmbeddedTmpl, `"nomad/jobs/shop--prod--api/web/proxy"`) || proxy.Consul != nil {
		t.Errorf("proxy templates %d", len(proxy.Templates))
	}
	// With it: the app's env and links, then its own pull credentials.
	if len(migrate.Templates) != 3 || *migrate.Templates[0].DestPath != "secrets/app.env" || *migrate.Templates[1].DestPath != "secrets/links.env" ||
		!strings.Contains(*migrate.Templates[2].EmbeddedTmpl, `"nomad/jobs/shop--prod--api/web/migrate"`) || migrate.Consul == nil {
		t.Errorf("migrate templates %d", len(migrate.Templates))
	}
	if migrate.Config["command"] != "sh" || !strings.Contains(migrate.Config["args"].([]string)[1], "\necho $${DATABASE_URL} >/alloc/x\n") {
		t.Errorf("migrate command %v %v", migrate.Config["command"], migrate.Config["args"])
	}
	if _, ok := migrate.Config["auth"]; !ok {
		t.Error("migrate: no pull auth")
	}
	// The app task keeps its own path.
	main := tg.Tasks[3]
	if !strings.Contains(*main.Templates[len(main.Templates)-1].EmbeddedTmpl, `"nomad/jobs/shop--prod--api/web/app"`) {
		t.Error("app pull auth path")
	}
	if PullAuthPath("j", "g") != "nomad/jobs/j/g/app" || PullAuthTaskPath("j", "g", "x") != "nomad/jobs/j/g/x" {
		t.Error("paths")
	}
}
