package server

// Deploy failure explanations: why a deploy failed (or is stuck), in one
// line, with a hint and the last log lines. Read from Nomad's deployment,
// evaluations (placement), allocations and task events; nothing is stored.

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// explanation of a deployment; Kind "" means nothing is wrong (yet).
type explanation struct {
	Version uint64 `json:"version"`
	Status  string `json:"status"`         // the deployment's: running, failed, successful…; "" without one
	Kind    string `json:"kind,omitempty"` // node_down | placement | image_pull | stopped | oom | crash | depends_on | health_check | deadline | verify | verify_alert
	// Check: the failing health check's type (health_check): http, tcp,
	// grpc or command.
	Check   string   `json:"check,omitempty"`
	Service string   `json:"service,omitempty"`
	Reason  string   `json:"reason,omitempty"`
	Hint    string   `json:"hint,omitempty"`
	Logs    []string `json:"logs,omitempty"` // the last lines of the failing instance
	// AfterDeploy: the deployment succeeded; instances were lost later.
	AfterDeploy bool `json:"after_deploy,omitempty"`
	// NextTry: when Nomad starts a new instance (it waits longer after
	// each failure).
	NextTry *time.Time `json:"next_try,omitempty"`
	// Task: the sidecar, init or post_stop task that failed ("": the app's).
	Task string `json:"task,omitempty"`
	// Fix: the change that most likely repairs it (fixes.go).
	Fix   *quickFix `json:"fix,omitempty"`
	alloc string
	task  string
}

// explainLogLines is how many log lines an explanation carries.
const explainLogLines = 20

// explainApp: GET /api/apps/{name}/explain[?version=N] (the latest
// deployment without a version).
func (s *Server) explainApp(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, err)
		return
	}
	var version *uint64
	if v := r.URL.Query().Get("version"); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			httpErr(w, 400, fmt.Errorf("version: %v", err))
			return
		}
		version = &n
	}
	e, err := s.explain(a, version)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	if !who(r).can(scopeLogs) {
		e.Logs = nil // log lines need the logs scope (scopes.go)
	}
	writeJSON(w, e)
}

// explain reads the job's state for one version (nil: the job's latest
// deployment, or the current version without one) and fetches the logs.
func (s *Server) explain(a *app.App, version *uint64) (*explanation, error) {
	job, _, err := s.nomad.Jobs().Info(a.ID, nil)
	if err != nil {
		return nil, err
	}
	var dep *api.Deployment
	if version == nil {
		dep, _, _ = s.nomad.Jobs().LatestDeployment(a.ID, nil)
	} else {
		deps, _, err := s.nomad.Jobs().Deployments(a.ID, false, nil)
		if err != nil {
			return nil, err
		}
		for _, d := range deps {
			if d.JobVersion == *version && (dep == nil || d.CreateIndex > dep.CreateIndex) {
				dep = d
			}
		}
	}
	v := *job.Version
	switch {
	case version != nil:
		v = *version
	case dep != nil:
		v = dep.JobVersion
	}
	evals, _, err := s.nomad.Jobs().Evaluations(a.ID, nil)
	if err != nil {
		return nil, err
	}
	allocs, _, err := s.nomad.Jobs().Allocations(a.ID, true, nil)
	if err != nil {
		return nil, err
	}
	spec := job
	if *job.Version != v { // what that version asked for, not the one that runs now
		if vs, _, _, err := s.nomad.Jobs().Versions(a.ID, false, nil); err == nil {
			for _, j := range vs {
				if j.Version != nil && *j.Version == v {
					spec = j
				}
			}
		}
	}
	e := explainFrom(job, spec, v, dep, evals, allocs)
	if job.Version != nil && *job.Version == v {
		s.volumeNodeDown(e, a, job, allocs)
	}
	if e.Kind == "" {
		rec := s.verifyState(a.ID, v)
		if version == nil && rec.Status == "" {
			// The latest version may be the rollback of a failed one.
			if r, err := s.store.GetVerification(a.ID); err == nil && r.Status == "rolled_back" && r.RolledBackTo == v {
				rec = *r
				e.Version = r.Version
			}
		}
		explainVerify(e, rec)
	}
	if e.Kind == "" && job.Version != nil && *job.Version == v {
		waitingHealth(e, job, dep, allocs, time.Now())
	}
	if e.Kind == "health_check" && e.Check != "command" && !e.AfterDeploy {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		e.Fix = (&diagEnv{s: s, a: a}).imagePortFix(ctx, e.Service)
		cancel()
	}
	if e.alloc != "" {
		e.Logs = s.maskLines(a.ID, "logs", s.lastLogLines(e.alloc, e.task, explainLogLines))
	}
	return e, nil
}

// explainFrom classifies, most specific cause first: an instance that
// cannot be placed, an image that cannot be pulled, an OOM kill, a crash,
// a failing health check, then the progress deadline on its own. job is the
// job as it is now, spec the version to explain.
func explainFrom(job, spec *api.Job, version uint64, dep *api.Deployment, evals []*api.Evaluation, allocs []*api.AllocationListStub) *explanation {
	e := &explanation{Version: version}
	if dep != nil {
		e.Status = dep.Status
		if dep.Status == "successful" {
			if job.Version != nil && *job.Version == version {
				explainAfter(e, job, evals, allocs)
			}
			return e
		}
	}
	if job.Version != nil && *job.Version == version && blockedPlacement(e, job, evals) {
		return e
	}
	mine := []*api.AllocationListStub{}
	for _, al := range allocs {
		if al.JobVersion == version && (dep == nil || al.DeploymentStatus != nil || al.CreateIndex >= dep.CreateIndex) {
			mine = append(mine, al)
		}
	}
	sort.Slice(mine, func(i, j int) bool { return mine[i].CreateIndex > mine[j].CreateIndex })
	for _, check := range []func(*explanation, *api.Job, *api.AllocationListStub) bool{configFailure, imageFailure, oomFailure, crashFailure} {
		for _, al := range mine {
			if check(e, spec, al) {
				return e
			}
		}
	}
	for _, al := range mine {
		if healthFailure(e, spec, dep, al) {
			return e
		}
	}
	if dep != nil && dep.Status == "failed" {
		e.Kind = "deadline"
		e.Reason = "the deployment failed: " + deployEnd(dep.StatusDescription)
		if strings.Contains(strings.ToLower(dep.StatusDescription), "deadline") {
			e.Reason = "the new instances did not become healthy before the deadline"
			e.Hint = "a slow start (migrations, a large image) needs a longer start_timeout on the service"
		}
	}
	return e
}

// explainAfter: the deployment succeeded, but a service has fewer
// instances than it wants now: what ended the ones nothing replaced yet.
func explainAfter(e *explanation, job *api.Job, evals []*api.Evaluation, allocs []*api.AllocationListStub) {
	short := shortGroups(job, allocs)
	if len(short) == 0 {
		return
	}
	defer func() { e.AfterDeploy = e.Kind != "" }()
	if blockedPlacement(e, job, evals) {
		return
	}
	var ended []*api.AllocationListStub
	for _, al := range allocs {
		if short[al.TaskGroup] && al.NextAllocation == "" && al.DesiredStatus != api.AllocDesiredStatusStop &&
			al.ClientStatus != api.AllocClientStatusRunning && al.JobVersion == e.Version {
			ended = append(ended, al)
		}
	}
	sort.Slice(ended, func(i, j int) bool { return ended[i].CreateIndex > ended[j].CreateIndex })
	for _, check := range []func(*explanation, *api.Job, *api.AllocationListStub) bool{configFailure, imageFailure, oomFailure, checkRestart, crashFailure, stoppedFailure} {
		for _, al := range ended {
			if !check(e, job, al) {
				continue
			}
			for _, ev := range evals {
				if ev.ID == al.FollowupEvalID && ev.ID != "" && ev.WaitUntil.After(time.Now()) {
					t := ev.WaitUntil.UTC().Truncate(time.Second)
					e.NextTry = &t
				}
			}
			return
		}
	}
}

// shortGroups: the task groups with fewer running instances than wanted.
func shortGroups(job *api.Job, allocs []*api.AllocationListStub) map[string]bool {
	out := map[string]bool{}
	if job.Stop != nil && *job.Stop {
		return out
	}
	running := map[string]int{}
	for _, al := range allocs {
		if al.ClientStatus == api.AllocClientStatusRunning && al.DesiredStatus != api.AllocDesiredStatusStop {
			running[al.TaskGroup]++
		}
	}
	for _, tg := range job.TaskGroups {
		if n := ptrStr(tg.Name); running[n] < ptrInt(tg.Count) {
			out[n] = true
		}
	}
	return out
}

// checkRestart: the instance ended because its health check kept failing
// (check_restart), whatever exit code the stop gave.
func checkRestart(e *explanation, job *api.Job, al *api.AllocationListStub) bool {
	for task, ts := range al.TaskStates {
		for i := len(ts.Events) - 1; i >= 0; i-- {
			ev := ts.Events[i]
			if ev.Type == api.TaskStarted {
				break
			}
			if ev.Type != api.TaskRestartSignal || !strings.Contains(ev.DisplayMessage+ev.RestartReason, "unhealthy") {
				continue
			}
			typ, check := groupCheck(job, al.TaskGroup)
			e.Kind, e.Service, e.alloc, e.task, e.Check = "health_check", al.TaskGroup, al.ID, task, typ
			e.Reason = fmt.Sprintf("service %s was stopped because its health check (%s) kept failing", al.TaskGroup, check)
			e.Hint = "it worked after the deploy: the log lines say what the app did when it stopped answering"
			return true
		}
	}
	return false
}

// stoppedFailure: an instance that failed or was lost with its node, with
// nothing more specific known.
func stoppedFailure(e *explanation, _ *api.Job, al *api.AllocationListStub) bool {
	switch al.ClientStatus {
	case api.AllocClientStatusLost, api.AllocClientStatusUnknown:
		e.Kind, e.Service = "stopped", al.TaskGroup
		e.Reason = fmt.Sprintf("the instance of service %s was lost with its node %s", al.TaskGroup, al.NodeName)
		e.Hint = "check the node on the Cluster page"
		return true
	case api.AllocClientStatusFailed:
		task, last := "", (*api.TaskEvent)(nil)
		for t, ts := range al.TaskStates {
			if n := len(ts.Events); n > 0 && (last == nil || ts.Failed && ts.Events[n-1].Time >= last.Time) {
				task, last = t, ts.Events[n-1]
			}
		}
		e.Kind, e.Service, e.alloc, e.task = "stopped", al.TaskGroup, al.ID, task
		e.Reason = fmt.Sprintf("the instance of service %s on node %s failed", al.TaskGroup, al.NodeName)
		why := al.ClientDescription
		if last != nil && last.DisplayMessage != "" {
			why = last.DisplayMessage
		}
		if why != "" {
			e.Reason += ": " + firstLine(why)
		}
		e.Hint = "its last log lines usually say why"
		return true
	}
	return false
}

// volumeNodeDown: a service without a running instance whose volume lives
// on a node that is down or takes no work. Nomad only says that the other
// nodes lack the volume.
func (s *Server) volumeNodeDown(e *explanation, a *app.App, job *api.Job, allocs []*api.AllocationListStub) {
	short := shortGroups(job, allocs)
	for _, sv := range a.Services {
		if !short[sv.Name] || slices.ContainsFunc(allocs, func(al *api.AllocationListStub) bool {
			return al.TaskGroup == sv.Name && al.DesiredStatus == api.AllocDesiredStatusRun &&
				(al.ClientStatus == api.AllocClientStatusRunning || al.ClientStatus == api.AllocClientStatusPending)
		}) {
			continue
		}
		for _, v := range sv.Volumes {
			hv, err := s.findVolume(a.VolumeSource(sv.Name, v))
			if err != nil || hv == nil {
				continue
			}
			n, _, err := s.nomad.Nodes().Info(hv.NodeID, &api.QueryOptions{AllowStale: true})
			if err != nil && !isNotFound(err) {
				continue
			}
			if nodeHolds(e, sv.Name, v.Name, hv.NodeID, n) {
				e.AfterDeploy = e.Status == "successful"
				return
			}
		}
	}
}

// nodeHolds explains a service held by node n (nil: Nomad no longer knows
// the node id), where its volume lives; false when n can run it.
func nodeHolds(e *explanation, service, volume, id string, n *api.Node) bool {
	name, state, hint := id[:min(8, len(id))], "", ""
	if n != nil {
		name = n.Name
	}
	switch {
	case n == nil:
		state = "is no longer in the cluster"
		hint = "join the same machine again with its data, or, if it is gone for good, its data is too: only a backup has it"
	case n.Status != api.NodeStatusReady:
		state = "is " + n.Status
		hint = fmt.Sprintf("start %s again and the service comes back by itself, with its data. If the node is gone for good, so is the data on it: only a backup has it", name)
	case n.Drain || n.SchedulingEligibility == api.NodeSchedulingIneligible:
		state = "takes no work (drained or ineligible)"
		hint = fmt.Sprintf("make %s eligible again on the Cluster page and the service starts there", name)
	default:
		return false
	}
	e.Kind, e.Service, e.Check, e.Task, e.NextTry, e.alloc, e.task = "node_down", service, "", "", nil, "", ""
	e.Reason = fmt.Sprintf("node %s %s, and volume %s of service %s lives on it: the service cannot start on another node", name, state, volume, service)
	e.Hint = hint
	return true
}

// blockedPlacement: an evaluation that could not place some instances
// and whose blocked evaluation still waits (so only for the job's
// current version: a newer one replaces the blocked evaluation).
func blockedPlacement(e *explanation, job *api.Job, evals []*api.Evaluation) bool {
	blocked := map[string]bool{}
	for _, ev := range evals {
		if ev.Status == "blocked" {
			blocked[ev.ID] = true
		}
	}
	var failed *api.Evaluation
	for _, ev := range evals {
		if len(ev.FailedTGAllocs) == 0 || !blocked[ev.BlockedEval] {
			continue
		}
		if failed == nil || ev.CreateIndex > failed.CreateIndex {
			failed = ev
		}
	}
	if failed == nil {
		return false
	}
	groups := make([]string, 0, len(failed.FailedTGAllocs))
	for g := range failed.FailedTGAllocs {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	g := groups[0]
	m := failed.FailedTGAllocs[g]
	e.Kind, e.Service = "placement", g
	why := []string{}
	exhausted := sortedCounts(m.DimensionExhausted)
	for _, d := range exhausted {
		why = append(why, fmt.Sprintf("%s exhausted on %d %s", d.key, d.n, plural(d.n, "node")))
	}
	filtered := sortedCounts(m.ConstraintFiltered)
	for _, c := range filtered {
		why = append(why, fmt.Sprintf("%d %s filtered by %s", c.n, plural(c.n, "node"), c.key))
	}
	for _, c := range sortedCounts(m.ClassFiltered) {
		why = append(why, fmt.Sprintf("%d %s of class %s filtered", c.n, plural(c.n, "node"), c.key))
	}
	switch {
	case m.NodesEvaluated == 0 && m.NodesInPool == 0:
		why = append(why, "no ready node in node pool "+orDefault(m.NodePool, "default"))
	case m.NodesEvaluated == 0:
		why = append(why, "no node in the pool is ready and eligible")
	}
	if len(why) == 0 {
		why = append(why, fmt.Sprintf("%d of %d nodes evaluated could not take it", m.NodesExhausted+m.NodesFiltered, m.NodesEvaluated))
	}
	e.Reason = fmt.Sprintf("no node can run service %s: %s", g, strings.Join(why, ", "))
	res := groupResources(job, g, "")
	if res.total != "" {
		res.cpu += " (" + res.total + ")"
		res.mem += " (" + res.total + ")"
	}
	devs := groupDevices(job, g)
	devicesShort := slices.ContainsFunc(exhausted, func(c count) bool { return strings.Contains(c.key, "device") }) ||
		slices.ContainsFunc(filtered, func(c count) bool { return strings.Contains(c.key, "device") })
	if devicesShort && devs != "" {
		e.Reason += "; it asks for " + devs
	}
	switch {
	case devicesShort:
		e.Hint = fmt.Sprintf("no eligible node has %s free and healthy: lower or remove the service's gpu, or %s", orDefault(devs, "the devices the service asks for"), app.GPUPluginHint)
	case len(exhausted) > 0 && strings.Contains(exhausted[0].key, "disk"):
		e.Hint = "the service's ephemeral disk (disk_mb) does not fit on any node: lower disk_mb or free disk on a node"
	case len(exhausted) > 0 && strings.Contains(exhausted[0].key, "memory"):
		e.Hint = fmt.Sprintf("the service asks for %s of memory per instance: lower it, scale down something else or add a node", res.mem)
	case len(exhausted) > 0 && strings.Contains(exhausted[0].key, "cpu"):
		e.Hint = fmt.Sprintf("the service asks for %s of CPU per instance: lower it, scale down something else or add a node", res.cpu)
	case len(exhausted) > 0 && strings.Contains(exhausted[0].key, "port"):
		e.Hint = "a static port the service needs is taken on every node: TCP ports and host networking need a free node"
	case len(filtered) > 0 && strings.Contains(filtered[0].key, "volume"):
		e.Hint = "the service's volume lives on one node, which cannot take it now: free that node or check it is up"
	case len(filtered) > 0 && strings.Contains(filtered[0].key, "cpu.arch"):
		e.Hint = "the image was not built for these nodes' processor: add their platform to the app's source.platforms (or take a multi-platform image), or add a node of the image's architecture"
	case len(filtered) > 0:
		e.Hint = "check the service's placement (node pool, spread and constraints) against the nodes on the Cluster page"
	case m.NodesEvaluated == 0:
		e.Hint = "join a node to that pool or change the service's placement (Cluster page)"
	}
	return true
}

func imageFailure(e *explanation, job *api.Job, al *api.AllocationListStub) bool {
	for task, ts := range al.TaskStates {
		for i := len(ts.Events) - 1; i >= 0; i-- {
			ev := ts.Events[i]
			if ev.Type != api.TaskDriverFailure {
				continue
			}
			msg := orDefault(ev.DriverError, ev.DisplayMessage)
			low := strings.ToLower(msg)
			if strings.Contains(low, "container configuration") {
				continue // the settings, whatever they say of the image (configFailure)
			}
			if !strings.Contains(low, "pull") && !strings.Contains(low, "image") && !strings.Contains(low, "manifest") {
				continue
			}
			e.Kind, e.Service = "image_pull", al.TaskGroup
			e.Reason = fmt.Sprintf("the image %s of service %s could not be pulled: %s", taskImage(job, al.TaskGroup, task), al.TaskGroup, firstLine(msg))
			switch {
			case strings.Contains(low, "unauthorized") || strings.Contains(low, "denied") || strings.Contains(low, "authentication"):
				e.Hint = "the registry refused: check the image's name and tag; for a private image add credentials for its host on the System page under Registries (or check they are still valid)"
			case strings.Contains(low, "not found") || strings.Contains(low, "manifest unknown") || strings.Contains(low, "does not exist"):
				e.Hint = "check the image name and tag: the registry has no such image"
			case strings.Contains(low, "timeout") || strings.Contains(low, "no such host") || strings.Contains(low, "connection"):
				e.Hint = "the node could not reach the registry: check its DNS and network"
			}
			return true
		}
	}
	return false
}

// configFailure: Nomad refused the task before it started (a setting the
// Docker driver cannot read).
func configFailure(e *explanation, _ *api.Job, al *api.AllocationListStub) bool {
	for _, ts := range al.TaskStates {
		for _, ev := range ts.Events {
			msg := orDefault(ev.ValidationError, ev.DisplayMessage)
			if ev.Type == api.TaskDriverFailure && strings.Contains(strings.ToLower(ev.DriverError), "container configuration") {
				msg = ev.DriverError
			} else if ev.Type != api.TaskFailedValidation {
				continue
			}
			e.Kind, e.Service = "config", al.TaskGroup
			e.Reason = fmt.Sprintf("Nomad refused the settings of service %s: %s", al.TaskGroup, truncate(errorText(msg), 300))
			e.Hint = "check the service's command, entrypoint and container options"
			return true
		}
	}
	return false
}

// errorText is an error's first line, or a list of errors ("2 errors
// occurred:" and a line for each) on one line without its heading.
func errorText(s string) string {
	head, rest, ok := strings.Cut(s, "occurred:")
	if !ok || len(head) >= 20 {
		return firstLine(s)
	}
	s = rest
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "* ", " ")), " ")
}

func oomFailure(e *explanation, job *api.Job, al *api.AllocationListStub) bool {
	for task, ts := range al.TaskStates {
		for i := len(ts.Events) - 1; i >= 0; i-- {
			ev := ts.Events[i]
			if ev.Type != api.TaskTerminated || (ev.Details["oom_killed"] != "true" && !strings.Contains(ev.DisplayMessage, "OOM")) {
				continue
			}
			res := groupResources(job, al.TaskGroup, task)
			e.Kind, e.Service, e.alloc, e.task = "oom", al.TaskGroup, al.ID, task
			if task != app.MainTask {
				e.Task = task
				e.Reason = fmt.Sprintf("task %s of service %s ran out of memory (%s) and was killed", task, al.TaskGroup, res.mem)
				e.Hint = "raise the sidecar's memory_mb"
				return true
			}
			e.Reason = fmt.Sprintf("service %s ran out of memory (%s) and was killed", al.TaskGroup, res.mem)
			e.Hint = "raise the service's memory, or look for a leak or a too large cache or worker count in the app"
			if res.memMax != "" {
				e.Reason = fmt.Sprintf("service %s ran out of memory (%s reserved, up to %s with memory_max_mb) and was killed", al.TaskGroup, res.mem, res.memMax)
				e.Hint = "raise memory_max_mb (the limit; memory_mb is only the reservation), or look for a leak or a too large cache or worker count in the app; " +
					"above its reservation an instance uses memory its node has to spare, so a full node kills it first"
			}
			return true
		}
	}
	return false
}

func crashFailure(e *explanation, job *api.Job, al *api.AllocationListStub) bool {
	for task, ts := range al.TaskStates {
		for i := len(ts.Events) - 1; i >= 0; i-- {
			ev := ts.Events[i]
			if ev.Type != api.TaskTerminated || (ev.ExitCode == 0 && ev.Signal == 0) {
				continue
			}
			e.Kind, e.Service, e.alloc, e.task = "crash", al.TaskGroup, al.ID, task
			if task == render.DependsTask {
				e.Kind = "depends_on"
				e.Reason = fmt.Sprintf("service %s gave up waiting for its depends_on", al.TaskGroup)
				e.Hint = "a service or database it waits for did not come up (healthy) within the service's start_timeout: the log lines below name it; check that one first"
				waits, apps := dependsWaits(job, al.TaskGroup)
				if len(waits) > 0 {
					e.Reason += " (" + strings.Join(waits, ", ") + ")"
				}
				if len(apps) > 0 {
					e.Hint = fmt.Sprintf("it waits for %s %s of this environment: check %s first (its deploy and health); "+
						"a service or database it waits for did not come up within the service's start_timeout, the log lines below name it",
						plural(len(apps), "app"), strings.Join(apps, ", "), strings.Join(apps, ", "))
				}
				return true
			}
			how := fmt.Sprintf("exited with code %d", ev.ExitCode)
			if ev.ExitCode == 0 {
				how = fmt.Sprintf("was stopped by signal %d", ev.Signal)
			}
			e.Reason = fmt.Sprintf("service %s %s", al.TaskGroup, how)
			if task != app.MainTask {
				e.Task = task
				e.Reason = fmt.Sprintf("%s of service %s %s", taskKind(job, al.TaskGroup, task), al.TaskGroup, how)
			}
			if ts.Restarts > 0 {
				e.Reason += fmt.Sprintf(" (restarted %d %s)", ts.Restarts, plural(int(ts.Restarts), "time"))
			}
			switch ev.ExitCode {
			case 126, 127:
				e.Hint = "the command was not found or not executable: check the service's command and the image's entrypoint"
			case 137:
				e.Hint = "killed (SIGKILL): usually memory, or a stop that took too long"
			default:
				e.Hint = "the app stopped by itself: its last log lines usually say why (a missing env variable, a database it cannot reach)"
			}
			if task != app.MainTask && ev.ExitCode != 137 {
				e.Hint = "an init task must exit 0 before the app starts and a sidecar must keep running: the log lines below are the task's own; check its image, command and env"
			}
			return true
		}
	}
	return false
}

// healthFailure: an instance running but not healthy for its deployment.
func healthFailure(e *explanation, job *api.Job, dep *api.Deployment, al *api.AllocationListStub) bool {
	if al.ClientStatus != "running" {
		return false
	}
	unhealthy := al.DeploymentStatus != nil && al.DeploymentStatus.Healthy != nil && !*al.DeploymentStatus.Healthy
	failedDep := dep != nil && dep.Status == "failed" && (al.DeploymentStatus == nil || al.DeploymentStatus.Healthy == nil)
	if !unhealthy && !failedDep {
		return false
	}
	task := "app"
	if _, ok := al.TaskStates[task]; !ok {
		for t := range al.TaskStates {
			task = t
			break
		}
	}
	e.Kind, e.Service, e.alloc, e.task = "health_check", al.TaskGroup, al.ID, task
	typ, check := groupCheck(job, al.TaskGroup)
	e.Check = typ
	e.Reason = fmt.Sprintf("service %s runs, but its health check (%s) did not pass", al.TaskGroup, check)
	e.Hint = healthHint(typ)
	return true
}

// checkPatience: how long a new instance runs before a deploy that still
// waits for its health check says so.
const checkPatience = 45 * time.Second

// waitingHealth: the deployment runs and an instance has been up for a while
// without passing its health check. Nomad judges it only at the start
// timeout, up to 10 minutes later.
func waitingHealth(e *explanation, job *api.Job, dep *api.Deployment, allocs []*api.AllocationListStub, now time.Time) {
	if dep == nil || dep.Status != api.DeploymentStatusRunning {
		return
	}
	for _, al := range allocs {
		if al.JobVersion != e.Version || al.ClientStatus != api.AllocClientStatusRunning || al.DesiredStatus != api.AllocDesiredStatusRun ||
			al.DeploymentStatus != nil && al.DeploymentStatus.Healthy != nil {
			continue
		}
		typ, check := groupCheck(job, al.TaskGroup)
		ts := al.TaskStates[app.MainTask]
		if typ == "" || ts == nil || ts.State != "running" || ts.StartedAt.IsZero() || now.Sub(ts.StartedAt) < checkPatience {
			continue
		}
		e.Kind, e.Service, e.Check, e.alloc, e.task = "health_check", al.TaskGroup, typ, al.ID, app.MainTask
		e.Reason = fmt.Sprintf("service %s has been running for %s, but its health check (%s) has not passed yet", al.TaskGroup, agoDur(now.Sub(ts.StartedAt)), check)
		e.Hint = healthHint(typ)
		return
	}
}

// healthHint: what an app must do to pass a check of this type.
func healthHint(typ string) string {
	switch typ {
	case "command":
		return "the service's health command must exit 0 in the container within the check's timeout (it runs without a shell unless it starts one). A slow start needs a longer start_timeout"
	case "grpc":
		return "the app must serve the gRPC health protocol (grpc.health.v1.Health/Check) on the service's port on 0.0.0.0 and answer SERVING. A slow start needs a longer start_timeout"
	case "tcp":
		return "the app must accept connections on the service's port on 0.0.0.0, not localhost. A slow start needs a longer start_timeout"
	}
	return "the app must answer 2xx on the service's port on 0.0.0.0, not localhost; checks send X-Forwarded-Proto: https, so an https redirect passes. A slow start needs a longer start_timeout"
}

type count struct {
	key string
	n   int
}

func sortedCounts(m map[string]int) []count {
	out := make([]count, 0, len(m))
	for k, n := range m {
		out = append(out, count{k, n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].n != out[j].n {
			return out[i].n > out[j].n
		}
		return out[i].key < out[j].key
	})
	return out
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

func findGroup(job *api.Job, name string) *api.TaskGroup {
	if job == nil {
		return nil
	}
	for _, g := range job.TaskGroups {
		if g.Name != nil && *g.Name == name {
			return g
		}
	}
	return nil
}

// groupDevices: the devices the group's tasks ask for ("1 nvidia/gpu
// (model A100)"), "" without any.
func groupDevices(job *api.Job, group string) string {
	g := findGroup(job, group)
	if g == nil {
		return ""
	}
	var out []string
	for _, t := range g.Tasks {
		if t.Resources == nil {
			continue
		}
		for _, d := range t.Resources.Devices {
			n := uint64(1)
			if d.Count != nil {
				n = *d.Count
			}
			s := fmt.Sprintf("%d %s", n, d.Name)
			for _, c := range d.Constraints {
				if c.LTarget == "${device.model}" {
					s += " (model " + strings.TrimPrefix(strings.ReplaceAll(c.RTarget, `\`, ""), "(?i)") + ")"
				}
			}
			out = append(out, s)
		}
	}
	return strings.Join(out, ", ")
}

// groupRes: a task's CPU and memory as text; memMax is its memory_max
// ("" when it does not burst above mem); total is what the group asks for
// with its sidecars ("" without any).
type groupRes struct{ cpu, mem, memMax, total string }

// groupResources: the resources of the group's task (the app task when
// task is empty).
func groupResources(job *api.Job, group, task string) groupRes {
	r := groupRes{cpu: "its share", mem: "its limit"}
	g := findGroup(job, group)
	if g == nil {
		return r
	}
	task = orDefault(task, app.MainTask)
	// As Nomad sizes the allocation (app.Service.GroupCPU): running
	// sidecars add up, init and post_stop tasks count when larger.
	var side, init, post, main [2]int
	n := 0
	for _, t := range g.Tasks {
		if t.Resources == nil || t.Resources.CPU == nil || t.Resources.MemoryMB == nil || t.Name == render.DependsTask {
			continue
		}
		n++
		c, m := *t.Resources.CPU, *t.Resources.MemoryMB
		add := func(x *[2]int) { x[0] += c; x[1] += m }
		switch lc := t.Lifecycle; {
		case lc == nil:
			add(&main)
		case lc.Hook == api.TaskLifecycleHookPrestart && lc.Sidecar:
			add(&side)
		case lc.Hook == api.TaskLifecycleHookPrestart:
			add(&init)
		default:
			add(&post)
		}
		if t.Name != task {
			continue
		}
		r.cpu = fmt.Sprintf("%d MHz", c)
		r.mem = fmt.Sprintf("%d MB", m)
		if mx := t.Resources.MemoryMaxMB; mx != nil && *mx > m {
			r.memMax = fmt.Sprintf("%d MB", *mx)
		}
	}
	if n > 1 {
		r.total = fmt.Sprintf("%d MHz and %d MB with its sidecars", side[0]+max(main[0], init[0], post[0]), side[1]+max(main[1], init[1], post[1]))
	}
	return r
}

// taskKind names a task of a group for an explanation: "init task
// migrate", "sidecar proxy".
func taskKind(job *api.Job, group, task string) string {
	if g := findGroup(job, group); g != nil {
		for _, t := range g.Tasks {
			if t.Name != task || t.Lifecycle == nil {
				continue
			}
			switch {
			case t.Lifecycle.Hook == api.TaskLifecycleHookPrestart && !t.Lifecycle.Sidecar:
				return "init task " + task
			case t.Lifecycle.Hook == api.TaskLifecycleHookPoststop:
				return "post_stop task " + task
			}
		}
	}
	return "sidecar " + task
}

func taskImage(job *api.Job, group, task string) string {
	if g := findGroup(job, group); g != nil {
		for _, t := range g.Tasks {
			if t.Name == task {
				if img, ok := t.Config["image"].(string); ok {
					return img
				}
			}
		}
	}
	return "(unknown)"
}

func groupCheck(job *api.Job, group string) (typ, desc string) {
	g := findGroup(job, group)
	if g == nil {
		return "", "unknown"
	}
	for _, sv := range g.Services {
		if slices.Contains(sv.Tags, render.MetricsTag) {
			continue
		}
		for _, c := range sv.Checks {
			port := orDefault(c.PortLabel, sv.PortLabel)
			switch c.Type {
			case "http":
				return c.Type, fmt.Sprintf("HTTP GET %s on port %s, timeout %s", orDefault(c.Path, "/"), port, c.Timeout)
			case "script":
				return "command", fmt.Sprintf("command %s in task %s, timeout %s", strings.Join(append([]string{c.Command}, c.Args...), " "), orDefault(c.TaskName, "app"), c.Timeout)
			case "grpc":
				return c.Type, fmt.Sprintf("gRPC health %s on port %s, timeout %s", orDefault(c.GRPCService, "(server)"), port, c.Timeout)
			}
			return c.Type, fmt.Sprintf("%s on port %s", c.Type, port)
		}
	}
	return "", "none"
}

// lastLogLines: the last n lines of a task's stderr and stdout (stderr
// first: that is where apps say why they stop).
func (s *Server) lastLogLines(allocID, task string, n int) []string {
	al, _, err := s.nomad.Allocations().Info(allocID, nil)
	if err != nil {
		return nil
	}
	var out []string
	for _, typ := range []string{"stderr", "stdout"} {
		rc, err := s.nomad.AllocFS().Cat(al, fmt.Sprintf("alloc/logs/%s.%s.0", task, typ), nil)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(rc, 1<<20))
		rc.Close()
		if strings.HasPrefix(string(b), "stat ") {
			continue
		}
		lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		lines = slices.DeleteFunc(lines, func(l string) bool { return strings.TrimSpace(l) == "" })
		if len(lines) > n-len(out) {
			lines = lines[len(lines)-(n-len(out)):]
		}
		out = append(out, lines...)
		if len(out) >= n {
			break
		}
	}
	return out
}

// explainCache keeps the explanation of finished (failed) deployments
// for the notify loop, which sees the same deployment every 20 s.
var explainCache sync.Map // deployment ID -> string

// failedReason: " — <reason>. <hint>" for a failed deployment's
// notification, or "" when nothing more specific is known.
func (s *Server) failedReason(d *api.Deployment) string {
	if v, ok := explainCache.Load(d.ID); ok {
		return v.(string)
	}
	a, err := s.store.Get(d.JobID)
	if err != nil {
		return ""
	}
	v := d.JobVersion
	e, err := s.explain(a, &v)
	if err != nil {
		return "" // retried on the next loop
	}
	out := ""
	if e.Kind != "" && e.Kind != "deadline" || e.Hint != "" {
		out = " — " + e.Reason
		if e.Hint != "" {
			out += ". " + e.Hint
		}
	}
	explainCache.Store(d.ID, out)
	time.AfterFunc(time.Hour, func() { explainCache.Delete(d.ID) })
	return out
}

// dependsWaitRe is a line of the depends-on task's script: what it waits
// for (render/depends.go).
var dependsWaitRe = regexp.MustCompile(`(?m)^wait_for /local/depends/\d+ '([^'(]+) \(`)

// dependsWaits lists what group's depends-on task waits for ("service web
// of app api", "database pg") and the other apps among them.
func dependsWaits(job *api.Job, group string) (waits, apps []string) {
	for _, tg := range job.TaskGroups {
		if tg.Name == nil || *tg.Name != group {
			continue
		}
		for _, t := range tg.Tasks {
			if t.Name != render.DependsTask {
				continue
			}
			var args []string
			switch v := t.Config["args"].(type) {
			case []string:
				args = v
			case []any: // read back from Nomad
				for _, x := range v {
					if s, ok := x.(string); ok {
						args = append(args, s)
					}
				}
			}
			for _, a := range args {
				for _, m := range dependsWaitRe.FindAllStringSubmatch(a, -1) {
					w := m[1]
					waits = append(waits, w)
					name := ""
					if n, ok := strings.CutPrefix(w, "app "); ok {
						name = n
					} else if i := strings.LastIndex(w, " of app "); i >= 0 {
						name = w[i+len(" of app "):]
					}
					if name != "" && !slices.Contains(apps, name) {
						apps = append(apps, name)
					}
				}
			}
		}
	}
	return waits, apps
}

// explainVerify: a healthy deployment whose verification failed (verify:
// its HTTP checks, verify_alert: an alert fired in the alert window).
func explainVerify(e *explanation, rec store.Verification) {
	if rec.Status != "failed" && rec.Status != "rolled_back" {
		return
	}
	e.Kind, e.Reason = "verify", "the deploy failed its verification: "+rec.Reason
	if rec.Alert != "" {
		e.Kind = "verify_alert"
		e.Hint = "an alert about the app fired soon after the deploy; the Notifications page and the app's Diagnose tab show it"
	} else {
		e.Hint = "the new instances answered the verification's requests wrongly; check the path and what the new version serves there"
	}
	if rec.Status == "rolled_back" {
		e.Reason += fmt.Sprintf(" (rolled back to version %d)", rec.RolledBackTo)
	}
}
