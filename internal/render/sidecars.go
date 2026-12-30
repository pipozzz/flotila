package render

import (
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// sidecarTasks are the tasks of a service's group: its init tasks, its
// sidecars, the app task and its post_stop tasks (app/sidecars.go). Each
// sidecar is a Nomad task with a lifecycle hook; it runs its own image or
// the app's (App.SidecarImage), pulled with that registry's credentials
// from its own task path (PullAuthTaskPath, copied by the control plane
// like the app task's),
// and with inherit_env renders the same env and link templates as the
// app task: they read the job's and the group's variables, which every
// task of the group may read.
func sidecarTasks(a *app.App, sv *app.Service, main *api.Task) []*api.Task {
	var pre, post []*api.Task
	for i := range sv.Sidecars {
		sc := &sv.Sidecars[i]
		t := sidecarTask(a, sv, sc)
		if sc.LifecycleOf() == app.LifecyclePostStop {
			post = append(post, t)
		} else {
			pre = append(pre, t)
		}
	}
	return append(append(pre, main), post...)
}

func sidecarTask(a *app.App, sv *app.Service, sc *app.Sidecar) *api.Task {
	t := api.NewTask(sc.Name, "docker").SetConfig("image", a.SidecarImage(sc))
	if sc.LifecycleOf() == app.LifecycleSidecar {
		setCommand(t, sidecarShell(a, sc), sc.Entrypoint, sc.Command)
	} else { // init and post_stop tasks end
		setBatchCommand(t, sidecarShell(a, sc), sc.Entrypoint, sc.Command)
	}
	switch sc.LifecycleOf() {
	case app.LifecycleInit:
		t.SetLifecycle(&api.TaskLifecycle{Hook: api.TaskLifecycleHookPrestart, Sidecar: false})
	case app.LifecyclePostStop:
		t.SetLifecycle(&api.TaskLifecycle{Hook: api.TaskLifecycleHookPoststop})
	default:
		t.SetLifecycle(&api.TaskLifecycle{Hook: api.TaskLifecycleHookPrestart, Sidecar: true})
	}
	t.Resources = &api.Resources{CPU: ptr(sc.CPU), MemoryMB: ptr(sc.MemoryMB)}
	container(t, sc.Container, sc.Container.TmpForReadOnly())
	if len(sc.Env) > 0 {
		t.Env = map[string]string{}
		for k, v := range sc.Env {
			t.Env[k] = literalEnv(v)
		}
	}
	if sc.InheritsEnv() {
		if et := appEnvTemplate(a, sv.Name); et != nil {
			t.Templates = append(t.Templates, et)
		}
		if links := a.ServiceLinks(sv.Name); len(links) > 0 {
			t.Templates = append(t.Templates, linksTemplate(a, links, LinkPath(a.ID, sv.Name)))
			consulReader(t)
			stableLinks(t, links)
		}
		addAddrs(t, a.ServiceAddrs(sv.Name), LinkPath(a.ID, sv.Name))
	}
	pullAuth(t, a.ID, sv.Name)
	return t
}
