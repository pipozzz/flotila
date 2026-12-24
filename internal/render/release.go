package render

import (
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// ReleaseGroup is the task group of a release job; its links live in
// LinkPath(ReleaseJobID, ReleaseGroup).
const ReleaseGroup = "release"

// ReleaseJob renders the one-off job that runs an app's release command
// with the app's image before that image is deployed. Like a cron job it
// reads copies of the app's env (nomad/jobs/<release job>) and link
// passwords. The spec depends only on the app and attempt, so replicas
// registering it at once change nothing; a new attempt (a retry) is a new
// spec. A failed run is not retried by Nomad.
func ReleaseJob(a *app.App, attempt string) *api.Job {
	id := app.ReleaseJobID(a.ID)
	job := api.NewBatchJob(id, id, "", 70)
	job.Datacenters = []string{"*"}
	batchPool(job, a)
	job.Meta = map[string]string{
		"flotila": "release", "flotila.app": a.ID, "flotila.image": a.Image, "flotila.attempt": attempt,
		"flotila.project": a.Project, "flotila.environment": a.Environment,
	}
	tg := api.NewTaskGroup(ReleaseGroup, 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	task := api.NewTask("app", "docker").SetConfig("image", a.ImageRef())
	setEntrypoint(task, a.BatchEntrypoint())
	task.SetConfig("command", literal(a.Release[0]))
	if len(a.Release) > 1 {
		task.SetConfig("args", literalAll(a.Release[1:]))
	}
	// The resources of the app's first service: a release does what the
	// app does (load its code, talk to its databases).
	cpu, mem := 200, 256
	if len(a.Services) > 0 {
		cpu, mem = max(cpu, a.Services[0].CPU), max(mem, a.Services[0].MemoryMB)
	}
	task.Resources = &api.Resources{CPU: ptr(cpu), MemoryMB: ptr(mem)}
	if len(a.RunEnv()) > 0 {
		task.Templates = []*api.Template{{
			EmbeddedTmpl: ptr(ownVar(id)),
			DestPath:     ptr("secrets/app.env"),
			Envvars:      ptr(true),
		}}
	}
	if len(a.Links()) > 0 {
		task.Templates = append(task.Templates, linkTemplate(a, LinkPath(id, ReleaseGroup)))
		consulReader(task)
	}
	addAddrs(task, a.AppAddrs(), LinkPath(id, ReleaseGroup))
	pullAuth(task, id, ReleaseGroup)
	tg.Tasks = []*api.Task{task}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}
