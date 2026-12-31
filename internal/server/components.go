package server

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
)

// Platform components: flotila's own Nomad jobs (deploy/jobs/*.nomad.hcl
// and the ones flotila renders itself). The Components page shows each
// one's state and what needs it, and removes the optional ones.

type componentDef struct {
	Key         string   `json:"key"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Job         string   `json:"job"`
	Namespace   string   `json:"namespace"`
	Needed      []string `json:"needed_for"`
	Docs        string   `json:"docs"`
	// Required: flotila does not work without it (not removable here).
	Required bool `json:"required,omitempty"`
	// ManagedOn: the page that installs and removes it ("" = this one).
	ManagedOn string `json:"managed_on,omitempty"`
	// Spec: the job file in the repository, for installing by hand.
	Spec string `json:"spec,omitempty"`
	// Installer: installed only by bootstrap.sh/install.sh (a namespace
	// the control plane cannot write in): neither installed, changed nor
	// removed here.
	Installer string `json:"installer,omitempty"`
	// Legacy: the namespace older releases ran the job in (read when the
	// job is not in Namespace; the page asks to move it).
	Legacy string `json:"-"`
}

var components = []componentDef{
	{Key: "control-plane", Title: "Control plane", Job: "flotila", Namespace: "default", Required: true,
		Description: "The API and this UI. Stateless; run two or more replicas.",
		Needed:      []string{"every change: deploys, builds, users, settings"}, Docs: "/guide/install", Spec: "deploy/jobs/flotila.nomad.hcl"},
	{Key: "edge", Title: "Edge", Job: "flotila-edge", Namespace: "default",
		Description: "Caddy on the nodes with meta flotila_edge=true: TLS certificates and routing for every domain.",
		Needed:      []string{"domains of apps", "status page domains", "TCP services"}, Docs: "/guide/edge", Spec: "deploy/jobs/edge.nomad.hcl"},
	{Key: "registry", Title: "Build registry", Job: "flotila-registry", Namespace: "default",
		Description: "Stores the images of git builds and uploaded directories (S3 storage, highly available).",
		Needed:      []string{"git builds", "deploys from a directory", "pull request previews"}, Docs: "/guide/builds", Spec: "deploy/jobs/registry.nomad.hcl"},
	{Key: "logs", Title: "Central logs", Job: "flotila-logs", Namespace: render.SystemNamespace,
		Description: "VictoriaLogs: keeps the output of every task for search.",
		Needed:      []string{"log search and live tail across apps"}, Docs: "/guide/logs", Spec: "deploy/jobs/logs.nomad.hcl"},
	{Key: "log-collector", Title: "Log collector", Job: "flotila-log-collector", Namespace: render.SystemNamespace,
		Description: "Vector on every node: ships the tasks' output to central logs.",
		Needed:      []string{"log search and live tail across apps"}, Docs: "/guide/logs", Spec: "deploy/jobs/log-collector.nomad.hcl"},
	{Key: "traces", Title: "Tracing", Job: "flotila-traces", Namespace: render.SystemNamespace,
		Description: "VictoriaTraces: keeps the apps' OpenTelemetry spans for search.",
		Needed:      []string{"trace search and the waterfall view"}, Docs: "/guide/tracing", Spec: "deploy/jobs/traces.nomad.hcl"},
	{Key: "trace-collector", Title: "Trace collector", Job: TraceCollectorJob, Namespace: render.SystemNamespace,
		Description: "OpenTelemetry Collector on every node: receives the apps' spans (OTLP) and sends them to tracing. While it runs, deploys set OTEL_EXPORTER_OTLP_ENDPOINT in every service.",
		Needed:      []string{"traces from apps (the OTEL_* env)"}, Docs: "/guide/tracing", Spec: "deploy/jobs/trace-collector.nomad.hcl"},
	{Key: "profiles", Title: "Continuous profiling", Job: ProfilesJob, Namespace: render.SystemNamespace,
		Description: "Pyroscope: keeps the apps' CPU and memory profiles for flame graphs. While it runs, deploys set PYROSCOPE_SERVER_ADDRESS in every service.",
		Needed:      []string{"flame graphs per app and service", "profiles from apps (the PYROSCOPE_* env)"}, Docs: "/guide/profiling", Spec: "deploy/jobs/profiles.nomad.hcl"},
	{Key: "autoscaler", Title: "Autoscaler and metrics", Job: "flotila-autoscaler", Namespace: render.SystemNamespace,
		Description: "Nomad Autoscaler with a small Prometheus that scrapes the nodes, the edge and the apps' own metrics.",
		Needed:      []string{"app autoscaling", "metrics history", "custom app metrics", "error_rate, latency_high and metric alerts"}, Docs: "/guide/app-autoscaling", Spec: "deploy/jobs/autoscaler.nomad.hcl"},
	{Key: "snapshots", Title: "Raft snapshots", Job: render.SnapshotJob, Namespace: render.OpsNamespace, Legacy: render.SystemNamespace,
		Installer:   "bootstrap.sh",
		Description: "Periodic snapshots of Nomad's state (all of flotila's data) to the backup repository with restic. bootstrap.sh installs it in flotila-ops, out of flotila's reach.",
		Needed:      []string{"disaster recovery"}, Docs: "/guide/disaster-recovery", Spec: "deploy/jobs/snapshot.nomad.hcl"},
	{Key: "shared-storage", Title: "Shared storage", Job: render.StorageCSIJob, Namespace: render.SystemNamespace, ManagedOn: "storage",
		Description: "Volumes that are not tied to a node, on JuiceFS: files in S3, metadata in a Postgres pair beside the cluster. Preview: apps cannot use them yet.",
		Needed:      []string{"shared volumes"}, Docs: "/guide/shared-storage"},
	{Key: "crowdsec", Title: "CrowdSec", Job: render.CrowdSecLAPIJob, Namespace: render.SystemNamespace, ManagedOn: "edge",
		Description: "Local API and agents on the edge nodes; the edge blocks the IPs it decides on.",
		Needed:      []string{"blocking attackers at the edge"}, Docs: "/guide/edge#crowdsec"},
}

func componentByKey(key string) (componentDef, bool) {
	i := slices.IndexFunc(components, func(c componentDef) bool { return c.Key == key })
	if i < 0 {
		return componentDef{}, false
	}
	return components[i], true
}

type componentView struct {
	componentDef
	Installed bool `json:"installed"`
	// Installable from the UI (a job file here; not required, not managed elsewhere).
	Installable bool `json:"installable"`
	// Update: what installing this release's job file would change in
	// the images (nil: up to date or unknown).
	Update     *componentUpdate `json:"update,omitempty"`
	Status     string           `json:"status,omitempty"` // Nomad's job status
	Type       string           `json:"type,omitempty"`   // service, system, batch
	Image      string           `json:"image,omitempty"`
	Version    string           `json:"version,omitempty"` // the image's tag
	JobVersion uint64           `json:"job_version"`
	Submitted  string           `json:"submitted,omitempty"`
	Desired    int              `json:"desired"`
	Running    int              `json:"running"`
	Failed     int              `json:"failed"` // allocations that failed or were lost in the current version
	Nodes      []string         `json:"nodes,omitempty"`
	Health     string           `json:"health"` // ok, degraded, down, missing, periodic
	Periodic   string           `json:"periodic,omitempty"`
	NextRun    string           `json:"next_run,omitempty"`
	LastRun    *lastRun         `json:"last_run,omitempty"`
	Error      string           `json:"error,omitempty"`
	// Warning: something to fix outside flotila (a job in its old place).
	Warning string `json:"warning,omitempty"`
	// Encryption of the Raft snapshots (the snapshots component only):
	// "age" (to Recipient, an age public key) or "none".
	Encryption string `json:"encryption,omitempty"`
	Recipient  string `json:"recipient,omitempty"`
}

type lastRun struct {
	Job    string `json:"job"`
	Status string `json:"status"` // succeeded, failed, running
	Time   string `json:"time"`
}

func (s *Server) componentState(c componentDef) componentView {
	v := componentView{componentDef: c, Health: "missing", Installable: componentFile(c) != ""}
	q := &api.QueryOptions{Namespace: c.Namespace, AllowStale: true}
	job, _, err := s.nomad.Jobs().Info(c.Job, q)
	if isNotFound(err) && c.Legacy != "" {
		// Not moved yet: shown where it runs, with what to do.
		q = &api.QueryOptions{Namespace: c.Legacy, AllowStale: true}
		if job, _, err = s.nomad.Jobs().Info(c.Job, q); err == nil {
			c.Namespace, v.Namespace = c.Legacy, c.Legacy
			v.Warning = legacyComponentWarning(c)
		}
	}
	if isNotFound(err) {
		return v
	} else if err != nil {
		v.Error, v.Health = err.Error(), "unknown"
		return v
	}
	v.Installed = true
	if c.Key == "snapshots" {
		v.Encryption, v.Recipient = snapshotEncryption(job)
	}
	v.Status, v.Type = deref(job.Status), deref(job.Type)
	v.JobVersion = deref(job.Version)
	if job.SubmitTime != nil {
		v.Submitted = time.Unix(0, *job.SubmitTime).UTC().Format(time.RFC3339)
	}
	if job.Stop != nil && *job.Stop {
		v.Health = "down"
		v.Status = "stopped"
	}
	for _, tg := range job.TaskGroups {
		if tg.Count != nil && v.Type != "system" {
			v.Desired += *tg.Count
		}
	}
	v.Image = mainImage(job)
	if v.Image != "" {
		if i := strings.LastIndex(v.Image, ":"); i > strings.LastIndex(v.Image, "/") {
			v.Version = v.Image[i+1:]
		}
	}
	if v.Installable {
		v.Update = s.componentUpdate(c, job)
	}
	if job.IsPeriodic() {
		v.Periodic = deref(job.Periodic.Spec)
		if len(job.Periodic.Specs) > 0 {
			v.Periodic = strings.Join(job.Periodic.Specs, ", ")
		}
		if next, err := job.Periodic.Next(time.Now().In(periodicLocation(job.Periodic))); err == nil && !next.IsZero() {
			v.NextRun = next.UTC().Format(time.RFC3339)
		}
		v.LastRun = s.lastPeriodicRun(c)
		v.Health = "periodic"
		if (v.LastRun != nil && v.LastRun.Status == "failed") || v.Warning != "" {
			v.Health = "degraded"
		}
		return v
	}
	allocs, _, err := s.nomad.Jobs().Allocations(c.Job, false, q)
	if err != nil {
		v.Error = err.Error()
	}
	if v.Type == "system" {
		allocs = newestPerNode(allocs, v.JobVersion)
	}
	nodes := map[string]bool{}
	for _, a := range allocs {
		if a.JobVersion != v.JobVersion {
			continue
		}
		switch a.ClientStatus {
		case "running":
			v.Running++
			nodes[cmp.Or(a.NodeName, a.NodeID[:min(8, len(a.NodeID))])] = true
		case "failed", "lost":
			v.Failed++
		}
		if v.Type == "system" && a.DesiredStatus == "run" {
			v.Desired++
		}
	}
	v.Nodes = slices.Sorted(maps.Keys(nodes))
	switch {
	case v.Health == "down":
	case v.Running == 0:
		v.Health = "down"
	case v.Running < v.Desired:
		v.Health = "degraded"
	default:
		v.Health = "ok"
	}
	return v
}

// newestPerNode keeps the newest instance of each group on each node: a
// failed one that Nomad replaced on its node stays listed as wanted.
func newestPerNode(allocs []*api.AllocationListStub, version uint64) []*api.AllocationListStub {
	newest := map[[2]string]*api.AllocationListStub{}
	for _, a := range allocs {
		k := [2]string{a.NodeID, a.TaskGroup}
		if a.JobVersion == version && (newest[k] == nil || a.CreateIndex > newest[k].CreateIndex) {
			newest[k] = a
		}
	}
	return slices.Collect(maps.Values(newest))
}

// legacyComponentWarning: a component found in the namespace an older
// release ran it in.
func legacyComponentWarning(c componentDef) string {
	if c.Key == "snapshots" {
		return "runs in " + c.Legacy + " with a Nomad management token in its variable, which the control plane can reach: run bootstrap.sh (or install.sh) of this release again to move it to " + render.OpsNamespace + " without the token"
	}
	return "runs in " + c.Legacy + ": install it again with this release's install.sh"
}

// snapshotJob is the Raft snapshot job, in flotila-ops or (not moved yet)
// in flotila-system.
func (s *Server) snapshotJob() (*api.Job, string, error) {
	j, _, err := s.nomad.Jobs().Info(render.SnapshotJob, &api.QueryOptions{Namespace: render.OpsNamespace, AllowStale: true})
	if isNotFound(err) {
		j, _, err = s.nomad.Jobs().Info(render.SnapshotJob, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
		return j, render.SystemNamespace, err
	}
	return j, render.OpsNamespace, err
}

// snapshotEncryption: how the Raft snapshot job stores its snapshots, from
// the meta install.sh renders ("age" and the recipient, else "none": an
// older job, or one installed without a recipient).
func snapshotEncryption(j *api.Job) (string, string) {
	if j.Meta["flotila.encryption"] == "age" && strings.HasPrefix(j.Meta["flotila.recipient"], "age1") {
		return "age", j.Meta["flotila.recipient"]
	}
	return "none", ""
}

func periodicLocation(p *api.PeriodicConfig) *time.Location {
	if p.TimeZone != nil && *p.TimeZone != "" {
		if l, err := time.LoadLocation(*p.TimeZone); err == nil {
			return l
		}
	}
	return time.UTC
}

// mainImage is the image of the job's first task that is not a helper (a
// prestart or poststop task), else of its first task.
func mainImage(job *api.Job) string {
	first := ""
	for _, tg := range job.TaskGroups {
		for _, t := range tg.Tasks {
			img, _ := t.Config["image"].(string)
			if img != "" && t.Lifecycle == nil {
				return img
			}
			first = cmp.Or(first, img)
		}
	}
	return first
}

// lastPeriodicRun is the newest child of a periodic component.
func (s *Server) lastPeriodicRun(c componentDef) *lastRun {
	kids, _, err := s.nomad.Jobs().List(&api.QueryOptions{Namespace: c.Namespace, Prefix: c.Job + "/periodic-", AllowStale: true})
	if err != nil || len(kids) == 0 {
		return nil
	}
	k := slices.MaxFunc(kids, func(a, b *api.JobListStub) int { return int(a.SubmitTime - b.SubmitTime) })
	r := &lastRun{Job: k.ID, Status: "running", Time: time.Unix(0, k.SubmitTime).UTC().Format(time.RFC3339)}
	if k.Status == "dead" {
		r.Status = "succeeded"
		if sum := k.JobSummary; sum != nil {
			for _, tg := range sum.Summary {
				if tg.Failed > 0 || tg.Lost > 0 {
					r.Status = "failed"
				}
			}
		}
	}
	return r
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// GET /api/components
func (s *Server) listComponents(w http.ResponseWriter, r *http.Request) {
	out := make([]componentView, len(components))
	done := make(chan struct{})
	for i, c := range components {
		go func() {
			out[i] = s.componentState(c)
			done <- struct{}{}
		}()
	}
	for range components {
		<-done
	}
	writeJSON(w, out)
}

// GET /api/components/{key}
func (s *Server) getComponent(w http.ResponseWriter, r *http.Request) {
	c, ok := componentByKey(r.PathValue("key"))
	if !ok {
		httpErr(w, 404, errors.New("no such component"))
		return
	}
	writeJSON(w, s.componentState(c))
}

// DELETE /api/components/{key}: stops and purges the component's job.
// Its variable (settings, credentials) stays, so installing it again
// picks them up.
func (s *Server) deleteComponent(w http.ResponseWriter, r *http.Request) {
	c, ok := componentByKey(r.PathValue("key"))
	if !ok {
		httpErr(w, 404, errors.New("no such component"))
		return
	}
	if c.Required {
		httpErr(w, 409, fmt.Errorf("%s cannot be removed here", strings.ToLower(c.Title)))
		return
	}
	if c.ManagedOn != "" {
		httpErr(w, 409, fmt.Errorf("%s is managed on the %s page", c.Title, c.ManagedOn))
		return
	}
	if c.Installer != "" {
		httpErr(w, 409, fmt.Errorf("%s is installed by %s in %s, which flotila cannot change", c.Title, c.Installer, c.Namespace))
		return
	}
	if err := s.purgeJob(c.Job, &api.WriteOptions{Namespace: c.Namespace}); err != nil {
		httpErr(w, 502, err)
		return
	}
	slog.Info("component removed", "component", c.Key, "job", c.Job, "user", who(r).Name)
	w.WriteHeader(http.StatusNoContent)
}
