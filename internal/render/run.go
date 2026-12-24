package render

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// RunGroup is the task group of a one-off run; its links live in
// LinkPath(RunJobID, RunGroup).
const RunGroup = "run"

// Run is a one-off command in an app's image (flotila run).
type Run struct {
	ID          string
	Command     []string
	Interactive bool
	User        string
	Deadline    time.Time
}

// RunJob renders the batch job of a one-off run: the app's image, env
// (a copy in nomad/jobs/<run job>) and links, the resources of its first
// service, as the release job. A non-interactive run runs the command as
// the task (the image's entrypoint stays); an interactive one keeps the
// task alive with sleep until the deadline, and the command runs in it
// through exec with a terminal. Nomad neither restarts nor reschedules it.
func RunJob(a *app.App, r Run) *api.Job {
	id := app.RunJobID(a.ID, r.ID)
	job := api.NewBatchJob(id, id, "", 60)
	job.Datacenters = []string{"*"}
	batchPool(job, a)
	cmd, _ := json.Marshal(r.Command)
	job.Meta = map[string]string{
		"flotila": "run", "flotila.app": a.ID, "flotila.image": a.Image, "flotila.run": r.ID,
		"flotila.command": string(cmd), "flotila.interactive": strconv.FormatBool(r.Interactive),
		"flotila.user": r.User, "flotila.deadline": r.Deadline.UTC().Format(time.RFC3339),
		"flotila.project": a.Project, "flotila.environment": a.Environment,
	}
	tg := api.NewTaskGroup(RunGroup, 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	task := api.NewTask("app", "docker").SetConfig("image", a.ImageRef())
	if r.Interactive {
		secs := max(int(time.Until(r.Deadline).Seconds()), 1)
		// An entrypoint set drops the image's CMD too (Docker).
		task.SetConfig("entrypoint", []string{"sleep", strconv.Itoa(secs)})
	} else {
		setEntrypoint(task, a.BatchEntrypoint())
		task.SetConfig("command", literal(r.Command[0]))
		if len(r.Command) > 1 {
			task.SetConfig("args", literalAll(r.Command[1:]))
		}
	}
	cpu, mem := 200, 256
	if len(a.Services) > 0 {
		cpu, mem = max(cpu, a.Services[0].CPU), max(mem, a.Services[0].MemoryMB)
	}
	task.Resources = &api.Resources{CPU: ptr(cpu), MemoryMB: ptr(mem)}
	task.KillTimeout = ptr(10 * time.Second)
	if len(a.RunEnv()) > 0 {
		task.Templates = []*api.Template{{
			EmbeddedTmpl: ptr(ownVar(id)),
			DestPath:     ptr("secrets/app.env"),
			Envvars:      ptr(true),
		}}
	}
	if len(a.Links()) > 0 {
		task.Templates = append(task.Templates, linkTemplate(a, LinkPath(id, RunGroup)))
		consulReader(task)
	}
	addAddrs(task, a.AppAddrs(), LinkPath(id, RunGroup))
	pullAuth(task, id, RunGroup)
	tg.Tasks = []*api.Task{task}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}
