package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// DependsTask is the prestart task of a service with depends_on.
const DependsTask = "depends-on"

// dependsImage runs the waiter's shell loop.
const dependsImage = "busybox:1.37"

// dependsTask waits for the service's dependencies before the app task
// starts. Each dependency is a template over its Consul service: healthy
// instances (consul-template's default filter) or, for started, every
// registered one ("|any"). A template with no instance renders empty and
// renders again when one appears (change_mode noop), so the script only
// watches its files: no Consul address or token inside the container,
// and the task's Consul identity covers ACLs like the link template's.
// It gives up after timeout and fails, so Nomad restarts the group.
func dependsTask(a *app.App, sv *app.Service, timeout time.Duration) *api.Task {
	secs := int(timeout.Seconds())
	var script strings.Builder
	fmt.Fprintf(&script, `end=$(($(date +%%s)+%d))
wait_for() {
  n=0
  until [ -s "$1" ]; do
    if [ "$(date +%%s)" -ge "$end" ]; then
      echo "flotila: gave up waiting for $2 after %ds (the service's start_timeout)" >&2
      exit 1
    fi
    [ $((n %% 6)) -eq 0 ] && echo "flotila: waiting for $2"
    n=$((n+1))
    sleep 5
  done
  echo "flotila: $2 is up"
}
`, secs, secs)
	t := api.NewTask(DependsTask, "docker").
		SetConfig("image", dependsImage).
		SetLifecycle(&api.TaskLifecycle{Hook: api.TaskLifecycleHookPrestart, Sidecar: false})
	for i, d := range startDependencies(a, sv) {
		name := DependencyService(a, d)
		filter, cond := "", "healthy"
		if d.Started() {
			filter, cond = "|any", "started"
		}
		dest := fmt.Sprintf("local/depends/%d", i)
		t.Templates = append(t.Templates, &api.Template{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ range service %q }}{{ .Address }}:{{ .Port }}
{{ end }}`, name+filter)),
			DestPath:   ptr(dest),
			ChangeMode: ptr("noop"),
		})
		fmt.Fprintf(&script, "wait_for /%s '%s (%s, %s)'\n", dest, d, name, cond)
	}
	t.SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	t.SetConfig("args", []string{script.String()})
	t.Resources = &api.Resources{CPU: ptr(20), MemoryMB: ptr(32)}
	consulReader(t)
	return t
}

// startDependencies are the service's dependencies that name a Consul
// service (Validate refuses the others; an app dependency whose target is
// gone has no Consul name): nothing to wait for without one.
func startDependencies(a *app.App, sv *app.Service) []app.Dependency {
	var out []app.Dependency
	for _, d := range a.StartDependencies(sv) {
		if DependencyService(a, d) != "" {
			out = append(out, d)
		}
	}
	return out
}

// DependencyService is the Consul service a dependency waits for: the
// app service's, another app's (Consul, set by the control plane), or
// the one its link to the database connects to (primary, replicas or
// pooler); "" when it names nothing.
func DependencyService(a *app.App, d app.Dependency) string {
	if d.App != "" {
		return d.Consul
	}
	if d.Service != "" {
		if sv := a.Service(d.Service); sv != nil && sv.Port > 0 {
			return a.ConsulName(d.Service)
		}
		return ""
	}
	if l := a.DependencyLink(d); l != nil {
		return linkService(*l)
	}
	return ""
}
