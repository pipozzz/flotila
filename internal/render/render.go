// Package render turns App records into Nomad jobs.
package render

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/hashicorp/nomad/api"
)

// SystemNamespace holds platform jobs (edge, backups, snapshots). Its
// nomad/jobs variable carries the restic/S3 credentials, which app jobs in
// other namespaces cannot read.
const SystemNamespace = "flotila-system"

// Tag marks services the edge proxy routes; DomainTag carries the hostname.
const (
	Tag       = "flotila"
	DomainTag = "flotila.domain="
)

func ptr[T any](v T) *T { return &v }

// AppJob renders the HA service job for an app.
func AppJob(a *app.App) *api.Job {
	job := api.NewServiceJob(a.Name, a.Name, "", 50)
	job.Datacenters = []string{"*"}
	// The env variable's modify index makes an env change a new job version, so
	// it rolls out as a canary deployment instead of restarting every instance
	// at once. (An index, not a hash: hashes of secrets can be brute-forced.)
	job.Meta = map[string]string{"flotila": "app", "flotila.env": strconv.FormatUint(a.EnvVersion, 10)}

	tags := []string{Tag}
	for _, d := range a.Domains {
		tags = append(tags, DomainTag+d)
	}

	tg := api.NewTaskGroup("web", a.Count)
	tg.Networks = []*api.NetworkResource{{
		DynamicPorts: []api.Port{{Label: "http", To: a.Port}},
	}}
	// Soft anti-affinity: spread instances over nodes. Not distinct_hosts, so a
	// single-node cluster still runs, but a multi-node one survives a node loss.
	tg.Spreads = []*api.Spread{{Attribute: "${node.unique.id}", Weight: ptr[int8](100)}}
	tg.Update = &api.UpdateStrategy{
		MaxParallel:      ptr(1),
		Canary:           ptr(1),
		AutoPromote:      ptr(true),
		AutoRevert:       ptr(true),
		HealthCheck:      ptr("checks"),
		MinHealthyTime:   ptr(10 * time.Second),
		HealthyDeadline:  ptr(3 * time.Minute),
		ProgressDeadline: ptr(10 * time.Minute),
	}
	tg.Services = []*api.Service{{
		Name:      a.Name,
		PortLabel: "http",
		// Consul only returns instances whose checks pass, so the edge never
		// routes to an unhealthy instance (Nomad service discovery would).
		Provider: "consul",
		Tags:     tags,
		Checks: []api.ServiceCheck{{
			Type:     "http",
			Path:     a.Health,
			Interval: 10 * time.Second,
			Timeout:  3 * time.Second,
		}},
	}}

	task := api.NewTask("app", "docker").
		SetConfig("image", a.Image).
		SetConfig("ports", []string{"http"})
	task.Resources = &api.Resources{CPU: ptr(a.CPU), MemoryMB: ptr(a.MemoryMB)}
	if len(a.Env) > 0 {
		// Env lives in nomad/jobs/<name>; workload identity grants the task
		// access, so secrets never appear in the job spec.
		task.Templates = []*api.Template{{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
{{ end }}{{ end }}`, a.Name)),
			DestPath:   ptr("secrets/app.env"),
			Envvars:    ptr(true),
			ChangeMode: ptr("noop"), // rollout is driven by flotila.env in meta
		}}
	}
	tg.Tasks = []*api.Task{task}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}

// BackupJobID is the periodic backup job for an app.
func BackupJobID(appName string) string { return "flotila-backup-" + appName }

// BackupJob renders a periodic job: a prestart task dumps data into the alloc
// dir, then restic ships it to the repository configured in nomad/jobs.
// The backup source (DSN) is read from nomad/jobs/<job id> as SOURCE.
func BackupJob(a *app.App) *api.Job {
	b := a.Backup
	id := BackupJobID(a.Name)
	job := api.NewBatchJob(id, id, "", 40)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "backup", "flotila.app": a.Name}
	job.AddPeriodicConfig(&api.PeriodicConfig{
		Enabled:         ptr(true),
		Spec:            ptr(b.Schedule),
		SpecType:        ptr("cron"),
		ProhibitOverlap: ptr(true),
	})

	creds := &api.Template{
		EmbeddedTmpl: ptr(fmt.Sprintf(`{{ if nomadVarExists "nomad/jobs" }}{{ with nomadVar "nomad/jobs" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
{{ end }}{{ end }}{{ end }}{{ with nomadVar "nomad/jobs/%s" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
{{ end }}{{ end }}`, id)),
		DestPath: ptr("secrets/backup.env"),
		Envvars:  ptr(true),
	}
	cloneTmpl := func() []*api.Template { t := *creds; return []*api.Template{&t} }

	tg := api.NewTaskGroup("backup", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(2), Mode: ptr("fail"), Delay: ptr(30 * time.Second)}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}

	backupPath := "/alloc/data"
	restic := api.NewTask("restic", "docker").
		SetConfig("image", "restic/restic:0.17.3").
		SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	restic.Templates = cloneTmpl()
	restic.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(512)}

	switch b.Kind {
	case "postgres":
		dump := api.NewTask("dump", "docker").
			SetConfig("image", "postgres:17-alpine").
			SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
			SetConfig("args", []string{`pg_dump --no-owner -Fc "$SOURCE" -f /alloc/data/dump.pgc`}).
			SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: false})
		dump.Templates = cloneTmpl()
		dump.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(256)}
		tg.Tasks = append(tg.Tasks, dump)
	case "volume":
		// Host path mounted read-only; requires docker plugin volumes.enabled.
		backupPath = "/data"
		restic.SetConfig("volumes", []string{b.Source + ":/data:ro"})
	}

	restic.SetConfig("args", []string{fmt.Sprintf(
		`set -e; restic cat config >/dev/null 2>&1 || restic init; `+
			`restic backup --host flotila --tag %[1]s %[2]s; `+
			`restic forget --host flotila --tag %[1]s --keep-daily %[3]d --prune`,
		a.Name, backupPath, b.KeepDaily)})
	tg.Tasks = append(tg.Tasks, restic)
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}

// BuildJobID is the per-app build job; each build is a new job version.
func BuildJobID(appName string) string { return "flotila-build-" + appName }

// BuildOpts configures where builds push.
type BuildOpts struct {
	Registry    string // host[:port][/prefix], e.g. registry.internal:5000
	Insecure    bool   // plain-HTTP registry
	HostNetwork bool   // run BuildKit in the host network (dev, or registry on localhost)
}

// ImageFor is the image a build produces.
func (o BuildOpts) ImageFor(appName, buildID string) string {
	return strings.TrimSuffix(o.Registry, "/") + "/" + appName + ":" + buildID
}

// BuildJob renders a one-shot BuildKit (rootless, daemonless) build that
// clones <repo>#<ref> and pushes the image. The flotila.image meta tells the
// reconciler what to deploy once the job completes.
func BuildJob(a *app.App, buildID, ref string, o BuildOpts) *api.Job {
	id := BuildJobID(a.Name)
	image := o.ImageFor(a.Name, buildID)
	job := api.NewBatchJob(id, id, "", 60)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{
		"flotila":       "build",
		"flotila.app":   a.Name,
		"flotila.build": buildID,
		"flotila.ref":   ref,
		"flotila.image": image,
	}

	tg := api.NewTaskGroup("build", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}

	output := "type=image,name=" + image + ",push=true"
	if o.Insecure {
		output += ",registry.insecure=true"
	}
	script := fmt.Sprintf(`set -e
SECRET=""
[ -n "$GIT_TOKEN" ] && SECRET="--secret id=GIT_AUTH_TOKEN,env=GIT_TOKEN"
echo "flotila: building %[1]s"
exec buildctl-daemonless.sh build --progress=plain \
  --frontend dockerfile.v0 \
  --opt 'context=%[2]s' \
  --opt 'filename=%[3]s' \
  --output '%[4]s' $SECRET`, image, a.Source.BuildContext(ref), a.Source.Dockerfile, output)

	task := api.NewTask("build", "docker").
		SetConfig("image", "moby/buildkit:v0.18.2-rootless").
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", []string{script}).
		SetConfig("security_opt", []string{"seccomp=unconfined", "apparmor=unconfined"})
	if o.HostNetwork {
		task.SetConfig("network_mode", "host")
	}
	task.Env = map[string]string{
		"BUILDKITD_FLAGS": "--oci-worker-no-process-sandbox",
		"DOCKER_CONFIG":   "/secrets/docker",
	}
	registryHost := strings.SplitN(o.Registry, "/", 2)[0]
	task.Templates = []*api.Template{
		{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ if nomadVarExists "nomad/jobs/%s" }}{{ with nomadVar "nomad/jobs/%s" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
{{ end }}{{ end }}{{ end }}`, id, id)),
			DestPath: ptr("secrets/git.env"),
			Envvars:  ptr(true),
		},
		{
			// Registry push credentials: REGISTRY_AUTH (base64 user:pass) in
			// nomad/jobs of the system namespace, rendered as a docker config.
			EmbeddedTmpl: ptr(fmt.Sprintf(`{"auths":{ {{- if nomadVarExists "nomad/jobs" }}{{ with nomadVar "nomad/jobs" }}{{ range .Tuples }}{{ if eq .K "REGISTRY_AUTH" }}%q:{"auth":{{ .V | toJSON }}}{{ end }}{{ end }}{{ end }}{{ end -}} }}`, registryHost)),
			DestPath:     ptr("secrets/docker/config.json"),
		},
	}
	task.Resources = &api.Resources{CPU: ptr(1000), MemoryMB: ptr(2048)}
	tg.Tasks = []*api.Task{task}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}
