// Package render turns App records into Nomad jobs.
package render

import (
	"cmp"
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// SystemNamespace holds platform jobs (backups, builds, logs, metrics). Its
// nomad/jobs variable carries the restic/S3 credentials, which app jobs in
// other namespaces cannot read.
const SystemNamespace = "flotila-system"

// OpsNamespace holds the jobs install.sh runs that the control plane may
// read but not register, exec into or read variables of
// (deploy/acl/flotila-cp.hcl): the Raft snapshot job, whose identity may
// save a snapshot of the whole cluster.
const OpsNamespace = "flotila-ops"

// SnapshotJob is the periodic Raft snapshot job (deploy/jobs/snapshot.nomad.hcl).
// Releases before 0.28 ran it in SystemNamespace.
const SnapshotJob = "flotila-snapshot"

// Tag marks services the edge proxy routes; DomainTag carries the hostname.
const (
	Tag       = "flotila"
	DomainTag = "flotila.domain="
	// RedirectTag: "flotila.redirect=<from> <to>", a site that redirects
	// (308) to the service's first domain.
	RedirectTag = "flotila.redirect="
	// TCPTag: "flotila.tcp=<port>", a TCP service the edge listens for.
	TCPTag = "flotila.tcp="
	// UDPTag: "flotila.udp=<port>", a UDP service the edge listens for.
	UDPTag = "flotila.udp="
	// ExtraTag: "flotila.extra=<name>", the Consul service of an extra
	// port of an app's service (app.ExtraPort).
	ExtraTag = "flotila.extra="
	// CanaryTag marks the new instances of a canary or blue-green service
	// while they wait for promotion (Nomad's canary_tags); the edge gives
	// them the service's canary weight (meta flotila_weight, or the edge
	// variable's CANARY_WEIGHTS) and the canary header or cookie.
	CanaryTag = "flotila.canary"
)

// MinHealthyTime is how long a new instance of a service or database must
// pass its checks before its deployment counts it healthy; CheckInterval is
// how often Consul runs those checks (a service's own health.interval
// aside). Variables so the integration test can shorten them: most of its
// time is waiting for deployments.
var (
	MinHealthyTime = 10 * time.Second
	CheckInterval  = 10 * time.Second
)

// WakeCheckInterval is the check interval of a service that sleeps.
const WakeCheckInterval = 2 * time.Second

func ptr[T any](v T) *T { return &v }

// literal escapes a string of a task's driver config, which Nomad reads as
// an HCL template: shell syntax like "${VAR:-default}" and "%{http_code}"
// reaches the container as written (unescaped, the task fails to parse).
// Every variable Nomad would interpolate is in the task's environment
// anyway.
func literal(s string) string { return strings.ReplaceAll(literalEnv(s), "%{", "%%{") }

// literalEnv is literal for a value of the task's env, where Nomad
// interpolates only "${".
func literalEnv(s string) string { return strings.ReplaceAll(s, "${", "$${") }

// ResolvedEnvKey is the item of LinkPath(app, service) that holds the
// app's resolved env as JSON (app.ResolvedEnv); not an env name, so it
// cannot clash with a database ID.
const ResolvedEnvKey = "_env"

// PullAuthPath is where a task reads the pull credentials of its image: the
// task's own workload-identity path (nomad/jobs/<job>/<group>/<task>). The
// control plane copies the registry's credentials there (or removes them).
func PullAuthPath(jobID, group string) string { return PullAuthTaskPath(jobID, group, app.MainTask) }

// PullAuthTaskPath is the pull credentials' path of one task of a group
// (a service's sidecar reads its own image's).
func PullAuthTaskPath(jobID, group, task string) string { return LinkPath(jobID, group) + "/" + task }

// pullAuth gives an app task registry credentials: an env template renders
// them from PullAuthPath (empty when there are none, which Docker treats as
// an anonymous pull), and the driver's auth block interpolates them. Always
// present, so adding or changing a registry needs no redeploy. The values
// are in the task's environment, so use read-only pull tokens.
func pullAuth(task *api.Task, jobID, group string) {
	pullAuthAt(task, PullAuthTaskPath(jobID, group, task.Name))
}

func pullAuthAt(task *api.Task, p string) {
	task.Templates = append(task.Templates, &api.Template{
		EmbeddedTmpl: ptr(fmt.Sprintf(`{{ if nomadVarExists %[1]q }}{{ with nomadVar %[1]q }}FLOTILA_REGISTRY_USERNAME={{ .username | toJSON }}
FLOTILA_REGISTRY_PASSWORD={{ .password | toJSON }}
{{ end }}{{ else }}FLOTILA_REGISTRY_USERNAME=""
FLOTILA_REGISTRY_PASSWORD=""
{{ end }}`, p)),
		DestPath:   ptr("secrets/registry.env"),
		Envvars:    ptr(true),
		ChangeMode: ptr("noop"), // used only when the image is pulled
	})
	task.SetConfig("auth", []map[string]any{{
		"username": "${FLOTILA_REGISTRY_USERNAME}",
		"password": "${FLOTILA_REGISTRY_PASSWORD}",
	}})
}

func literalAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = literal(s)
	}
	return out
}

// setEntrypoint puts an entrypoint override on a Docker task (nil keeps
// the image's; Docker then drops the image's CMD too).
func setEntrypoint(t *api.Task, e []string) {
	if e != nil {
		t.SetConfig("entrypoint", literalAll(e))
	}
}

// AppJob renders the app's service job: one task group per service (a
// global app's: a system job, global.go).
func AppJob(a *app.App) *api.Job {
	job := api.NewServiceJob(a.ID, a.ID, "", appPriority(a))
	if a.Global() {
		job = api.NewSystemJob(a.ID, a.ID, "", 50)
	}
	job.Datacenters = []string{"*"}
	// The env variable's modify index makes an env change a new job version, so
	// it rolls out as a canary deployment instead of restarting every instance
	// at once. (An index, not a hash: hashes of secrets can be brute-forced.)
	job.Meta = map[string]string{
		"flotila": "app", "flotila.env": strconv.FormatUint(a.EnvVersion, 10),
		"flotila.project": a.Project, "flotila.environment": a.Environment, "flotila.name": a.Name,
	}
	if a.Source != nil && a.Build != "" {
		// The build the version runs (lead time, server/dora.go); a
		// rollback keeps Build but not its image.
		job.Meta["flotila.build"], job.Meta["flotila.image"] = a.Build, a.Image
	}
	if a.Restarted != "" {
		job.Meta["flotila.restarted"] = a.Restarted // a redeploy (deploy hooks)
	}
	if a.DerivedEnv() && a.Resolved != nil {
		// Env groups and references: a digest of what they resolved to (not
		// of the app's own secrets alone), so a changed group or referenced
		// value makes a new job version too.
		job.Meta["flotila.envref"] = a.Resolved.Digest
	}
	if a.HasFiles() && a.FilesResolved != nil {
		// Config files: what they resolved to, so a changed file (or a
		// value one references) makes a new job version.
		job.Meta["flotila.files"] = a.FilesResolved.Digest
	}
	var ps []*app.Placement
	for _, sv := range a.Services {
		tg := serviceGroup(a, sv)
		if c := archConstraint(a); c != nil {
			tg.Constraints = append(tg.Constraints, c)
		}
		if sv.Global() {
			globalGroup(a, &sv, tg)
		}
		job.TaskGroups = append(job.TaskGroups, tg)
		ps = append(ps, sv.Placement)
	}
	placeJob(job, ps)
	stampCache(a, job)
	return job
}

// startTimeout is the service's healthy deadline: its start_timeout, and
// on a job's first version at least app.FirstStartTimeout (the image pull
// and a restart when a new database registers count too).
func startTimeout(a *app.App, sv *app.Service) time.Duration {
	d := sv.StartDuration()
	if a.FirstVersion {
		d = max(d, app.FirstStartTimeout)
	}
	return d
}

func serviceGroup(a *app.App, sv app.Service) *api.TaskGroup {
	tg := api.NewTaskGroup(sv.Name, sv.Count)
	// Soft anti-affinity: spread instances over nodes. Not distinct_hosts, so a
	// single-node cluster still runs, but a multi-node one survives a node loss.
	tg.Spreads = spreads(sv.Placement)
	tg.Update = &api.UpdateStrategy{
		MaxParallel:      ptr(1),
		Canary:           ptr(1),
		AutoPromote:      ptr(true),
		AutoRevert:       ptr(true),
		HealthCheck:      ptr("checks"),
		MinHealthyTime:   ptr(MinHealthyTime),
		HealthyDeadline:  ptr(startTimeout(a, &sv)),
		ProgressDeadline: ptr(max(10*time.Minute, startTimeout(a, &sv)+5*time.Minute)),
	}

	task := api.NewTask("app", "docker").SetConfig("image", a.ImageRef())
	setCommand(task, a.ShellEntrypoint, sv.Entrypoint, sv.Command)
	task.Resources = &api.Resources{CPU: ptr(sv.CPU), MemoryMB: ptr(sv.MemoryMB)}
	if sv.Bursts() {
		// Used only while Nomad's memory oversubscription is on (putApp checks).
		task.Resources.MemoryMaxMB = ptr(sv.MemoryMaxMB)
	}
	if sv.GPU != nil {
		task.Resources.Devices = []*api.RequestedDevice{gpuDevice(sv.GPU)}
	}
	if sv.DiskMB > 0 {
		tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(sv.DiskMB)}
	}
	shutdown(tg, task, sv.Shutdown)
	container(task, sv.Container, sv.TmpForReadOnly())
	task.Env = map[string]string{}
	if a.Source != nil && sv.Port > 0 {
		// Apps built from source (Railpack images) listen on $PORT; the
		// app's own env (a template) wins when it sets PORT.
		task.Env["PORT"] = strconv.Itoa(sv.Port)
	}
	if a.Tracing {
		maps.Copy(task.Env, OTelEnv(a, sv.Name))
	}
	if a.Profiling != "" {
		maps.Copy(task.Env, ProfilingEnv(a, sv.Name))
	}
	if len(task.Env) == 0 {
		task.Env = nil
	}

	if sv.Port > 0 {
		tg.Networks = []*api.NetworkResource{{DynamicPorts: []api.Port{{Label: "http", To: sv.Port}}}}
		labels := []string{"http"}
		for _, ep := range sv.ExtraPorts {
			tg.Networks[0].DynamicPorts = append(tg.Networks[0].DynamicPorts, api.Port{Label: ExtraPortLabel(ep.Name), To: ep.Port})
			labels = append(labels, ExtraPortLabel(ep.Name))
		}
		task.SetConfig("ports", labels)
		tags := []string{Tag}
		for _, d := range sv.Domains {
			tags = append(tags, DomainTag+d)
		}
		for _, d := range sv.RedirectFrom {
			tags = append(tags, RedirectTag+d+" "+sv.Domains[0])
		}
		check := api.ServiceCheck{
			Type: "http",
			Path: sv.Health,
			// As the edge forwards it: apps with an https URL (Ghost,
			// WordPress) would otherwise redirect the check to https.
			Header:   map[string][]string{"X-Forwarded-Proto": {"https"}},
			Interval: CheckInterval,
			Timeout:  3 * time.Second,
		}
		if sv.TCPPort > 0 {
			tags = append(tags, TCPTag+strconv.Itoa(sv.TCPPort.Int()))
			check = api.ServiceCheck{Type: "tcp", Interval: CheckInterval, Timeout: 3 * time.Second}
		}
		checks := []api.ServiceCheck{check}
		if sv.UDPPort > 0 {
			tags = append(tags, UDPTag+strconv.Itoa(sv.UDPPort.Int()))
			if sv.TCPPort == 0 {
				// Nomad and Consul cannot check UDP: without a check of its
				// own, an instance counts as healthy while it runs.
				checks = nil
			}
		}
		if sv.Check != nil {
			checks = []api.ServiceCheck{healthCheck(&sv)}
		}
		if sv.SleepAfter != "" && (sv.Check == nil || sv.Check.Interval == "") {
			// A visitor waits for the first check when it wakes. Not where
			// failed checks restart it: that counts them.
			for i := range checks {
				if checks[i].CheckRestart == nil {
					checks[i].Interval = WakeCheckInterval
				}
			}
		}
		meta := edgeMeta(&sv)
		var canaryTags []string
		if sv.Staged() {
			if meta == nil {
				meta = map[string]string{}
			}
			meta["flotila_weight"] = strconv.Itoa(sv.CanaryWeight())
			canaryTags = append(slices.Clone(tags), CanaryTag)
		}
		tg.Services = []*api.Service{{
			Meta:       meta,
			CanaryTags: canaryTags,
			Name:       a.ConsulName(sv.Name),
			PortLabel:  "http",
			// Consul only returns instances whose checks pass, so the edge never
			// routes to an unhealthy instance (Nomad service discovery would).
			Provider: "consul",
			Tags:     tags,
			Checks:   checks,
		}}
		tg.Services = append(tg.Services, extraPortServices(a, &sv)...)
	} else if sv.Check != nil {
		// A worker with a command check: a Consul service without a port
		// or the edge's tag carries the script check.
		tg.Services = []*api.Service{{
			Name:     a.ConsulName(sv.Name),
			Provider: "consul",
			Checks:   []api.ServiceCheck{healthCheck(&sv)},
		}}
	} else {
		// A worker has no check: healthy once it has run for a while.
		tg.Update.HealthCheck = ptr("task_states")
	}
	addMetrics(a, &sv, tg, task)

	if t := appEnvTemplate(a, sv.Name); t != nil {
		task.Templates = []*api.Template{t}
	}
	if links := a.ServiceLinks(sv.Name); len(links) > 0 {
		task.Templates = append(task.Templates, linksTemplate(a, links, LinkPath(a.ID, sv.Name)))
		consulReader(task)
		stableLinks(task, links)
	}
	addAddrs(task, a.ServiceAddrs(sv.Name), LinkPath(a.ID, sv.Name))
	pullAuth(task, a.ID, sv.Name)
	addFiles(a, &sv, task)
	if len(sv.Volumes) > 0 {
		if sv.OneWriter() { // no canary, the old instance stops before the new starts
			tg.Update.Canary, tg.Update.AutoPromote = ptr(0), ptr(false)
		}
		tg.Volumes = map[string]*api.VolumeRequest{}
		for _, v := range sv.Volumes {
			if v.Shared() {
				tg.Volumes[v.Name] = csiRequest(v.Name, a.VolumeName(sv.Name, v.Name), false)
				task.VolumeMounts = append(task.VolumeMounts, volumeMount(v))
				continue
			}
			tg.Volumes[v.Name] = &api.VolumeRequest{
				Name: v.Name, Type: "host", Source: a.VolumeSource(sv.Name, v),
				AccessMode: volumeAccessMode(a, sv.Name, v), AttachmentMode: "file-system",
			}
			task.VolumeMounts = append(task.VolumeMounts, volumeMount(v))
		}
	}
	if sv.Staged() && !sv.OneWriter() {
		// New instances wait for a promote (by hand or server/canary.go):
		// one (canary) or as many as run (blue_green).
		n := 1
		if sv.Deploy.Strategy == app.StrategyBlueGreen {
			n = max(sv.Count, 1)
		}
		tg.Update.Canary, tg.Update.AutoPromote = ptr(n), ptr(false)
	}
	if sv.Autoscale != nil && !sv.OneWriter() {
		tg.Scaling = scaling(a, &sv)
	}
	if sc, ok := a.Scheduled[sv.Name]; ok {
		// The schedule entry in force (app/schedule.go): a count, or the
		// autoscaler's bounds; off is no instance and the autoscaler off.
		switch {
		case sc.Off():
			tg.Count = ptr(0)
			tg.Update.Canary, tg.Update.AutoPromote = ptr(0), ptr(false)
			if tg.Scaling != nil {
				tg.Scaling.Min, tg.Scaling.Enabled = ptr(int64(0)), ptr(false)
			}
		case tg.Scaling != nil:
			tg.Scaling.Min, tg.Scaling.Max = ptr(int64(sc.Min)), ptr(int64(sc.Max))
			tg.Count = ptr(max(sc.Min, min(*tg.Count, sc.Max)))
		default:
			tg.Count = ptr(sc.Count)
			if tg.Update.Canary != nil && *tg.Update.Canary > 0 && sv.Deploy != nil && sv.Deploy.Strategy == app.StrategyBlueGreen {
				tg.Update.Canary = ptr(sc.Count)
			}
		}
	}
	if a.Asleep(sv.Name) || a.RestoringService(sv.Name) || a.IsPaused() {
		// Asleep, its volumes being restored, or the app paused: no
		// instance, the autoscaler off until it wakes.
		tg.Count = ptr(0)
		tg.Update.Canary, tg.Update.AutoPromote = ptr(0), ptr(false)
		if tg.Scaling != nil {
			tg.Scaling.Min, tg.Scaling.Enabled = ptr(int64(0)), ptr(false)
		}
	}
	tg.Tasks = sidecarTasks(a, &sv, task)
	if st := seedTask(a, &sv); st != nil && len(sv.Volumes) > 0 {
		tg.Tasks = append([]*api.Task{st}, tg.Tasks...)
	}
	if len(startDependencies(a, &sv)) > 0 {
		// The waiter may take the whole start timeout, and the service
		// still needs its own after it.
		wait := startTimeout(a, &sv)
		tg.Tasks = append([]*api.Task{dependsTask(a, &sv, wait)}, tg.Tasks...)
		tg.Update.HealthyDeadline = ptr(*tg.Update.HealthyDeadline + wait)
		tg.Update.ProgressDeadline = ptr(max(*tg.Update.ProgressDeadline, *tg.Update.HealthyDeadline+5*time.Minute))
	}
	return tg
}

// appEnvTemplate renders the app's env into a task of service svc (nil:
// the app has none).
func appEnvTemplate(a *app.App, svc string) *api.Template {
	if a.DerivedEnv() && a.Resolved != nil {
		// The resolved env (groups merged, references replaced) is written by
		// the control plane as JSON into the service's own variable, next to
		// the link passwords (a task reads only its job's, group's and task's
		// paths; the app's own path keeps the env as the user wrote it).
		return &api.Template{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar %q }}{{ with (index . %q).Value }}{{ range $k, $v := parseJSON . }}{{ $k }}={{ $v | toJSON }}
{{ end }}{{ end }}{{ end }}`, LinkPath(a.ID, svc), ResolvedEnvKey)),
			DestPath:   ptr("secrets/app.env"),
			Envvars:    ptr(true),
			ChangeMode: ptr("noop"), // rollout is driven by flotila.envref in meta
		}
	}
	if len(a.Env) > 0 {
		// Env lives in nomad/jobs/<id>; workload identity grants every task of
		// the job access, so secrets never appear in the job spec.
		return &api.Template{
			EmbeddedTmpl: ptr(fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
{{ end }}{{ end }}`, a.ID)),
			DestPath:   ptr("secrets/app.env"),
			Envvars:    ptr(true),
			ChangeMode: ptr("noop"), // rollout is driven by flotila.env in meta
		}
	}
	return nil
}

// CronGroup is the task group of a cron job; its links live in
// LinkPath(CronJobID, CronGroup).
const CronGroup = "cron"

// Dispatch meta of a cron entry without a schedule: the upstream entry and
// run that started it (cron chains).
const (
	CronAfterRunMeta   = "flotila_after_run"
	CronAfterEntryMeta = "flotila_after_entry"
)

// CronJob renders one cron entry of an app: a periodic batch job in the
// app's namespace running the app's image. Its env is a copy of the app's
// in nomad/jobs/<cron job> (a job can only read its own variables); the
// control plane writes that copy and the link passwords (store.PutCronVars).
// A run is not retried: a failed run is reported and the next one starts
// on schedule.
func CronJob(a *app.App, c app.Cron) *api.Job {
	id := app.CronJobID(a.ID, c.Name)
	job := api.NewBatchJob(id, id, "", 50)
	job.Datacenters = []string{"*"}
	batchPool(job, a)
	job.Meta = map[string]string{
		"flotila": "cron", "flotila.app": a.ID, "flotila.cron": c.Name,
		"flotila.project": a.Project, "flotila.environment": a.Environment,
	}
	if len(c.After) > 0 {
		// the entries it runs after (server/cronchain.go reads it)
		job.Meta["flotila.after"] = c.AfterSpec()
	}
	if c.Scheduled() {
		pc := &api.PeriodicConfig{
			Enabled:         ptr(!c.Suspended),
			Spec:            ptr(c.Schedule),
			SpecType:        ptr("cron"),
			ProhibitOverlap: ptr(true),
		}
		if c.TimeZone != "" {
			pc.TimeZone = ptr(c.TimeZone)
		}
		job.AddPeriodicConfig(pc)
	} else {
		// No schedule: runs only when dispatched after an upstream entry
		// (or by "run now"); the dispatch says which run started it.
		job.ParameterizedJob = &api.ParameterizedJobConfig{
			Payload:      "forbidden",
			MetaOptional: []string{CronAfterRunMeta, CronAfterEntryMeta},
		}
	}
	tg := api.NewTaskGroup(CronGroup, 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	task := api.NewTask("app", "docker").SetConfig("image", a.ImageRef())
	entry := c.Entrypoint
	if entry == nil {
		entry = a.BatchEntrypoint()
	}
	setBatchCommand(task, a.ShellEntrypoint, entry, c.Command)
	task.Resources = &api.Resources{CPU: ptr(c.CPU), MemoryMB: ptr(c.MemoryMB)}
	if len(a.RunEnv()) > 0 {
		task.Templates = []*api.Template{{
			EmbeddedTmpl: ptr(ownVar(id)),
			DestPath:     ptr("secrets/app.env"),
			Envvars:      ptr(true),
		}}
	}
	if len(a.Links()) > 0 {
		task.Templates = append(task.Templates, linkTemplate(a, LinkPath(id, CronGroup)))
		consulReader(task)
		stableLinks(task, a.Links())
	}
	addAddrs(task, a.AppAddrs(), LinkPath(id, CronGroup))
	pullAuth(task, id, CronGroup)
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
	if b.Kind == app.BackupVolumes {
		panic("render: volume backups need the volumes' locations: VolumeBackupJob")
	}
	bj := newBackup(BackupJobID(a.ID), a.ID, b.Schedule)
	backupPath := "/alloc/data"
	switch b.Kind {
	case "postgres":
		bj.dump("postgres:17-alpine", `pg_dump --no-owner -Fc "$SOURCE" -f /alloc/data/dump.pgc`, "")
	case "volume":
		// Host path mounted read-only; requires docker plugin volumes.enabled.
		backupPath = "/data"
		bj.restic.SetConfig("volumes", []string{b.Source + ":/data:ro"})
	}
	return bj.finish(backupPath, b.KeepDaily)
}

// repoCreds renders the restic repository settings (system namespace
// nomad/jobs, readable by every job there).
const repoCreds = `{{ if nomadVarExists "nomad/jobs" }}{{ with nomadVar "nomad/jobs" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
{{ end }}{{ end }}{{ end }}`

// ownVar renders the job's own variable nomad/jobs/<id>.
func ownVar(id string) string {
	return fmt.Sprintf(`{{ with nomadVar "nomad/jobs/%s" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
{{ end }}{{ end }}`, id)
}

const resticImage = "restic/restic:0.17.3"

// CopyRepoEnv switches restic to the cluster's second repository: the
// COPY_* keys the control plane copies into the job's own variable. S3
// keys and region of its own when set, else the first repository's.
const CopyRepoEnv = `[ -n "$COPY_RESTIC_REPOSITORY" ] || { echo "flotila: no second repository is configured" >&2; exit 1; }; ` +
	`export RESTIC_REPOSITORY="$COPY_RESTIC_REPOSITORY" RESTIC_PASSWORD="$COPY_RESTIC_PASSWORD"; ` +
	`if [ -n "$COPY_AWS_ACCESS_KEY_ID" ]; then export AWS_ACCESS_KEY_ID="$COPY_AWS_ACCESS_KEY_ID" AWS_SECRET_ACCESS_KEY="$COPY_AWS_SECRET_ACCESS_KEY"; fi; ` +
	`if [ -n "$COPY_AWS_DEFAULT_REGION" ]; then export AWS_DEFAULT_REGION="$COPY_AWS_DEFAULT_REGION"; fi; `

// optVar renders the job's own variable when it exists.
func optVar(id string) string {
	return fmt.Sprintf(`{{ if nomadVarExists "nomad/jobs/%[1]s" }}{{ with nomadVar "nomad/jobs/%[1]s" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
{{ end }}{{ end }}{{ end }}`, id)
}

// NodeTag prefixes the snapshot tag naming the node a backup ran on; a host
// path can only be restored there.
const NodeTag = "flotila-node="

// backup assembles a periodic dump + restic job in the system namespace.
type backup struct {
	job    *api.Job
	tg     *api.TaskGroup
	restic *api.Task
	tag    string
	creds  string // template: repository creds + this job's own variable
	also   string // more restic commands before the prune
}

func newBackup(id, tag, schedule string) *backup {
	job := api.NewBatchJob(id, id, "", PriorityPlatform)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "backup", "flotila.app": tag}
	job.AddPeriodicConfig(&api.PeriodicConfig{
		Enabled:         ptr(true),
		Spec:            ptr(schedule),
		SpecType:        ptr("cron"),
		ProhibitOverlap: ptr(true),
	})
	tg := api.NewTaskGroup("backup", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(2), Mode: ptr("fail"), Delay: ptr(30 * time.Second)}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	b := &backup{job: job, tg: tg, tag: tag, creds: repoCreds + ownVar(id)}
	b.restic = api.NewTask("restic", "docker").
		SetConfig("image", resticImage).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"})
	b.restic.Templates = b.templates("")
	burst(b.restic, 200, 512)
	return b
}

// consulReader marks a task whose templates look up Consul services. With
// Consul ACLs on, Nomad gives such a task a Consul token (workload identity,
// the servers' consul.task_identity); a template in a task without the
// consul block gets no token at all. Without Consul ACLs it changes nothing.
func consulReader(t *api.Task) {
	t.Consul = &api.Consul{}
}

func (b *backup) templates(extra string) []*api.Template {
	return []*api.Template{{
		EmbeddedTmpl: ptr(b.creds + extra),
		DestPath:     ptr("secrets/backup.env"),
		Envvars:      ptr(true),
	}}
}

// dump adds the prestart task writing into /alloc/data. extra is appended to
// its env template (e.g. a Consul service lookup for the address).
func (b *backup) dump(image, script, extra string) {
	t := api.NewTask("dump", "docker").
		SetConfig("image", image).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript("set -e; "+script)).
		SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: false})
	t.Templates = b.templates(extra)
	if extra != "" {
		consulReader(t)
	}
	t.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(256)}
	b.tg.Tasks = append(b.tg.Tasks, t)
}

func (b *backup) finish(path string, keep int) *api.Job {
	return b.finishPolicy(path, fmt.Sprintf("--keep-daily %d", keep), false)
}

// finishPolicy adds the restic task: backup, the extra commands, forget
// with the retention policy; with copy, the same backup into the second
// repository (CopyRepoEnv) with the same retention. A second restic
// backup rather than restic copy: each repository keeps its own
// credentials (restic copy reads both with one set of S3 keys).
func (b *backup) finishPolicy(path, policy string, copy bool) *api.Job {
	init := `restic cat config >/dev/null 2>&1 || restic init; `
	tags := fmt.Sprintf(`--host flotila --tag %[1]s --tag "`+NodeTag+`$NODE" %[2]s`, b.tag, path)
	run := init + `restic backup ` + tags + `; `
	forget := fmt.Sprintf(`restic forget --host flotila --tag %s %s `+KeepPinned+` --prune`, b.tag, policy)
	script := `set -e; ` + ResticLocks + init + StatsBackup(tags) + b.also + forget
	if copy {
		script += `; echo "flotila: copying to the second repository"; (` + CopyRepoEnv + run + forget + `)`
	}
	b.restic.SetConfig("args", batchScript(script))
	b.restic.Env = map[string]string{"NODE": "${node.unique.name}"}
	b.tg.Tasks = append(b.tg.Tasks, b.restic)
	b.job.TaskGroups = []*api.TaskGroup{b.tg}
	return b.job
}

// --quiet: no progress lines (JSON mode prints them 60 times a second
// even without a terminal); the summary is printed anyway.
//
// BackupStatsMark starts the line a backup prints with restic's summary
// of the snapshot (JSON: total_bytes_processed, data_added,
// total_files_processed, total_duration), read by the backup-stats loop
// (server/backupstats.go) for the backup_anomaly alert.
const BackupStatsMark = "flotila-backup-stats "

// StatsBackup is a restic backup with args that prints its summary after
// BackupStatsMark: the JSON output goes to a file outside the backed-up
// paths, errors still to stderr, and a failed backup still fails the
// script (set -e); no summary line is no failure.
func StatsBackup(args string) string {
	return `restic backup --json --quiet ` + args + ` >/tmp/flotila-backup.json; ` +
		`grep '"message_type":"summary"' /tmp/flotila-backup.json | tail -n 1 | sed 's/^/` + BackupStatsMark + `/' || true; `
}

// BuildJobID is the per-app build job; each build is a new job version.
func BuildJobID(appName string) string { return "flotila-build-" + appName }

// BuildPushAuthPath is the build task's own variable: REGISTRY_AUTH for
// the managed registry.
func BuildPushAuthPath(appName string) string {
	return "nomad/jobs/" + BuildJobID(appName) + "/build/build"
}

// BuildSecretsPath is the build task group's variable: the values of
// source.build_secrets, copied from the app's env when a build starts
// (the build job cannot read the app's own variable).
func BuildSecretsPath(appName string) string {
	return "nomad/jobs/" + BuildJobID(appName) + "/build"
}

// BuildSecretsDir is where the build task finds one file per build secret.
const BuildSecretsDir = "/secrets/build"

// BuildOpts configures where builds push.
type BuildOpts struct {
	Registry    string // host[:port][/prefix], e.g. registry.internal:5000
	Insecure    bool   // plain-HTTP registry
	HostNetwork bool   // run BuildKit in the host network (dev, or registry on localhost)
	// NoCache: this build imports no cache (a rebuild from scratch); it
	// still exports a fresh one unless the app turned the cache off.
	NoCache bool
	// CacheFrom: an app whose cache the build imports besides its own (a
	// preview's first build starts from its source app's layers).
	CacheFrom string
	// By: the user who started the build (job meta flotila.by; "" for
	// pushes and loops). The build's events (and the deploy that follows)
	// name them, for their desktop notifications (#800).
	By string
	// ScanBase: the commit of the app's last build whose secret scan was
	// clean: the scan reads only files changed since then ("" all files).
	ScanBase string
	// CPU and MemoryMB: what the build reserves (0: BuildCPU and
	// BuildMemoryMB). It may use up to BuildMemoryMB whatever it reserves.
	CPU, MemoryMB int
	// Archs: the build must run on a node of one of these architectures
	// (nil: any); PreferArch: it rather runs on one of this.
	Archs      []string
	PreferArch string
	// Pool: the node pool the build runs in ("": the default one).
	Pool string
}

// A build's size: the full reservation, and the least it is given where a
// full one fits nowhere.
const (
	BuildCPU         = 1000
	BuildMemoryMB    = 2048
	BuildMinCPU      = 100
	BuildMinMemoryMB = 256
)

// CacheTag is the build registry tag holding an app's BuildKit cache.
const CacheTag = "buildcache"

// CacheRef is the registry ref of an app's build cache.
func (o BuildOpts) CacheRef(appName string) string {
	return strings.TrimSuffix(o.Registry, "/") + "/" + appName + ":" + CacheTag
}

// cacheMode is the build's cache use, in the job meta flotila.cache:
// "registry" (import and export), "fresh" (export only) or "off".
func cacheMode(g *app.GitSource, o BuildOpts) string {
	switch {
	case !g.CacheOn():
		return "off"
	case o.NoCache:
		return "fresh"
	}
	return "registry"
}

// cacheFlags are buildctl's flags for the cache mode: a registry cache
// with every intermediate layer (mode=max) as an OCI image manifest, which
// any OCI registry (zot included) stores.
// The caches of from are imported too.
func cacheFlags(mode, ref string, insecure bool, from ...string) string {
	if mode == "off" {
		return ""
	}
	sec := ""
	if insecure {
		sec = ",registry.insecure=true"
	}
	f := "--export-cache type=registry,ref=" + ref + ",mode=max,image-manifest=true,oci-mediatypes=true,ignore-error=true" + sec
	if mode == "registry" {
		for _, r := range append([]string{ref}, from...) {
			f += " --import-cache type=registry,ref=" + r + sec
		}
	}
	return f
}

// ImageFor is the image a build produces.
func (o BuildOpts) ImageFor(appName, buildID string) string {
	return strings.TrimSuffix(o.Registry, "/") + "/" + appName + ":" + buildID
}

// BuildJob renders a one-shot BuildKit (rootless, daemonless) build that
// clones <repo>#<ref> and pushes the image. The flotila.image meta tells the
// reconciler what to deploy once the job completes.
func BuildJob(a *app.App, buildID, ref string, o BuildOpts) *api.Job {
	return buildJob(a, buildID, ref, "", o)
}

// UploadBuildJob renders a build of an uploaded source (flotila deploy in
// a directory): the job downloads the tar.gz from url (the control plane
// replica that took the upload; the URL holds a one-time token) instead of
// cloning. ref names the upload ("upload:<sha256 prefix>").
func UploadBuildJob(a *app.App, buildID, ref, url string, o BuildOpts) *api.Job {
	return buildJob(a, buildID, ref, url, o)
}

func buildJob(a *app.App, buildID, ref, upload string, o BuildOpts) *api.Job {
	id := BuildJobID(a.ID)
	image := o.ImageFor(a.ID, buildID)
	job := api.NewBatchJob(id, id, "", 60)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{
		"flotila":       "build",
		"flotila.app":   a.ID,
		"flotila.build": buildID,
		"flotila.ref":   ref,
		"flotila.image": image,
		"flotila.cache": cacheMode(a.Source, o),
	}
	if a.Source != nil && strings.TrimLeft(a.Source.ConfigPath, "/") != "" {
		// The build prints this file (RepoConfigMark): the control plane
		// applies it before deploying, see app.ApplyRepoConfig.
		job.Meta["flotila.config"] = strings.TrimLeft(a.Source.ConfigPath, "/")
	}
	if o.By != "" {
		job.Meta["flotila.by"] = o.By
	}
	if ps := a.BuildPlatforms(); len(ps) > 0 {
		job.Meta["flotila.platforms"] = strings.Join(ps, ",")
	}

	if o.Pool != "" && o.Pool != app.DefaultPool {
		job.NodePool = ptr(o.Pool)
		job.Meta["flotila.pool"] = o.Pool
	}
	if c := archsConstraint(o.Archs); c != nil {
		job.Constraints = append(job.Constraints, c)
	}
	if o.PreferArch != "" {
		job.Affinities = append(job.Affinities, &api.Affinity{LTarget: "${attr.cpu.arch}", Operand: "=", RTarget: o.PreferArch, Weight: ptr(int8(100))})
	}
	tg := api.NewTaskGroup("build", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}

	output := "type=image,name=" + image + ",push=true"
	if o.Insecure {
		output += ",registry.insecure=true"
	}
	var cacheFrom []string
	if o.CacheFrom != "" {
		cacheFrom = append(cacheFrom, o.CacheRef(o.CacheFrom))
	}
	script := buildScript(a.Source, ref, upload, image, output, cacheFlags(job.Meta["flotila.cache"], o.CacheRef(a.ID), o.Insecure, cacheFrom...),
		secretScanStep(a.Source, o.ScanBase, upload != ""))
	if m := a.Source.SecretScanMode(); m != app.SecretScanOff {
		job.Meta["flotila.secret_scan"] = m
		job.Meta["flotila.secret_scan_config"] = a.Source.SecretScanConfig()
	}

	task := api.NewTask("build", "docker").
		SetConfig("image", "moby/buildkit:v0.18.2-rootless").
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript(literal(script))).
		SetConfig("security_opt", []string{"seccomp=unconfined", "apparmor=unconfined"})
	if o.HostNetwork {
		task.SetConfig("network_mode", "host")
	}
	task.Env = map[string]string{
		// The image declares its data directory a volume, and Nomad 2 leaves
		// a removed container's anonymous volumes (1-2 GB a build) behind:
		// the data goes to the allocation, and bk (buildScript) removes it.
		"BUILDKITD_FLAGS": "--root=" + buildkitRoot + " --oci-worker-no-process-sandbox",
		"DOCKER_CONFIG":   "/secrets/docker",
		"FLOTILA_NODE":    "${node.unique.name}", // named in the build's messages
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
			// the task's own variable (the managed registry's login, written
			// by flotila) or else in nomad/jobs of the system namespace,
			// rendered as a docker config.
			EmbeddedTmpl: ptr(fmt.Sprintf(`{"auths":{ {{- if nomadVarExists %[2]q }}{{ with nomadVar %[2]q }}{{ range .Tuples }}{{ if eq .K "REGISTRY_AUTH" }}%[1]q:{"auth":{{ .V | toJSON }}}{{ end }}{{ end }}{{ end }}{{ else if nomadVarExists "nomad/jobs" }}{{ with nomadVar "nomad/jobs" }}{{ range .Tuples }}{{ if eq .K "REGISTRY_AUTH" }}%[1]q:{"auth":{{ .V | toJSON }}}{{ end }}{{ end }}{{ end }}{{ end -}} }}`, registryHost, BuildPushAuthPath(a.ID))),
			DestPath:     ptr("secrets/docker/config.json"),
		},
	}
	task.Templates = append(task.Templates, buildSecretTemplates(a)...)
	if upload == "" {
		task.Templates = append(task.Templates, sshTemplates(a)...)
	}
	tg.Tasks = []*api.Task{task}
	job.TaskGroups = []*api.TaskGroup{tg}
	SizeBuild(job, cmp.Or(o.CPU, BuildCPU), cmp.Or(o.MemoryMB, BuildMemoryMB))
	return job
}

// SizeBuild sets what a build's job reserves. It may use up to
// BuildMemoryMB whatever it reserves.
func SizeBuild(job *api.Job, cpu, mem int) {
	task := job.TaskGroups[0].Tasks[0]
	delete(task.Config, "memory_hard_limit")
	if mem < BuildMemoryMB {
		task.SetConfig("memory_hard_limit", BuildMemoryMB)
	}
	task.Resources = &api.Resources{CPU: ptr(cpu), MemoryMB: ptr(mem)}
}

// buildkitRoot is where a build's BuildKit keeps its data.
const buildkitRoot = "/alloc/data/buildkit"

// Build log lines carrying the repository's config file (source.config_path).
const (
	RepoConfigMark = "flotila-config: "
	// CommitTimeMark starts the build log line with the commit's time
	// (Unix seconds), for lead time (server/dora.go).
	CommitTimeMark = "flotila-commit-time: "
	RepoConfigNone = "flotila-config-none"
	// BuildInputMark starts the build log line naming the builder and the
	// sha256 of its input (the Dockerfile or Railpack's plan), for the
	// build's provenance (server/provenance.go).
	BuildInputMark = "flotila-build-input: "
	// DockerfileMark starts the line with the build's Dockerfile (base64),
	// BaseImageMark a line with an image of a Railpack plan: the base
	// images the control plane records (server/baseupdates.go).
	DockerfileMark = "flotila-dockerfile: "
	BaseImageMark  = "flotila-base: "
)

// Railpack builds apps without a Dockerfile: the CLI (checksum-pinned
// release) writes a build plan, its BuildKit frontend turns it into an image.
const (
	RailpackVersion = "0.43.0"
	railpackAMD64   = "248a8f60f36854aabed6124113631078a802de3461660855fc4de9c26065c1fb"
	railpackARM64   = "732ece14eb4f4676a43ebba19431f954edf7b130acb76159ef0f2ff86ac42ac9"
)

// buildScript clones the source at ref (with GIT_TOKEN when set), or
// downloads the uploaded one, picks the builder (auto: the Dockerfile if the
// context has one, Railpack otherwise) and runs BuildKit with the local
// context.
func buildScript(g *app.GitSource, ref, upload, image, output, cache, scan string) string {
	builder := g.Builder
	if builder == "" { // records from before builders
		builder = app.BuilderAuto
	}
	staticB64 := ""
	if g.Static != nil {
		staticB64 = base64.StdEncoding.EncodeToString([]byte(StaticDockerfile(g.Static)))
	}
	ctx := "$W/src"
	if c := strings.Trim(g.Context, "/"); c != "" && c != "." {
		ctx += "/" + c
	}
	sshSetup := ""
	if g.SSH() {
		// Git over SSH: the deploy key and the pinned host keys; a host
		// key that changed fails the fetch ("Host key verification
		// failed", explained by the build's explanation).
		sshSetup = `[ -s ` + SSHDir + `/key ] || { echo "flotila: the app's deploy key is missing (flotila apps deploy-key)"; exit 1; }
[ -s ` + SSHDir + `/known_hosts ] || { echo "flotila: no pinned host key for the repository (flotila apps deploy-key -pin)"; exit 1; }
export GIT_SSH_COMMAND='` + sshCommand + `'
echo "flotila: git over SSH with the app's deploy key"
`
	}
	fetch := sshSetup + fmt.Sprintf(`AUTH=""
[ -n "$GIT_TOKEN" ] && AUTH="Authorization: Basic $(printf '%%s:%%s' "${GIT_USER:-x-access-token}" "$GIT_TOKEN" | base64 | tr -d '\n')"
g() { if [ -n "$AUTH" ]; then git -c "http.extraHeader=$AUTH" "$@"; else git "$@"; fi; }
git init -q "$W/src" && cd "$W/src"
git remote add origin '%[1]s'
g fetch -q --depth 1 origin '%[2]s'
git checkout -q FETCH_HEAD
[ -f .gitmodules ] && g submodule update -q --init --recursive --depth 1
echo "flotila: commit $(git rev-parse HEAD)"
echo "%[3]s$(git log -1 --format=%%ct)"`, g.CloneURL(), ref, CommitTimeMark)
	if upload != "" {
		// No git token: the context is what was uploaded.
		fetch = fmt.Sprintf(`unset GIT_TOKEN
mkdir "$W/src" && cd "$W/src"
wget -q -O "$W/src.tar.gz" '%[1]s'
tar -xzf "$W/src.tar.gz" && rm "$W/src.tar.gz"
echo "flotila: uploaded source %[2]s"`, upload, ref)
	}
	if cp := strings.TrimLeft(g.ConfigPath, "/"); cp != "" {
		// The repository's config file goes to the build log (one line,
		// base64) for the control plane to apply; see app.ApplyRepoConfig.
		fetch += fmt.Sprintf(`
if [ -f '%[1]s' ]; then
  [ "$(wc -c < '%[1]s')" -le %[2]d ] || { echo "flotila: %[1]s is larger than %[3]d KiB"; exit 1; }
  echo "%[4]s$(base64 < '%[1]s' | tr -d '\n')"
else
  echo "%[5]s"
fi`, cp, app.MaxRepoConfig, app.MaxRepoConfig>>10, RepoConfigMark, RepoConfigNone)
	}
	return fmt.Sprintf(`set -e
echo "flotila: building %[1]s"
# up: whether the registry answers (401 counts: it asks for the login).
up() { o=$(wget -q -T 5 -O /dev/null '%[21]s' 2>&1) && return 0; case "$o" in *" 40"[1345]*) return 0 ;; esac; return 1; }
# buildctl, again when the push failed because the registry was away (it
# moves to another node when its own dies; the steps built stay cached),
# then BuildKit's data removed (in its user namespace: the files belong to
# mapped users).
bk() {
  n=0
  while :; do
    n=$((n+1))
    { { rc=0; buildctl-daemonless.sh "$@" || rc=$?; echo "$rc" > "$W/rc"; } 2>&1 >&3 | tee "$W/bk.log" >&2; } 3>&1
    rc=$(cat "$W/rc")
    [ "$rc" != 0 ] && [ "$n" -lt 3 ] || break
    grep 'failed to push' "$W/bk.log" | grep -qE ': 50[0234] |connection refused|connection reset|no route to host|i/o timeout|deadline exceeded|EOF' || break
    echo "flotila: the build registry does not answer, waiting for it (up to 5 minutes)"
    i=0; until up || [ "$i" -ge 60 ]; do i=$((i+1)); sleep 5; done
    echo "flotila: pushing again"
  done
  rootlesskit rm -rf "%[20]s" >/dev/null 2>&1 || true
  exit "$rc"
}
W=$(mktemp -d)
%[2]s%[19]s
CTX="%[4]s"
B='%[5]s'
if [ "$B" = auto ]; then
  if [ -f "$CTX/%[6]s" ]; then B=dockerfile; else B=railpack; fi
fi
echo "flotila: builder $B"
# The Dockerfile goes to the log (one line, base64) for the base image
# updates (source.base_updates).
fdf() { if [ "$(wc -c < "$1")" -le 65536 ]; then echo "%[17]s$(base64 < "$1" | tr -d '\n')"; else echo "flotila: $1 is too large to record its base images"; fi; }
CACHE='%[12]s'
if [ -n "$CACHE" ]; then echo "flotila: build cache %[13]s"; else echo "flotila: build cache off"; fi
SECRET=""
[ -n "$GIT_TOKEN" ] && SECRET="--secret id=GIT_AUTH_TOKEN,env=GIT_TOKEN"
%[14]sif [ "$B" = static ]; then
  mkdir "$W/static"
  echo '%[11]s' | base64 -d > "$W/static/Dockerfile"
  echo "%[16]sstatic $(sha256sum "$W/static/Dockerfile" | cut -d' ' -f1)"
  fdf "$W/static/Dockerfile"
  bk build --progress=plain \
    --frontend dockerfile.v0 \
    --local "context=$CTX" --local "dockerfile=$W/static" \
    --output '%[7]s' $CACHE $SECRET "$@"
fi
if [ "$B" = dockerfile ]; then
  echo "%[16]sdockerfile $(sha256sum "$CTX/%[6]s" | cut -d' ' -f1)"
  [ -f "$CTX/%[6]s" ] && fdf "$CTX/%[6]s"
  bk build --progress=plain \
    --frontend dockerfile.v0 \
    --local "context=$CTX" --local "dockerfile=$CTX" \
    --opt 'filename=%[6]s' \
    --output '%[7]s' $CACHE $SECRET "$@"
fi
case "$(uname -m)" in
  x86_64) A=x86_64 S=%[9]s ;;
  aarch64|arm64) A=arm64 S=%[10]s ;;
  *) echo "flotila: railpack: unsupported architecture $(uname -m)"; exit 1 ;;
esac
F=railpack-v%[8]s-$A-unknown-linux-musl.tar.gz
wget -q -O "$W/$F" "https://github.com/railwayapp/railpack/releases/download/v%[8]s/$F"
echo "$S  $W/$F" | sha256sum -c -s -
tar -xzf "$W/$F" -C "$W" railpack
mkdir "$W/plan"
"$W/railpack" prepare "$CTX" --plan-out "$W/plan/railpack-plan.json"%[15]s
echo "%[16]srailpack $(sha256sum "$W/plan/railpack-plan.json" | cut -d' ' -f1)"
grep -o '"image": *"[^"]*"' "$W/plan/railpack-plan.json" | sed 's/.*"\([^"]*\)"$/\1/' | sort -u | sed 's/^/%[18]s/' || true
bk build --progress=plain \
  --frontend gateway.v0 \
  --opt source=ghcr.io/railwayapp/railpack-frontend:v%[8]s \
  --local "context=$CTX" --local "dockerfile=$W/plan" \
  --output '%[7]s' $CACHE $SECRET "$@"`, image, fetch, "", ctx, builder, g.Dockerfile, output,
		RailpackVersion, railpackAMD64, railpackARM64, staticB64, cache, cacheNote(cache),
		buildArgFlags(g)+platformFlags(g), railpackEnv(g), BuildInputMark, DockerfileMark, BaseImageMark, scan, buildkitRoot, registryPing(image, output))
}

// registryPing is the address that says whether the image's registry answers.
func registryPing(image, output string) string {
	scheme := "https://"
	if strings.Contains(output, "registry.insecure=true") {
		scheme = "http://"
	}
	host, _, _ := strings.Cut(image, "/")
	return scheme + host + "/v2/"
}

// cacheNote is the build log line's description of the cache flags.
func cacheNote(flags string) string {
	if strings.Contains(flags, "--import-cache") {
		return "from the registry (steps reused show CACHED)"
	}
	return "rebuilt from scratch, exported to the registry"
}

// edgeMeta is the Consul service meta the edge reads for a service's sites
// (deploy/jobs/edge.nomad.hcl): flotila_allow (CIDRs, space-separated),
// one flotila_auth_<n> per basic auth user ("user base64(bcrypt)"),
// flotila_maint (the maintenance message as HTML, app.PageHTML) with
// flotila_maint_allow, flotila_page_<code> (error page messages) and
// flotila_sleep (the service sleeps when idle), flotila_rate ("<requests>
// <window>") with flotila_rate_paths, flotila_waf ("<mode> <paranoia>")
// with flotila_waf_exclude (rule IDs), flotila_sso (flotila's sign-in
// in front, app.SignIn), flotila_hdr_<n> ("<op><name> <value>", op
// "" sets, "?" sets when the app sent none) with flotila_hdr_remove
// (names, space-separated; app.Headers), flotila_path (the service's
// prefix of its domains) with flotila_strip ("on": the prefix removed
// before the proxy), flotila_cors (the preflight max age; app.CORS) with
// flotila_cors_any ("on": any origin) or flotila_cors_origins_<n> (a
// regular expression's alternatives, joined with | by the edge),
// flotila_cors_methods, flotila_cors_headers, flotila_cors_expose (", "
// lists) and flotila_cors_credentials ("on"), flotila_redir_<n> and
// flotila_rw_<n> (path redirects and rewrites: space-separated tokens,
// app.Service.RouteRuleChunks), flotila_limits ("<max_body> <dial>
// <read> <write>", "-" for an unset one; app.Limits), flotila_mtls
// ("<mode> <hash>"; app.ClientAuth), flotila_geo ("allow|deny <CC>
// ..."; app.Geo). Nil without rules. The cache's
// flotila_cache and flotila_cache_exclude come later (stampCache): its
// version is a digest of the whole rendered job.
func edgeMeta(sv *app.Service) map[string]string {
	maint := sv.Maintenance != nil && sv.Maintenance.Enabled
	if len(sv.AllowIPs) == 0 && len(sv.BasicAuth) == 0 && !maint && len(sv.ErrorPages) == 0 && sv.SleepAfter == "" && sv.RateLimit == nil && sv.WAF == nil && sv.SignIn == nil && sv.Headers == nil && sv.Path == "" && sv.CORS == nil && len(sv.Redirects) == 0 && len(sv.Rewrites) == 0 && sv.Limits.Edge() == "" && sv.ClientAuth.Edge() == "" && sv.Geo.Edge() == "" {
		return nil
	}
	m := map[string]string{}
	if sv.Path != "" {
		m["flotila_path"] = sv.Path
		if sv.StripPrefix {
			m["flotila_strip"] = "on"
		}
	}
	var rm []string
	n := 0
	for _, op := range sv.Headers.Ops() {
		if op.Op == "-" {
			rm = append(rm, op.Name)
		} else {
			m[fmt.Sprintf("flotila_hdr_%d", n)] = op.Op + op.Name + " " + op.Value
			n++
		}
	}
	if len(rm) > 0 {
		m["flotila_hdr_remove"] = strings.Join(rm, " ")
	}
	if c := sv.CORS; c != nil {
		m["flotila_cors"] = strconv.Itoa(c.Age())
		if c.AnyOrigin() {
			m["flotila_cors_any"] = "on"
		}
		for i, ch := range c.OriginChunks() {
			m[fmt.Sprintf("flotila_cors_origins_%d", i)] = ch
		}
		m["flotila_cors_methods"] = strings.Join(c.AllowedMethods(), ", ")
		if len(c.Headers) > 0 {
			m["flotila_cors_headers"] = strings.Join(c.Headers, ", ")
		}
		if len(c.Expose) > 0 {
			m["flotila_cors_expose"] = strings.Join(c.Expose, ", ")
		}
		if c.Credentials {
			m["flotila_cors_credentials"] = "on"
		}
	}
	if l := sv.Limits.Edge(); l != "" {
		m["flotila_limits"] = l
	}
	if c := sv.ClientAuth.Edge(); c != "" {
		m["flotila_mtls"] = c
	}
	if g := sv.Geo.Edge(); g != "" {
		m["flotila_geo"] = g
	}
	rd, rw := sv.RouteRuleChunks()
	for i, c := range rd {
		m[fmt.Sprintf("flotila_redir_%d", i)] = c
	}
	for i, c := range rw {
		m[fmt.Sprintf("flotila_rw_%d", i)] = c
	}
	if rl := sv.RateLimit; rl != nil {
		m["flotila_rate"] = fmt.Sprintf("%d %s", rl.Requests, rl.Per)
		if len(rl.Paths) > 0 {
			m["flotila_rate_paths"] = strings.Join(rl.Paths, " ")
		}
	}
	if w := sv.WAF; w != nil {
		m["flotila_waf"] = fmt.Sprintf("%s %d", w.Mode, w.Level())
		if len(w.Exclude) > 0 {
			m["flotila_waf_exclude"] = w.ExcludeList()
		}
	}
	if sv.SignIn != nil {
		// Who may pass is the control plane's call (server/edgeauth.go).
		m["flotila_sso"] = "on"
	}
	if sv.SleepAfter != "" {
		// While no instance passes (it is waking up), the edge sends
		// requests to the control plane's waking page.
		m["flotila_sleep"] = sv.SleepAfter
	}
	if maint {
		msg := sv.Maintenance.Message
		if msg == "" {
			msg = app.DefaultMaintenanceMessage
		}
		m["flotila_maint"] = app.PageHTML(msg)
		if len(sv.Maintenance.AllowIPs) > 0 {
			m["flotila_maint_allow"] = strings.Join(sv.Maintenance.AllowIPs, " ")
		}
	}
	for code, msg := range sv.ErrorPages {
		m["flotila_page_"+code] = app.PageHTML(msg)
	}
	if len(sv.AllowIPs) > 0 {
		m["flotila_allow"] = strings.Join(sv.AllowIPs, " ")
	}
	for i, u := range sv.BasicAuth {
		m[fmt.Sprintf("flotila_auth_%d", i)] = u.User + " " + base64.StdEncoding.EncodeToString([]byte(u.PasswordHash))
	}
	return m
}

// OTelEnv is the OpenTelemetry env of a service while the cluster runs
// the trace collector (deploy/jobs/trace-collector.nomad.hcl, listening on
// each node's Docker bridge address). The app's own env wins (a template
// overrides the task's env): an app can send elsewhere, rename itself or
// turn the SDK off (OTEL_SDK_DISABLED=true).
func OTelEnv(a *app.App, service string) map[string]string {
	name := a.Name
	if service != "web" {
		name += "-" + service
	}
	return map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://${attr.driver.docker.bridge_ip}:4318",
		"OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf",
		"OTEL_SERVICE_NAME":           name,
		"OTEL_RESOURCE_ATTRIBUTES": fmt.Sprintf("flotila.project=%s,flotila.environment=%s,flotila.app=%s,flotila.service=%s,deployment.environment.name=%s",
			a.Project, a.Environment, a.Name, service, a.Environment),
	}
}

// ExtraPortLabel is the Nomad port label of an extra port (labels take
// letters, digits and underscores; names never hold "_", so it is unique).
func ExtraPortLabel(name string) string {
	return "x_" + strings.ReplaceAll(name, "-", "_")
}

// extraPortServices are the Consul services of the service's extra ports
// (app.ExtraPort): no check of their own (the service's covers the task),
// the edge's tags only for a port published at the edge, with the
// service's allow_ips.
func extraPortServices(a *app.App, sv *app.Service) []*api.Service {
	var out []*api.Service
	for _, ep := range sv.ExtraPorts {
		s := &api.Service{
			Name:      a.ExtraConsulName(sv.Name, ep.Name),
			PortLabel: ExtraPortLabel(ep.Name),
			Provider:  "consul",
			Tags:      []string{ExtraTag + ep.Name},
		}
		if ep.TCPPort > 0 || ep.UDPPort > 0 {
			s.Tags = append(s.Tags, Tag)
			if ep.TCPPort > 0 {
				s.Tags = append(s.Tags, TCPTag+strconv.Itoa(ep.TCPPort.Int()))
			}
			if ep.UDPPort > 0 {
				s.Tags = append(s.Tags, UDPTag+strconv.Itoa(ep.UDPPort.Int()))
			}
			if len(sv.AllowIPs) > 0 {
				s.Meta = map[string]string{"flotila_allow": strings.Join(sv.AllowIPs, " ")}
			}
		}
		out = append(out, s)
	}
	return out
}

// volumeMount mounts a service's volume. Read-only only in the app's task:
// the group's claim stays a writer's, the seed task fills the volume.
func volumeMount(v app.Volume) *api.VolumeMount {
	m := &api.VolumeMount{Volume: ptr(v.Name), Destination: ptr(v.Path)}
	if v.ReadOnly { // left out otherwise: jobs from before stay the same
		m.ReadOnly = ptr(true)
	}
	return m
}
