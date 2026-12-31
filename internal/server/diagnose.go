package server

// Diagnose an app (#724): GET /api/apps/{id}/diagnose runs one checklist
// over what the platform already knows about an app (its instances, the
// last deploy and its explanation, health, memory and CPU, the edge's DNS,
// certificates and routes, traffic against the alert rules and SLOs,
// linked databases, env references, volumes, alerts, the image's scan,
// freezes and approvals, recent error logs) and says in plain words what is
// wrong and what to do. Each check reads through the feature's own code,
// runs in parallel with its own timeout and answers "unknown" when its
// source cannot be read, so one slow source never blocks the others.
// Nothing is stored.

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// diagCheck is one line of the checklist. Status: ok, warn, fail or
// unknown (the source could not be read in time).
type diagCheck struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Status  string   `json:"status"`
	Finding string   `json:"finding"`          // what was found, one line
	Why     string   `json:"why,omitempty"`    // why it matters
	Action  string   `json:"action,omitempty"` // what to do
	Link    string   `json:"link,omitempty"`   // the UI page to act on (a #/ address)
	Docs    string   `json:"docs,omitempty"`   // the guide's page (path on flotila.dev)
	Items   []string `json:"items,omitempty"`  // per service, domain or database
	// Links: what to read next (a firing alert's runbook: http(s) or #/).
	Links []diagLink `json:"links,omitempty"`
	// Fix: a change that likely helps, sent by the UI as the caller.
	Fix *quickFix `json:"fix,omitempty"`
}

type diagLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type diagReport struct {
	App         string         `json:"app"`
	Project     string         `json:"project"`
	Environment string         `json:"environment"`
	Name        string         `json:"name"`
	Checked     time.Time      `json:"checked"`
	Status      string         `json:"status"` // the worst of the checks (unknown counts as warn)
	Counts      map[string]int `json:"counts"`
	Checks      []diagCheck    `json:"checks"`
	// LogsHidden: the caller has no logs scope, so log lines and the
	// error log check are left out.
	LogsHidden bool `json:"logs_hidden,omitempty"`
}

var diagRank = map[string]int{"ok": 0, "unknown": 1, "warn": 2, "fail": 3}

// diagTimeout is each check's own limit.
const diagTimeout = 8 * time.Second

// diagSpec is a check: fn returns nil when it does not apply to the app.
type diagSpec struct {
	id, title string
	logs      bool // needs the logs scope
	fn        func(ctx context.Context, e *diagEnv) *diagCheck
}

// diagEnv is what the checks share: the app and lazily read sources.
type diagEnv struct {
	s    *Server
	a    *app.App
	now  time.Time
	logs bool

	job    func() (*api.Job, error)
	allocs func() ([]*api.AllocationListStub, error)
	prom   func() (string, error)
	rules  func() ([]*store.AlertRule, error)
	notify func() (*store.NotifyState, error)
}

func (s *Server) newDiagEnv(a *app.App, logs bool, now time.Time) *diagEnv {
	q := &api.QueryOptions{AllowStale: true}
	return &diagEnv{s: s, a: a, now: now, logs: logs,
		job: sync.OnceValues(func() (*api.Job, error) {
			j, _, err := s.nomad.Jobs().Info(a.ID, q)
			return j, err
		}),
		allocs: sync.OnceValues(func() ([]*api.AllocationListStub, error) {
			al, _, err := s.nomad.Jobs().Allocations(a.ID, false, q)
			return al, err
		}),
		prom:  sync.OnceValues(s.prometheus),
		rules: sync.OnceValues(s.alertRules),
		notify: sync.OnceValues(func() (*store.NotifyState, error) {
			st, _, err := s.store.NotifyState()
			return st, err
		}),
	}
}

func (s *Server) diagSpecs() []diagSpec {
	return []diagSpec{
		{"state", "State", false, diagState},
		{"instances", "Instances", false, diagInstances},
		{"deploy", "Last deploy", false, diagDeploy},
		{"health", "Health checks", false, diagHealth},
		{"memory", "Memory", false, diagMemory},
		{"cpu", "CPU", false, diagCPU},
		{"edge", "Domains at the edge", false, diagEdge},
		{"traffic", "Errors and latency", false, diagTraffic},
		{"addons", "Linked add-ons", false, diagDatabases},
		{"env", "Env references and secrets", false, diagEnvRefs},
		{"volumes", "Volumes", false, diagVolumes},
		{"alerts", "Alerts", false, diagAlerts},
		{"image", "Image vulnerabilities", false, diagImage},
		{"changes", "Freezes and approvals", false, diagChanges},
		{"logs", "Error logs", true, diagLogs},
	}
}

// getDiagnose: GET /api/apps/{name}/diagnose.
func (s *Server) getDiagnose(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	logs := who(r).can(scopeLogs)
	writeJSON(w, runDiagnose(r.Context(), s.newDiagEnv(a, logs, time.Now()), s.diagSpecs(), diagTimeout))
}

// runDiagnose runs the specs in parallel, each under its own timeout; a
// check that times out or panics is unknown. The report keeps the specs'
// order.
func runDiagnose(ctx context.Context, e *diagEnv, specs []diagSpec, timeout time.Duration) diagReport {
	rep := diagReport{App: e.a.ID, Project: e.a.Project, Environment: e.a.Environment, Name: e.a.Name,
		Checked: e.now.UTC(), Status: "ok", Counts: map[string]int{"ok": 0, "warn": 0, "fail": 0, "unknown": 0}, Checks: []diagCheck{}, LogsHidden: !e.logs}
	out := make([]*diagCheck, len(specs))
	var wg sync.WaitGroup
	for i, sp := range specs {
		if sp.logs && !e.logs {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			done := make(chan *diagCheck, 1)
			go func() {
				defer func() {
					if p := recover(); p != nil {
						done <- &diagCheck{Status: "unknown", Finding: fmt.Sprintf("could not check: %v", p)}
					}
				}()
				done <- sp.fn(cctx, e)
			}()
			var c *diagCheck
			select {
			case c = <-done:
			case <-cctx.Done():
				c = &diagCheck{Status: "unknown", Finding: fmt.Sprintf("could not check in %s: a source did not answer", timeout)}
			}
			if c != nil {
				c.ID, c.Title = sp.id, cmp.Or(c.Title, sp.title)
			}
			out[i] = c
		}()
	}
	wg.Wait()
	for _, c := range out {
		if c == nil {
			continue
		}
		rep.Checks = append(rep.Checks, *c)
		rep.Counts[c.Status]++
		if diagRank[c.Status] > diagRank[rep.Status] {
			rep.Status = c.Status
		}
	}
	if rep.Status == "unknown" {
		rep.Status = "warn"
	}
	return rep
}

// unknownDiag: a source could not be read.
func unknownDiag(what string, err error) *diagCheck {
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	return &diagCheck{Status: "unknown", Finding: fmt.Sprintf("could not read %s: %s", what, msg)}
}

// worstOf: the worse of two statuses.
func worstOf(a, b string) string {
	if diagRank[b] > diagRank[a] {
		return b
	}
	return a
}

func uiAppLink(id, tab string) string {
	if tab == "" {
		return "#/apps/" + id
	}
	return "#/apps/" + id + "/" + tab
}

// ---------- state ----------

func diagState(_ context.Context, e *diagEnv) *diagCheck { return judgeState(e.a, e.now) }

// judgeState: paused, restoring, filling, asleep or in maintenance.
func judgeState(a *app.App, now time.Time) *diagCheck {
	c := &diagCheck{Status: "ok", Finding: "running normally: not paused, asleep or in maintenance", Link: uiAppLink(a.ID, "")}
	var items []string
	if p := a.Paused; p != nil {
		c.Status = "warn"
		c.Finding = "paused " + agoDur(now.Sub(p.At)) + " ago" + byWhom(p.By) + ": no instance runs and its domains show the maintenance page"
		c.Why = "a paused app is scaled to 0 on purpose; nothing else is wrong until it is resumed"
		c.Action = "Resume it on the app page (or flotila apps resume) when it should run again"
		c.Docs = "/guide/pausing"
		return c
	}
	if r := a.Restoring; r != nil {
		c.Status = "warn"
		items = append(items, fmt.Sprintf("service %s waits for a volume restore started %s ago", r.Service, agoDur(now.Sub(r.Started))))
		c.Action = "wait for the restore to finish (Backups tab)"
		c.Link = uiAppLink(a.ID, "backups")
	}
	if m := a.VolumeMove; m.Active() {
		c.Status = "warn"
		items = append(items, fmt.Sprintf("service %s is stopped while its volumes move to %s, since %s ago", m.Service, map[string]string{app.StorageShared: "shared storage", app.StorageNode: "a node"}[m.To], agoDur(now.Sub(m.Started))))
		c.Action = cmp.Or(c.Action, "wait for the copy to finish; the service starts again by itself")
	}
	if len(a.Filling) > 0 {
		c.Status = "warn"
		items = append(items, "services held while their volumes are filled: "+strings.Join(a.Filling, ", "))
	}
	for _, sv := range a.Services {
		if sv.Maintenance != nil && sv.Maintenance.Enabled {
			c.Status = "warn"
			items = append(items, "service "+sv.Name+" is in maintenance: the edge shows the maintenance page")
			c.Action = cmp.Or(c.Action, "turn maintenance off on the app page (or flotila maintenance off) when the work is done")
		}
		if t, ok := a.Sleeping[sv.Name]; ok {
			items = append(items, fmt.Sprintf("service %s is asleep since %s ago (sleep_after): the next request wakes it", sv.Name, agoDur(now.Sub(t))))
		}
	}
	if len(items) > 0 {
		c.Items = items
		c.Finding = strings.Join(items, "; ")
		if c.Status != "ok" {
			c.Why = "on purpose or not, the app does not serve its users normally now"
		}
	}
	return c
}

// ---------- instances ----------

func diagInstances(_ context.Context, e *diagEnv) *diagCheck {
	job, err := e.job()
	if isNotFound(err) {
		return &diagCheck{Status: "warn", Finding: "not deployed yet: Nomad has no job for this app",
			Action: "deploy it (the app page's Deploy or Redeploy)", Link: uiAppLink(e.a.ID, "")}
	} else if err != nil {
		return unknownDiag("the app's job", err)
	}
	allocs, err := e.allocs()
	if err != nil {
		return unknownDiag("the app's instances", err)
	}
	c := judgeInstances(e.a, job, allocs, e.now)
	if c.Status == "fail" {
		// Lost after a good deploy, so the Last deploy check is fine.
		if x, err := e.s.explain(e.a, nil); err == nil && x.AfterDeploy {
			c.Finding += "; " + x.Reason
			c.Action = cmp.Or(x.Hint, c.Action)
			if x.Kind == "node_down" {
				c.Link = "#/cluster"
			}
		}
	}
	return c
}

// judgeInstances compares running with desired instances per service and
// counts restarts and failed instances in the crash window.
func judgeInstances(a *app.App, job *api.Job, allocs []*api.AllocationListStub, now time.Time) *diagCheck {
	c := &diagCheck{Status: "ok", Link: uiAppLink(a.ID, "")}
	type svcState struct {
		want, run, crashes int
		last               time.Time
	}
	by := map[string]*svcState{}
	var order []string
	for _, tg := range job.TaskGroups {
		n := ptrStr(tg.Name)
		by[n] = &svcState{want: ptrInt(tg.Count)}
		order = append(order, n)
	}
	if job.Stop != nil && *job.Stop {
		for _, st := range by {
			st.want = 0
		}
	}
	for _, al := range allocs {
		st := by[al.TaskGroup]
		if st == nil {
			continue
		}
		if al.ClientStatus == api.AllocClientStatusRunning && al.DesiredStatus == api.AllocDesiredStatusRun {
			st.run++
		}
		if t := time.Unix(0, al.ModifyTime); al.ClientStatus == api.AllocClientStatusFailed && now.Sub(t) <= crashWindow {
			st.crashes++
			st.last = later(st.last, t)
		}
		for _, ts := range al.TaskStates {
			if ts != nil && ts.Restarts > 0 && now.Sub(ts.LastRestart) <= crashWindow {
				st.crashes += int(ts.Restarts)
				st.last = later(st.last, ts.LastRestart)
			}
		}
	}
	var short, looping []string
	total, running := 0, 0
	for _, n := range order {
		st := by[n]
		total += st.want
		running += min(st.run, st.want)
		line := fmt.Sprintf("service %s: %d of %d running", n, st.run, st.want)
		if a.Asleep(n) && st.want == 0 {
			line += " (asleep)"
		}
		if st.crashes > 0 {
			line += fmt.Sprintf(", %d %s in %s (last %s ago)", st.crashes, cond(st.crashes == 1, "crash", "crashes"), agoDur(crashWindow), agoDur(now.Sub(st.last)))
		}
		c.Items = append(c.Items, line)
		if st.run < st.want {
			short = append(short, n)
		}
		if st.crashes >= 3 {
			looping = append(looping, n)
		} else if st.crashes > 0 {
			c.Status = worstOf(c.Status, "warn")
		}
	}
	switch {
	case len(looping) > 0:
		c.Status = "fail"
		c.Finding = "crash loop: " + strings.Join(looping, ", ") + " keeps restarting"
		c.Why = "an instance that exits again and again serves nothing and its restarts delay"
		c.Action = "read the last log lines (Logs tab) for the error it exits with; the Last deploy check explains a failed deploy"
		c.Link = uiAppLink(a.ID, "logs")
	case len(short) > 0 && running == 0:
		c.Status = "fail"
		c.Finding = fmt.Sprintf("no instance runs (%d wanted)", total)
	case len(short) > 0:
		c.Status = "fail"
		c.Finding = fmt.Sprintf("%d of %d instances run: %s short", running, total, strings.Join(short, ", "))
	case c.Status == "warn":
		c.Finding = fmt.Sprintf("all %d %s run, with some restarts lately", total, plural(total, "instance"))
		c.Action = "look at the Logs tab for why they restarted"
		c.Link = uiAppLink(a.ID, "logs")
	case total == 0:
		c.Finding = "no instance is wanted (count 0)"
	default:
		c.Finding = fmt.Sprintf("all %d %s run", total, plural(total, "instance"))
	}
	if len(short) > 0 {
		c.Why = "users get errors or the edge's unknown app page while services have no instance"
		c.Action = cmp.Or(c.Action, "the Last deploy check says why; placement problems need room on a node (Cluster page)")
	}
	return c
}

// ---------- the last deploy ----------

func diagDeploy(ctx context.Context, e *diagEnv) *diagCheck {
	v := e.s.progress(e.a, e.logs)
	c := judgeDeploy(e.a, v)
	if x := v.Explain; x != nil {
		switch x.Kind {
		case "oom":
			if x.Task == "" { // a sidecar's memory is its own
				c.Fix = memoryFix(e.a, []string{x.Service})
			}
		case "health_check":
			c.Fix = e.imagePortFix(ctx, x.Service)
		}
	}
	if c.Fix == nil && c.Status == "fail" {
		c.Fix = e.undoFix()
	}
	return c
}

// judgeDeploy reads the deploy progress (progress.go) and its
// explanation (explain.go).
func judgeDeploy(a *app.App, v progressView) *diagCheck {
	c := &diagCheck{Status: "ok", Link: uiAppLink(a.ID, "deploys"), Docs: "/guide/concepts"}
	step := func(st string) *progressStep {
		for i := range v.Steps {
			if v.Steps[i].Status == st {
				return &v.Steps[i]
			}
		}
		return nil
	}
	ver := ""
	if v.Version > 0 {
		ver = fmt.Sprintf(" (version %d)", v.Version)
	}
	switch v.Status {
	case "none":
		c.Status, c.Finding = "warn", "nothing deployed yet"
		c.Action = "deploy it from the app page"
		c.Link = uiAppLink(a.ID, "")
	case "failed":
		c.Status = "fail"
		c.Finding = "the last deploy" + ver + " failed"
		if st := step("failed"); st != nil {
			c.Finding += " at its " + st.Key + " step"
			if st.Detail != "" {
				c.Finding += ": " + st.Detail
			}
			if st.Key == "build" {
				c.Link = uiAppLink(a.ID, "builds")
			}
		}
		c.Why = "the new version did not replace the old one; Nomad keeps (or rolled back to) the last good version where it can"
		c.Action = "fix the cause and deploy again"
	case "running":
		c.Status, c.Finding = "warn", "a deploy"+ver+" is in progress"
		if st := step("running"); st != nil {
			c.Finding += ": " + st.Key
		}
		c.Action = "follow it on the app's Overview"
		c.Link = uiAppLink(a.ID, "")
	case "waiting":
		c.Status, c.Finding = "warn", "a deploy"+ver+" waits"
		if st := step("waiting"); st != nil {
			c.Finding += " at its " + st.Key + " step"
			if st.Detail != "" {
				c.Finding += ": " + st.Detail
			}
			if st.Key == "approval" {
				c.Link = "#/approvals"
			}
		}
		c.Action = "see the Freezes and approvals check"
	default:
		c.Finding = "the last deploy" + ver + " succeeded"
		if !v.Finished.IsZero() {
			c.Finding += " " + agoDur(time.Since(v.Finished)) + " ago"
		}
	}
	if x := v.Explain; x != nil && x.Kind != "" {
		c.Status = worstOf(c.Status, "warn")
		c.Finding += "; " + x.Reason
		if x.Hint != "" {
			c.Action = x.Hint
		}
		c.Items = x.Logs
	}
	return c
}

// ---------- health checks ----------

func diagHealth(ctx context.Context, e *diagEnv) *diagCheck {
	allocs, err := e.allocs()
	if isNotFound(err) {
		return nil
	} else if err != nil {
		return unknownDiag("the app's instances", err)
	}
	job, err := e.job()
	if err != nil {
		return nil // the instances check says it
	}
	c := judgeHealth(e.a, job, allocs, e.now, e.deploying(job))
	if c.Status == "fail" || c.Status == "warn" {
		for _, sv := range e.a.Services {
			if strings.Contains(c.Finding, "service "+sv.Name+":") {
				if c.Fix = e.imagePortFix(ctx, sv.Name); c.Fix != nil {
					break
				}
			}
		}
	}
	return c
}

// deploying: the deployment of the job's current version is running.
func (e *diagEnv) deploying(job *api.Job) bool {
	dep, _, err := e.s.nomad.Jobs().LatestDeployment(e.a.ID, &api.QueryOptions{AllowStale: true})
	return err == nil && dep != nil && dep.Status == api.DeploymentStatusRunning && job.Version != nil && dep.JobVersion == *job.Version
}

// healthWait: how long a new instance runs before Diagnose says that it
// has not passed its check yet.
const healthWait = time.Minute

// judgeHealth: instances of a running deployment that have not become
// healthy yet, running instances of the current version the deployment
// marked unhealthy, and restarts by failing checks (check_restart) in the
// crash window.
func judgeHealth(a *app.App, job *api.Job, allocs []*api.AllocationListStub, now time.Time, deploying bool) *diagCheck {
	c := &diagCheck{Status: "ok", Link: uiAppLink(a.ID, "logs"), Docs: "/guide/concepts"}
	cur := uint64(0)
	if job.Version != nil {
		cur = *job.Version
	}
	unhealthy, restarted, waiting := map[string]int{}, map[string]int{}, map[string]time.Duration{}
	running := 0
	for _, al := range allocs {
		if al.ClientStatus != api.AllocClientStatusRunning || al.DesiredStatus != api.AllocDesiredStatusRun {
			continue
		}
		running++
		if al.JobVersion == cur && al.DeploymentStatus != nil && al.DeploymentStatus.Healthy != nil && !*al.DeploymentStatus.Healthy {
			unhealthy[al.TaskGroup]++
		}
		if sv := a.Service(al.TaskGroup); deploying && al.JobVersion == cur && (al.DeploymentStatus == nil || al.DeploymentStatus.Healthy == nil) && sv != nil && (sv.Port > 0 || sv.Check != nil) {
			var started time.Time // of its newest task
			for _, ts := range al.TaskStates {
				if ts != nil && ts.State == "running" && ts.StartedAt.After(started) {
					started = ts.StartedAt
				}
			}
			if d := now.Sub(started); !started.IsZero() && d >= healthWait {
				waiting[al.TaskGroup] = max(waiting[al.TaskGroup], d)
			}
		}
		for _, ts := range al.TaskStates {
			if ts == nil {
				continue
			}
			for _, ev := range ts.Events {
				if ev.Type == api.TaskRestartSignal && now.Sub(time.Unix(0, ev.Time)) <= crashWindow &&
					strings.Contains(strings.ToLower(ev.RestartReason+ev.DisplayMessage), "health") {
					restarted[al.TaskGroup]++
				}
			}
		}
	}
	checked := 0
	for _, sv := range a.Services {
		if sv.Port > 0 || sv.Check != nil {
			checked++
		}
	}
	for _, g := range slices.Sorted(maps.Keys(unhealthy)) {
		c.Items = append(c.Items, fmt.Sprintf("service %s: %d %s failing %s health check", g, unhealthy[g], plural(unhealthy[g], "instance"), checkTypeOf(a.Service(g))))
	}
	for _, g := range slices.Sorted(maps.Keys(restarted)) {
		c.Items = append(c.Items, fmt.Sprintf("service %s: restarted %d %s in %s by a failing health check", g, restarted[g], plural(restarted[g], "time"), crashWindow))
	}
	for _, g := range slices.Sorted(maps.Keys(waiting)) {
		c.Items = append(c.Items, fmt.Sprintf("service %s: runs for %s and has not passed %s health check yet", g, agoDur(waiting[g]), checkTypeOf(a.Service(g))))
	}
	switch {
	case len(unhealthy) > 0:
		c.Status = "fail"
		c.Finding = strings.Join(c.Items, "; ")
		c.Why = "the edge sends no traffic to an instance whose check fails, and a deploy waiting for healthy instances fails"
		c.Action = "check that the app listens on the service's port and that the health path answers 2xx/3xx (health checks send X-Forwarded-Proto: https)"
	case len(waiting) > 0:
		c.Status = "warn"
		c.Finding = strings.Join(c.Items, "; ")
		c.Why = "the deploy waits for it until the start timeout and then fails"
		c.Action = "an app that starts slowly needs only time; otherwise check that it listens on the service's port on all addresses and that the health path answers 2xx/3xx"
	case len(restarted) > 0:
		c.Status = "warn"
		c.Finding = strings.Join(c.Items, "; ")
		c.Why = "check_restart restarts an instance after its health check fails a few times"
		c.Action = "look at the Logs tab around the restarts; a slow start needs a longer health grace"
	case checked == 0:
		c.Finding = "no service has a health check (workers without one are judged by running alone)"
	case running == 0:
		if !a.IsPaused() {
			c.Status = "unknown"
		}
		c.Finding = "no instance runs, so no health check does"
	case deploying:
		c.Finding = "no failing health check; the deploy waits for its instances"
	default:
		c.Finding = "every running instance passes its health check"
	}
	return c
}

func checkTypeOf(sv *app.Service) string {
	if sv != nil && sv.Check != nil {
		return "its " + sv.Check.Kind()
	}
	return "its"
}

// ---------- memory ----------

func diagMemory(ctx context.Context, e *diagEnv) *diagCheck {
	allocs, err := e.allocs()
	if isNotFound(err) {
		return nil
	} else if err != nil {
		return unknownDiag("the app's instances", err)
	}
	ooms := countOOMs(allocs, e.now) // list stubs carry the task events
	pct, perr := e.memoryUse(ctx)
	c := judgeMemory(e.a, ooms, pct, perr)
	if c.Status == "fail" || c.Status == "warn" {
		names := slices.Concat(slices.Collect(maps.Keys(ooms)), overUse(pct, 90))
		slices.Sort(names)
		c.Fix = memoryFix(e.a, slices.Compact(names))
	}
	return c
}

// countOOMs: OOM kills per service in the last hour.
func countOOMs(allocs []*api.AllocationListStub, now time.Time) map[string]int {
	out := map[string]int{}
	for _, al := range allocs {
		for _, ts := range al.TaskStates {
			if ts == nil {
				continue
			}
			for _, ev := range ts.Events {
				if ev.Type == api.TaskTerminated && (ev.Details["oom_killed"] == "true" || strings.Contains(ev.DisplayMessage, "OOM")) &&
					now.Sub(time.Unix(0, ev.Time)) <= time.Hour {
					out[al.TaskGroup]++
				}
			}
		}
	}
	return out
}

// memoryUse: the busiest instance's memory per service, in percent of its
// limit (memory_max_mb when set, else the reservation).
func (e *diagEnv) memoryUse(ctx context.Context) (map[string]float64, error) {
	prom, err := e.prom()
	if err != nil {
		return nil, err
	}
	sel := fmt.Sprintf(`namespace="default",job=%s`, strconv.Quote(e.a.ID))
	res, err := promQuery(ctx, prom, fmt.Sprintf(`max by (task_group) (nomad_client_allocs_memory_usage{%[1]s} / nomad_client_allocs_memory_allocated{%[1]s})`, sel))
	if err != nil {
		return nil, err
	}
	out := map[string]float64{}
	for _, m := range res {
		if math.IsNaN(m.Value) {
			continue
		}
		g := m.Metric["task_group"]
		pct := 100 * m.Value
		if sv := e.a.Service(g); sv != nil && sv.Bursts() {
			pct = pct * float64(sv.MemoryMB) / float64(sv.MemoryMaxMB)
		}
		out[g] = pct
	}
	return out, nil
}

func judgeMemory(a *app.App, ooms map[string]int, pct map[string]float64, perr error) *diagCheck {
	c := &diagCheck{Status: "ok", Link: uiAppLink(a.ID, "metrics"), Docs: "/guide/rightsizing"}
	limit := func(g string) string {
		if sv := a.Service(g); sv != nil {
			if sv.Bursts() {
				return fmt.Sprintf("its limit of %d MB (memory_max_mb)", sv.MemoryMaxMB)
			}
			return fmt.Sprintf("its %d MB (memory_mb)", sv.MemoryMB)
		}
		return "its memory"
	}
	var high []string
	for _, g := range slices.Sorted(maps.Keys(ooms)) {
		c.Items = append(c.Items, fmt.Sprintf("service %s: killed %d %s for running out of memory in the last hour", g, ooms[g], plural(ooms[g], "time")))
	}
	for _, g := range slices.Sorted(maps.Keys(pct)) {
		if pct[g] >= 90 {
			high = append(high, g)
			c.Items = append(c.Items, fmt.Sprintf("service %s uses %.0f%% of %s", g, pct[g], limit(g)))
		}
	}
	switch {
	case len(ooms) > 0:
		c.Status = "fail"
		c.Finding = strings.Join(c.Items, "; ")
		c.Why = "an instance over its memory limit is killed and restarted, losing its requests"
		c.Action = "raise the service's memory (Edit → Resources, or the Metrics tab's right-sizing), or look for a leak"
	case len(high) > 0:
		c.Status = "warn"
		c.Finding = strings.Join(c.Items, "; ")
		c.Why = "above 100% the instance is killed"
		c.Action = "raise the service's memory before it runs out (the Metrics tab's right-sizing suggests a value)"
	case perr != nil:
		c.Status = "unknown"
		c.Finding = "no OOM kills in the last hour; memory use unknown (no metrics: " + truncate(perr.Error(), 120) + ")"
	case len(pct) == 0:
		c.Finding = "no OOM kills in the last hour; no memory measurements yet"
	default:
		top := 0.0
		for _, v := range pct {
			top = max(top, v)
		}
		c.Finding = fmt.Sprintf("no OOM kills in the last hour; the busiest instance uses %.0f%% of its memory", top)
	}
	return c
}

// ---------- CPU ----------

func diagCPU(ctx context.Context, e *diagEnv) *diagCheck {
	if _, err := e.job(); isNotFound(err) {
		return nil
	}
	prom, err := e.prom()
	if err != nil {
		return &diagCheck{Status: "unknown", Finding: "no metrics: " + truncate(err.Error(), 160), Link: uiAppLink(e.a.ID, "metrics")}
	}
	sel := fmt.Sprintf(`namespace="default",job=%s`, strconv.Quote(e.a.ID))
	use, err := promQuery(ctx, prom, fmt.Sprintf(`100 * max by (task_group) (nomad_client_allocs_cpu_total_ticks{%[1]s} / nomad_client_allocs_cpu_allocated{%[1]s})`, sel))
	if err != nil {
		return unknownDiag("CPU metrics", err)
	}
	// Throttled time is cumulative nanoseconds: its rate is the share of
	// each second the instance waited for CPU.
	thr, err := promQuery(ctx, prom, fmt.Sprintf(`max by (task_group) (rate(nomad_client_allocs_cpu_throttled_time{%s}[5m])) / 1e9`, sel))
	if err != nil {
		return unknownDiag("CPU metrics", err)
	}
	toMap := func(ss []promSample) map[string]float64 {
		m := map[string]float64{}
		for _, s := range ss {
			if !math.IsNaN(s.Value) && !math.IsInf(s.Value, 0) {
				m[s.Metric["task_group"]] = s.Value
			}
		}
		return m
	}
	used, throttled := toMap(use), toMap(thr)
	c := judgeCPU(e.a, used, throttled)
	if c.Status != "ok" {
		names := slices.Concat(overUse(throttled, 0.1), overUse(used, 100))
		slices.Sort(names)
		c.Fix = cpuFix(e.a, slices.Compact(names))
	}
	return c
}

// judgeCPU: use in percent of the reservation and the share of time
// throttled, per service.
func judgeCPU(a *app.App, use, throttled map[string]float64) *diagCheck {
	c := &diagCheck{Status: "ok", Link: uiAppLink(a.ID, "metrics"), Docs: "/guide/rightsizing"}
	for _, g := range slices.Sorted(maps.Keys(throttled)) {
		switch t := throttled[g]; {
		case t >= 0.5:
			c.Status = "fail"
			c.Items = append(c.Items, fmt.Sprintf("service %s waits for CPU %.0f%% of the time (throttled)", g, 100*t))
		case t >= 0.1:
			c.Status = worstOf(c.Status, "warn")
			c.Items = append(c.Items, fmt.Sprintf("service %s waits for CPU %.0f%% of the time (throttled)", g, 100*t))
		}
	}
	for _, g := range slices.Sorted(maps.Keys(use)) {
		if use[g] >= 100 {
			c.Status = worstOf(c.Status, "warn")
			c.Items = append(c.Items, fmt.Sprintf("service %s uses %.0f%% of its reserved CPU", g, use[g]))
		}
	}
	if c.Status != "ok" {
		c.Finding = strings.Join(c.Items, "; ")
		c.Why = "a service above its CPU reservation gets only what its node has to spare: under load it slows down"
		c.Action = "raise the service's cpu (the Metrics tab's right-sizing suggests a value) or add instances"
		return c
	}
	if len(use) == 0 {
		c.Finding = "no CPU measurements yet"
		return c
	}
	top := 0.0
	for _, v := range use {
		top = max(top, v)
	}
	c.Finding = fmt.Sprintf("no throttling; the busiest instance uses %.0f%% of its reserved CPU", top)
	return c
}

// ---------- the edge: DNS, certificates, routes ----------

// diagDomain is what the edge check found for one domain.
type diagDomain struct {
	Domain, Service string
	DNS, DNSText    string // dnsVerdict's status and sentence
	Cert            *certView
	Running         int  // the service's running instances
	Held            bool // paused, asleep or in maintenance: the edge answers on purpose
}

func diagEdge(ctx context.Context, e *diagEnv) *diagCheck {
	var doms []diagDomain
	for _, sv := range e.a.Services {
		if sv.Layer4() {
			continue
		}
		for _, d := range sv.Domains {
			held := e.a.IsPaused() || e.a.Asleep(sv.Name) || (sv.Maintenance != nil && sv.Maintenance.Enabled)
			doms = append(doms, diagDomain{Domain: strings.ToLower(d), Service: sv.Name, Held: held})
		}
	}
	if len(doms) == 0 {
		return nil
	}
	nodes, job, err := e.s.edgeState(ctx)
	if err != nil {
		return unknownDiag("the edge", err)
	}
	var edgeIPs []string
	for _, n := range nodes {
		if n.PublicIP != "" && !slices.Contains(edgeIPs, n.PublicIP) {
			edgeIPs = append(edgeIPs, n.PublicIP)
		}
	}
	// Running instances per service (the route serves only those).
	running := map[string]int{}
	if allocs, err := e.allocs(); err == nil {
		for _, al := range allocs {
			if al.ClientStatus == api.AllocClientStatusRunning && al.DesiredStatus == api.AllocDesiredStatusRun {
				running[al.TaskGroup]++
			}
		}
	}
	var names []string
	for _, d := range doms {
		names = append(names, d.Domain)
	}
	certs := e.s.diagCerts(ctx, nodes, job, names)
	var wg sync.WaitGroup
	for i := range doms {
		d := &doms[i]
		d.Running = running[d.Service]
		if c, ok := certs[d.Domain]; ok {
			d.Cert = &c
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			addrs, lerr := e.s.hostLookup(ctx, d.Domain)
			d.DNS, d.DNSText = dnsVerdict(d.Domain, d.Domain, addrs, lerr, edgeIPs)
		}()
	}
	wg.Wait()
	healthyEdge := slices.ContainsFunc(nodes, func(n edgeNodeView) bool { return n.Healthy })
	return judgeEdge(e.a, doms, healthyEdge)
}

// diagCerts: the edge's certificates for domains, from the Edge page's
// recent check when there is one, else probed now.
func (s *Server) diagCerts(ctx context.Context, nodes []edgeNodeView, job *api.Job, domains []string) map[string]certView {
	out := map[string]certView{}
	if s.certMu.TryLock() {
		if s.certs != nil && time.Since(s.certAt) < certCacheFor {
			if cs, ok := s.certs["certificates"].([]certView); ok {
				for _, c := range cs {
					if slices.Contains(domains, c.Domain) {
						out[c.Domain] = c
					}
				}
			}
		}
		s.certMu.Unlock()
	}
	var todo []string
	for _, d := range domains {
		if _, ok := out[d]; !ok && !slices.Contains(todo, d) {
			todo = append(todo, d)
		}
	}
	i := slices.IndexFunc(nodes, func(n edgeNodeView) bool { return n.Healthy && n.Address != "" })
	if len(todo) == 0 || i < 0 {
		return out
	}
	for _, c := range s.probeDomains(ctx, nodes[i], job, todo) {
		out[c.Domain] = c
	}
	return out
}

func judgeEdge(a *app.App, doms []diagDomain, healthyEdge bool) *diagCheck {
	c := &diagCheck{Status: "ok", Link: "#/edge", Docs: "/guide/domains"}
	if !healthyEdge {
		c.Status = "fail"
		c.Finding = "no edge node is healthy: no domain is served"
		c.Why = "every request to the app's domains goes through the edge"
		c.Action = "see the Edge page and the Cluster page's health checks"
		return c
	}
	var dnsBad, certBad, routeBad []string
	for _, d := range doms {
		var parts []string
		switch d.DNS {
		case "ok":
			parts = append(parts, "DNS ok")
		case "missing":
			c.Status = "fail"
			dnsBad = append(dnsBad, d.Domain)
			parts = append(parts, d.DNSText)
		case "elsewhere":
			c.Status = worstOf(c.Status, "warn")
			dnsBad = append(dnsBad, d.Domain)
			parts = append(parts, d.DNSText+" (expected behind a CDN or proxy)")
		default:
			parts = append(parts, d.DNSText)
		}
		if ct := d.Cert; ct != nil {
			switch ct.Status {
			case "ok":
				parts = append(parts, fmt.Sprintf("certificate ok (%d days left)", ct.DaysLeft))
			case "expiring", "pending":
				c.Status = worstOf(c.Status, "warn")
				certBad = append(certBad, d.Domain)
				parts = append(parts, "certificate "+ct.Status+certNote(ct))
			default:
				c.Status = "fail"
				certBad = append(certBad, d.Domain)
				parts = append(parts, "certificate "+ct.Status+certNote(ct))
			}
		}
		switch {
		case d.Held:
			parts = append(parts, "route held (paused, asleep or in maintenance)")
		case d.Running == 0:
			c.Status = "fail"
			routeBad = append(routeBad, d.Domain)
			parts = append(parts, "no running instance behind the route")
		default:
			parts = append(parts, fmt.Sprintf("route to service %s (%d running)", d.Service, d.Running))
		}
		c.Items = append(c.Items, d.Domain+": "+strings.Join(parts, "; "))
	}
	switch {
	case len(dnsBad)+len(certBad)+len(routeBad) == 0:
		c.Finding = fmt.Sprintf("%d %s: DNS points at the edge, certificates are valid, routes have instances", len(doms), plural(len(doms), "domain"))
		return c
	default:
		var f []string
		if len(dnsBad) > 0 {
			f = append(f, "DNS: "+strings.Join(dnsBad, ", "))
		}
		if len(certBad) > 0 {
			f = append(f, "certificate: "+strings.Join(certBad, ", "))
		}
		if len(routeBad) > 0 {
			f = append(f, "no instance: "+strings.Join(routeBad, ", "))
		}
		c.Finding = "problems with " + strings.Join(f, "; ")
	}
	c.Why = "users reach the app only through a name that resolves to the edge, with a valid certificate and a route to a running instance"
	switch {
	case len(dnsBad) > 0:
		c.Action = "create an A record for each domain pointing at the edge's public addresses (Edge page), or let flotila manage DNS records (project settings → Domains)"
	case len(certBad) > 0:
		c.Action = "the edge gets certificates over ACME once DNS points at it; the Edge page shows Caddy's certificate errors"
	default:
		c.Action = "see the Instances check: the route answers 502 until an instance runs"
		c.Link = uiAppLink(a.ID, "")
	}
	return c
}

func certNote(c *certView) string {
	switch {
	case c.ACMEError != "":
		return ": " + truncate(c.ACMEError, 160)
	case c.Error != "":
		return ": " + truncate(c.Error, 160)
	}
	return ""
}

// ---------- traffic: 5xx and latency against the rules and SLOs ----------

// diagTraffic is one web service's edge numbers over 5 minutes.
type diagTrafficSvc struct {
	Service            string
	RPS, ErrPct, P95ms float64
	ErrLimit, LatLimit float64 // the alert rules' thresholds in the app's scope
	SLO                *sloView
}

func diagTraffic(ctx context.Context, e *diagEnv) *diagCheck {
	var svcs []*app.Service
	for i := range e.a.Services {
		if sv := &e.a.Services[i]; len(sv.Domains) > 0 && !sv.Layer4() {
			svcs = append(svcs, sv)
		}
	}
	if len(svcs) == 0 {
		return nil
	}
	prom, err := e.prom()
	if err != nil {
		return &diagCheck{Status: "unknown", Finding: "no edge metrics: " + truncate(err.Error(), 160), Link: uiAppLink(e.a.ID, "traffic")}
	}
	rules, _ := e.rules()
	th := scopeThresholds(rules, []string{"error_rate", "latency_high"}, e.a.Project, e.a.Environment, e.a.Name)
	out := make([]diagTrafficSvc, len(svcs))
	for i, sv := range svcs {
		h := `handler="subroute",host=~` + hostRegex(sv.Domains)
		v := diagTrafficSvc{Service: sv.Name, ErrLimit: th["error_rate"].Threshold, LatLimit: th["latency_high"].Threshold}
		qs := []string{
			fmt.Sprintf(`sum(rate(caddy_http_requests_total{%s}[%s]))`, h, edgeWindow),
			fmt.Sprintf(`sum(rate(caddy_http_request_duration_seconds_count{%s,code=~"5.."}[%s]))`, h, edgeWindow),
			fmt.Sprintf(`histogram_quantile(0.95, sum by (le) (rate(caddy_http_request_duration_seconds_bucket{%s}[%s])))`, h, edgeWindow),
		}
		vals := make([]float64, len(qs))
		for j, q := range qs {
			res, err := promQuery(ctx, prom, q)
			if err != nil {
				return unknownDiag("edge metrics", err)
			}
			if len(res) > 0 && !math.IsNaN(res[0].Value) {
				vals[j] = res[0].Value
			}
		}
		v.RPS = vals[0]
		if v.RPS > 0 {
			v.ErrPct = 100 * vals[1] / v.RPS
		}
		v.P95ms = 1000 * vals[2]
		out[i] = v
	}
	if targets := appSLOTargets(e.a); len(targets) > 0 {
		if views, err := e.s.measureSLOs(ctx, targets); err == nil {
			for i := range views {
				for j := range out {
					if out[j].Service == views[i].Service {
						out[j].SLO = &views[i]
					}
				}
			}
		}
	}
	return judgeTraffic(e.a, out)
}

// scopeThresholds: per kind the enabled rule with the lowest threshold in
// a workload's scope (project, environment, name), else the kind's default.
func scopeThresholds(rules []*store.AlertRule, kinds []string, project, env, name string) map[string]dbHealthRule {
	out := map[string]dbHealthRule{}
	for _, r := range rules {
		if r.Disabled || !slices.Contains(kinds, r.Kind) || (r.Project != "" && r.Project != project) ||
			(r.Environment != "" && r.Environment != env) || (r.App != "" && r.App != name) {
			continue
		}
		if cur, ok := out[r.Kind]; !ok || r.Threshold < cur.Threshold {
			out[r.Kind] = dbHealthRule{Rule: r.Name, Threshold: r.Threshold, ForSeconds: r.For}
		}
	}
	for _, k := range kinds {
		if _, ok := out[k]; !ok && rules == nil {
			if kd, ok := kindOf(k); ok {
				out[k] = dbHealthRule{Rule: k, Threshold: kd.Threshold, ForSeconds: kd.For}
			}
		}
	}
	return out
}

func judgeTraffic(a *app.App, svcs []diagTrafficSvc) *diagCheck {
	c := &diagCheck{Status: "ok", Link: uiAppLink(a.ID, "traffic"), Docs: "/guide/slo"}
	quiet := 0
	for _, v := range svcs {
		var parts []string
		if v.RPS*60 < 1 {
			quiet++
			parts = append(parts, "under a request a minute: too few to judge")
		} else {
			parts = append(parts, fmt.Sprintf("%.1f req/s, %.1f%% 5xx, p95 %.0f ms", v.RPS, v.ErrPct, v.P95ms))
			if v.ErrLimit > 0 && v.ErrPct >= v.ErrLimit {
				c.Status = "fail"
				parts = append(parts, fmt.Sprintf("5xx over the alert's %g%%", v.ErrLimit))
			} else if v.ErrPct >= 1 {
				c.Status = worstOf(c.Status, "warn")
				parts = append(parts, "some 5xx")
			}
			if v.LatLimit > 0 && v.P95ms >= v.LatLimit {
				c.Status = worstOf(c.Status, "warn")
				parts = append(parts, fmt.Sprintf("p95 over the alert's %g ms", v.LatLimit))
			}
		}
		if s := v.SLO; s != nil && s.Error == "" {
			for _, o := range s.Objectives {
				switch {
				case o.Exhausted:
					c.Status = "fail"
					parts = append(parts, fmt.Sprintf("%s objective %s: error budget used up", o.Kind, o.Objective))
				case o.Fast:
					c.Status = "fail"
					parts = append(parts, fmt.Sprintf("%s objective %s: burning the error budget fast", o.Kind, o.Objective))
				case o.Slow:
					c.Status = worstOf(c.Status, "warn")
					parts = append(parts, fmt.Sprintf("%s objective %s: burning the error budget", o.Kind, o.Objective))
				default:
					parts = append(parts, fmt.Sprintf("%s objective %s: %.0f%% of the budget left", o.Kind, o.Objective, 100*max(o.BudgetLeft, 0)))
				}
			}
		}
		c.Items = append(c.Items, "service "+v.Service+": "+strings.Join(parts, "; "))
	}
	switch {
	case c.Status != "ok":
		c.Finding = strings.Join(c.Items, " · ")
		c.Why = "users see errors or slow pages"
		c.Action = "look at the Traffic tab for the failing paths and the Logs tab for the errors; a recent deploy may be the cause (Deploys tab: roll back)"
	case quiet == len(svcs):
		c.Finding = "too few requests in the last 5 minutes to judge"
	default:
		c.Finding = "errors and latency under the alert rules' thresholds" + map[bool]string{true: " and within the objectives", false: ""}[slices.ContainsFunc(svcs, func(v diagTrafficSvc) bool { return v.SLO != nil })]
	}
	return c
}

// ---------- linked databases ----------

// diagDB is a linked database's state.
type diagDB struct {
	ID, Name, Kind string
	Missing        bool
	Healthy        bool
	Health         *store.DBHealth
	ConnLimit      float64 // db_connections threshold, percent
	Alerts         []dbHealthAlert
}

func diagDatabases(_ context.Context, e *diagEnv) *diagCheck {
	if len(e.a.Databases) == 0 {
		return nil
	}
	rules, _ := e.rules()
	st, _ := e.notify()
	out := make([]diagDB, len(e.a.Databases))
	var wg sync.WaitGroup
	for i, l := range e.a.Databases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v := diagDB{ID: l.DB, Name: cmp.Or(l.Name, l.DB), Kind: l.Kind}
			d, err := e.s.store.GetDB(l.DB)
			if err != nil {
				v.Missing = true
				out[i] = v
				return
			}
			v.Name, v.Kind = d.Name, d.Kind
			v.Healthy = e.s.dbHealthy(d.ID)
			if h, err := e.s.store.GetDBHealth(d.ID); err == nil {
				v.Health = h
			}
			v.ConnLimit = dbHealthThresholds(rules, d)["db_connections"].Threshold
			if st != nil {
				v.Alerts = dbAlerts(st, d.ID)
			}
			out[i] = v
		}()
	}
	wg.Wait()
	return judgeDatabases(e.a, out)
}

func judgeDatabases(a *app.App, dbs []diagDB) *diagCheck {
	c := &diagCheck{Status: "ok", Docs: "/guide/databases"}
	var bad []string
	for _, d := range dbs {
		var parts []string
		switch {
		case d.Missing:
			c.Status = "fail"
			bad = append(bad, d.Name)
			parts = append(parts, "does not exist")
		case !d.Healthy:
			c.Status = "fail"
			bad = append(bad, d.Name)
			parts = append(parts, "no healthy instance")
		default:
			parts = append(parts, "running")
		}
		if h := d.Health; h != nil && h.MaxConnections > 0 {
			pct := 100 * float64(h.Connections) / float64(h.MaxConnections)
			parts = append(parts, fmt.Sprintf("%d of %d connections", h.Connections, h.MaxConnections))
			if d.ConnLimit > 0 && pct >= d.ConnLimit {
				c.Status = worstOf(c.Status, "warn")
				bad = append(bad, d.Name)
			}
		}
		for _, al := range d.Alerts {
			if al.State == "firing" {
				c.Status = worstOf(c.Status, "warn")
				bad = append(bad, d.Name)
				parts = append(parts, "alert "+al.Kind+" firing")
			}
		}
		c.Items = append(c.Items, d.Name+" ("+cmp.Or(d.Kind, "?")+"): "+strings.Join(parts, ", "))
	}
	slices.Sort(bad)
	bad = slices.Compact(bad)
	if c.Status == "ok" {
		c.Finding = fmt.Sprintf("%d linked %s running and healthy", len(dbs), plural(len(dbs), "database"))
		return c
	}
	c.Finding = "problems with " + strings.Join(bad, ", ") + ": " + strings.Join(c.Items, "; ")
	c.Why = "the app's queries fail or wait while a linked database is down or out of connections"
	c.Action = "open the database's page: its Overview shows the instances, the Health card connections and long transactions"
	for _, d := range dbs {
		if d.Name == bad[0] && !d.Missing {
			c.Link = "#/addons/" + d.ID
		}
	}
	return c
}

// ---------- env references, secrets, files ----------

func diagEnvRefs(_ context.Context, e *diagEnv) *diagCheck {
	// A fresh copy: resolving sets transient fields.
	a, err := e.s.store.Get(e.a.ID)
	if err != nil {
		return unknownDiag("the app", err)
	}
	var errs []string
	if err := e.s.resolveEnv(a); err != nil {
		errs = append(errs, "env: "+err.Error())
	}
	if err := e.s.resolveFiles(a); err != nil {
		errs = append(errs, "config files: "+err.Error())
	}
	if err := checkBuildSecrets(a); err != nil {
		errs = append(errs, "build secrets: "+err.Error())
	}
	return judgeEnvRefs(a, errs)
}

func judgeEnvRefs(a *app.App, errs []string) *diagCheck {
	c := &diagCheck{Status: "ok", Link: uiAppLink(a.ID, "config"), Docs: "/guide/env"}
	if len(errs) == 0 {
		switch {
		case a.DerivedEnv() || a.HasFileRefs():
			c.Finding = "every reference resolves (env groups, ${{…}} references, external secrets, config files)"
		default:
			c.Finding = "no references to resolve"
		}
		return c
	}
	c.Status = "fail"
	for _, e := range errs {
		c.Items = append(c.Items, truncate(e, 300))
	}
	c.Finding = strings.Join(c.Items, "; ")
	c.Why = "the next deploy refuses an env that does not resolve, and the running instances keep the last resolved values"
	c.Action = "fix the reference (Settings tab → Environment variables, the env group or the secret store), then redeploy"
	return c
}

// ---------- volumes ----------

func diagVolumes(_ context.Context, e *diagEnv) *diagCheck {
	var names []string
	for _, sv := range e.a.Services {
		for _, v := range sv.OwnVolumes() {
			names = append(names, e.a.VolumeName(sv.Name, v.Name))
		}
	}
	if len(names) == 0 {
		return nil
	}
	st, _, err := e.s.store.VolumeUsageState()
	if err != nil {
		return unknownDiag("volume measurements", err)
	}
	return judgeVolumes(e.a, e.s.ownerVolumes(e.a.ID, names), nodeDisks(st))
}

func judgeVolumes(a *app.App, vols []volumeView, disks []nodeDiskView) *diagCheck {
	c := &diagCheck{Status: "ok", Link: uiAppLink(a.ID, ""), Docs: "/guide/volumes"}
	measured := 0
	for _, v := range vols {
		if v.Bytes == nil {
			c.Items = append(c.Items, v.Name+": not measured yet")
			continue
		}
		measured++
		line := fmt.Sprintf("%s: %s", cmp.Or(v.Volume, v.Name), fmtBytes(*v.Bytes))
		if v.Error != "" {
			c.Status = worstOf(c.Status, "warn")
			line += ", measuring failed: " + v.Error
		}
		i := slices.IndexFunc(disks, func(d nodeDiskView) bool { return d.ID == v.Node || (d.NodeDisk != nil && d.Name == v.Node) })
		if i >= 0 && disks[i].NodeDisk != nil && disks[i].TotalBytes > 0 {
			d := disks[i]
			used := 100 - 100*float64(d.FreeBytes)/float64(d.TotalBytes)
			line += fmt.Sprintf(", node %s disk %.0f%% full", cmp.Or(d.Name, d.ID), used)
			switch {
			case used >= healthDiskFail || (d.DaysToFull != nil && *d.DaysToFull < 3):
				c.Status = "fail"
			case used >= healthDiskWarn || (d.DaysToFull != nil && *d.DaysToFull < 14):
				c.Status = worstOf(c.Status, "warn")
			}
			if d.DaysToFull != nil {
				line += fmt.Sprintf(", full in about %.0f days", *d.DaysToFull)
			}
		}
		c.Items = append(c.Items, line)
	}
	switch {
	case c.Status != "ok":
		c.Finding = strings.Join(c.Items, "; ")
		c.Why = "a volume whose disk fills up stops taking writes: the app fails"
		c.Action = "delete data the app no longer needs, grow the node's disk, or see Cluster → Volumes"
	case measured == 0:
		c.Finding = "volumes not measured yet (hourly)"
	default:
		c.Finding = strings.Join(c.Items, "; ")
	}
	return c
}

// ---------- alerts ----------

func diagAlerts(_ context.Context, e *diagEnv) *diagCheck {
	st, err := e.notify()
	if err != nil {
		return unknownDiag("the alerts", err)
	}
	return judgeAlerts(e.a, alertsAbout(st, e.a.ID, func(string) bool { return true }))
}

func judgeAlerts(a *app.App, alerts []dbHealthAlert) *diagCheck {
	c := &diagCheck{Status: "ok", Link: "#/notifications", Docs: "/guide/notifications"}
	firing, silenced, pending := 0, 0, 0
	for _, al := range alerts {
		line := al.Kind
		if al.Rule != al.Kind {
			line += " (rule " + al.Rule + ")"
		}
		switch {
		case al.State == "firing" && al.Silenced:
			silenced++
			line += " firing, silenced"
		case al.State == "firing":
			firing++
			line += " firing"
		default:
			pending++
			line += " pending"
		}
		line += " since " + al.Since.UTC().Format("2006-01-02 15:04 UTC")
		if al.Detail != "" {
			line += ": " + truncate(al.Detail, 200)
		}
		c.Items = append(c.Items, line)
		if al.Runbook != "" && al.State == "firing" {
			c.Links = append(c.Links, diagLink{Label: "Runbook: " + al.Rule, URL: al.Runbook})
		}
	}
	switch {
	case firing > 0:
		c.Status = "fail"
		c.Finding = fmt.Sprintf("%d %s firing", firing, plural(firing, "alert"))
	case silenced+pending > 0:
		c.Status = "warn"
		c.Finding = fmt.Sprintf("%d silenced, %d pending", silenced, pending)
	default:
		c.Finding = "no alert firing or pending"
		return c
	}
	c.Why = "an alert rule saw this condition last long enough to notify"
	c.Action = "each alert's text says what it measured and its runbook what to do; the checks above usually show the cause"
	return c
}

// ---------- the image's vulnerabilities ----------

func diagImage(_ context.Context, e *diagEnv) *diagCheck {
	if e.a.Image == "" {
		return nil
	}
	set, err := e.s.store.ScanSettings()
	if err != nil {
		return unknownDiag("the scan settings", err)
	}
	res, _ := e.s.store.ScanResult(e.a.Image)
	return judgeImage(e.a, set, res, e.s.scanBlocked(e.a.Image))
}

func judgeImage(a *app.App, set *store.ScanSettings, res *store.ScanResult, blocked error) *diagCheck {
	c := &diagCheck{Status: "ok", Link: uiAppLink(a.ID, "security"), Docs: "/guide/scanning"}
	switch {
	case set == nil || !set.Enabled:
		c.Finding = "image scanning is off"
		return c
	case blocked != nil:
		c.Status = "fail"
		c.Finding = blocked.Error()
		c.Why = "the scanning policy refuses deploys of this image"
		c.Action = "update the base image or the packages with fixes (Security tab lists them), then build or deploy the new image"
		return c
	case res == nil:
		c.Finding = "the image is not scanned yet"
		return c
	case res.Error != "":
		c.Status = "warn"
		c.Finding = "the last scan failed: " + truncate(res.Error, 200)
		return c
	}
	crit, high := res.Counts["CRITICAL"], res.Counts["HIGH"]
	if crit+high > 0 {
		c.Status = "warn"
		c.Finding = fmt.Sprintf("%d critical and %d high vulnerabilities in the image", crit, high)
		c.Action = "the Security tab lists them with the versions that fix them"
		return c
	}
	c.Finding = "no critical or high vulnerabilities in the last scan"
	return c
}

// ---------- freezes and approvals ----------

func diagChanges(_ context.Context, e *diagEnv) *diagCheck {
	f := e.s.frozenIn(e.a.Project, e.a.Environment, e.now)
	var pending []*store.Approval
	if p, err := e.s.store.GetProject(e.a.Project); err == nil && p.ProtectionOf(e.a.Environment) != nil {
		all, err := e.s.store.ListApprovals()
		if err != nil {
			return unknownDiag("the approvals", err)
		}
		for _, ap := range all {
			if ap.Target == e.a.ID && ap.Status == store.ApprovalPending {
				pending = append(pending, ap)
			}
		}
	}
	return judgeChanges(e.a, f, pending, e.now)
}

func judgeChanges(a *app.App, f *app.FreezeState, pending []*store.Approval, now time.Time) *diagCheck {
	c := &diagCheck{Status: "ok", Docs: "/guide/approvals"}
	if f != nil {
		c.Status = "warn"
		line := fmt.Sprintf("deploys are frozen in %s until %s", a.Environment, f.Until.UTC().Format("2006-01-02 15:04 UTC"))
		if f.Reason != "" {
			line += " (" + f.Reason + ")"
		}
		c.Items = append(c.Items, line)
		c.Link = "#/p/" + a.Project + "/settings/safety"
		c.Docs = "/guide/freezes"
	}
	for _, ap := range pending {
		c.Status = "warn"
		c.Items = append(c.Items, fmt.Sprintf("a change by %s waits for approval since %s ago", cmp.Or(ap.RequestedBy, "someone"), agoDur(now.Sub(ap.Requested))))
		c.Link = "#/approvals"
	}
	if c.Status == "ok" {
		c.Finding = "no freeze in force and no change waiting for approval"
		return c
	}
	c.Finding = strings.Join(c.Items, "; ")
	c.Why = "a change held by a freeze or an approval does not reach the running app yet"
	c.Action = "an approver decides on the Approvals page; a freeze ends by itself (admins may override it)"
	return c
}

// ---------- error logs (logs scope) ----------

const diagLogWindow = 15 * time.Minute

func diagLogs(_ context.Context, e *diagEnv) *diagCheck {
	addr, err := e.s.logStore()
	if err != nil {
		return nil // central logs are not installed
	}
	q := url.Values{"project": {e.a.Project}, "environment": {e.a.Environment}, "app": {e.a.Name}, "level": {"error"}}
	filter, err := logFilter(identity{Role: auth.Admin}, q)
	if err != nil {
		return unknownDiag("the logs", err)
	}
	window := fmt.Sprintf("_time:%ds", int(diagLogWindow.Seconds()))
	rows, err := logQuery(addr, fmt.Sprintf("%s %s | stats count() n", filter, window))
	if err != nil {
		return unknownDiag("central logs", err)
	}
	n := 0
	if len(rows) > 0 {
		n, _ = strconv.Atoi(rows[0]["n"])
	}
	var samples []string
	if n > 0 {
		if rows, err := logQuery(addr, fmt.Sprintf("%s %s | sort by (_time desc) | limit 5 | fields _time, _msg, group", filter, window)); err == nil {
			for _, m := range rows {
				samples = append(samples, cmp.Or(m["group"], "?")+": "+truncate(strings.TrimSpace(m["_msg"]), logAlertSampleMax))
			}
		}
	}
	return judgeLogs(e.a, n, samples)
}

func judgeLogs(a *app.App, n int, samples []string) *diagCheck {
	q := url.Values{"project": {a.Project}, "environment": {a.Environment}, "app": {a.Name}, "level": {"error"}}
	c := &diagCheck{Status: "ok", Link: "#/logs?" + q.Encode(), Docs: "/guide/logs"}
	switch {
	case n == 0:
		c.Finding = fmt.Sprintf("no error lines in the last %s", agoDur(diagLogWindow))
	default:
		c.Status = "warn"
		c.Finding = fmt.Sprintf("%d error %s in the last %s", n, plural(n, "line"), agoDur(diagLogWindow))
		c.Items = samples
		c.Why = "error lines often name the cause the other checks only see the effect of"
		c.Action = "open the search for the whole lines and their context"
	}
	return c
}

// agoDur prints how long ago for people: 45s, 12m, 3h, 5h20m, 3 days.
func agoDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", max(int(d.Seconds()), 0))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		h, m := int(d.Hours()), int(d.Minutes())%60
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh%dm", h, m)
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}
