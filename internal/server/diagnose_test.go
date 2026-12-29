package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func diagApp() *app.App {
	return &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Image: "nginx:1",
		Services: []app.Service{{Name: "web", Port: 80, Count: 2, MemoryMB: 256, Domains: []string{"shop.example.com"}}, {Name: "worker", Count: 1, MemoryMB: 128}}}
}

func diagJob(counts map[string]int, version uint64) *api.Job {
	j := &api.Job{Version: &version}
	for _, n := range []string{"web", "worker"} {
		if c, ok := counts[n]; ok {
			name, c := n, c
			j.TaskGroups = append(j.TaskGroups, &api.TaskGroup{Name: &name, Count: &c})
		}
	}
	return j
}

func running(group string, version uint64, healthy *bool) *api.AllocationListStub {
	al := &api.AllocationListStub{TaskGroup: group, ClientStatus: "running", DesiredStatus: "run", JobVersion: version}
	if healthy != nil {
		al.DeploymentStatus = &api.AllocDeploymentStatus{Healthy: healthy}
	}
	return al
}

func ptrB(b bool) *bool { return &b }

func TestJudgeInstances(t *testing.T) {
	now := time.Now()
	a := diagApp()
	job := diagJob(map[string]int{"web": 2, "worker": 1}, 3)
	c := judgeInstances(a, job, []*api.AllocationListStub{running("web", 3, nil), running("web", 3, nil), running("worker", 3, nil)}, now)
	if c.Status != "ok" || c.Finding != "all 3 instances run" {
		t.Fatalf("all running: %+v", c)
	}
	c = judgeInstances(a, job, []*api.AllocationListStub{running("web", 3, nil), running("worker", 3, nil)}, now)
	if c.Status != "fail" || !strings.Contains(c.Finding, "2 of 3") || !strings.Contains(c.Finding, "web") {
		t.Fatalf("short: %+v", c)
	}
	c = judgeInstances(a, job, nil, now)
	if c.Status != "fail" || !strings.Contains(c.Finding, "no instance runs") {
		t.Fatalf("none: %+v", c)
	}
	// Restarts in the window: three make a crash loop.
	crashing := running("worker", 3, nil)
	crashing.TaskStates = map[string]*api.TaskState{"app": {Restarts: 3, LastRestart: now.Add(-time.Minute)}}
	c = judgeInstances(a, job, []*api.AllocationListStub{running("web", 3, nil), running("web", 3, nil), crashing}, now)
	if c.Status != "fail" || !strings.Contains(c.Finding, "crash loop: worker") || c.Link != "#/apps/shop--prod--web/logs" {
		t.Fatalf("crash loop: %+v", c)
	}
	crashing.TaskStates["app"].Restarts = 1
	c = judgeInstances(a, job, []*api.AllocationListStub{running("web", 3, nil), running("web", 3, nil), crashing}, now)
	if c.Status != "warn" {
		t.Fatalf("one restart: %+v", c)
	}
	// Old restarts do not count.
	crashing.TaskStates["app"] = &api.TaskState{Restarts: 9, LastRestart: now.Add(-time.Hour)}
	if c = judgeInstances(a, job, []*api.AllocationListStub{running("web", 3, nil), running("web", 3, nil), crashing}, now); c.Status != "ok" {
		t.Fatalf("old restarts: %+v", c)
	}
}

func TestJudgeState(t *testing.T) {
	now := time.Now()
	a := diagApp()
	if c := judgeState(a, now); c.Status != "ok" {
		t.Fatalf("normal: %+v", c)
	}
	a.Paused = &app.Pause{At: now.Add(-time.Hour), By: "ana"}
	if c := judgeState(a, now); c.Status != "warn" || !strings.Contains(c.Finding, "paused") || !strings.Contains(c.Finding, "ana") {
		t.Fatalf("paused: %+v", c)
	}
	a.Paused = nil
	a.Services[0].Maintenance = &app.Maintenance{Enabled: true}
	if c := judgeState(a, now); c.Status != "warn" || !strings.Contains(c.Finding, "maintenance") {
		t.Fatalf("maintenance: %+v", c)
	}
	a.Services[0].Maintenance = nil
	a.Sleeping = map[string]time.Time{"web": now.Add(-10 * time.Minute)}
	if c := judgeState(a, now); c.Status != "ok" || !strings.Contains(c.Finding, "asleep") {
		t.Fatalf("asleep is on purpose: %+v", c)
	}
}

func TestJudgeDeploy(t *testing.T) {
	a := diagApp()
	if c := judgeDeploy(a, progressView{Status: "none"}); c.Status != "warn" {
		t.Fatalf("none: %+v", c)
	}
	v := progressView{Status: "failed", Version: 4, Steps: []progressStep{{Key: "build", Status: "done"}, {Key: "rollout", Status: "failed", Detail: "1 of 2 healthy"}},
		Explain: &explanation{Kind: "oom", Reason: "service web ran out of memory (256 MB) and was killed", Hint: "raise the service's memory", Logs: []string{"killed"}}}
	c := judgeDeploy(a, v)
	if c.Status != "fail" || !strings.Contains(c.Finding, "version 4") || !strings.Contains(c.Finding, "rollout") || !strings.Contains(c.Finding, "ran out of memory") ||
		c.Action != "raise the service's memory" || len(c.Items) != 1 {
		t.Fatalf("failed: %+v", c)
	}
	c = judgeDeploy(a, progressView{Status: "waiting", Steps: []progressStep{{Key: "approval", Status: "waiting", Detail: "waits for an admin"}}})
	if c.Status != "warn" || c.Link != "#/approvals" {
		t.Fatalf("waiting: %+v", c)
	}
	if c := judgeDeploy(a, progressView{Status: "succeeded", Version: 2}); c.Status != "ok" {
		t.Fatalf("ok: %+v", c)
	}
}

func TestJudgeHealth(t *testing.T) {
	now := time.Now()
	a := diagApp()
	job := diagJob(map[string]int{"web": 2}, 5)
	c := judgeHealth(a, job, []*api.AllocationListStub{running("web", 5, ptrB(true)), running("web", 5, ptrB(false)), running("web", 4, ptrB(false))}, now, false)
	if c.Status != "fail" || !strings.Contains(c.Finding, "1 instance failing") {
		t.Fatalf("unhealthy: %+v", c)
	}
	al := running("web", 5, nil)
	al.TaskStates = map[string]*api.TaskState{"app": {State: "running", StartedAt: now.Add(-3 * time.Minute)}}
	if c := judgeHealth(a, job, []*api.AllocationListStub{al}, now, true); c.Status != "warn" || !strings.Contains(c.Finding, "service web: runs for 3m") {
		t.Fatalf("not healthy yet: %+v", c)
	}
	if c := judgeHealth(a, job, []*api.AllocationListStub{al}, now, false); c.Status != "ok" { // no deployment to judge it
		t.Fatalf("no deployment: %+v", c)
	}
	al.TaskStates["app"].StartedAt = now.Add(-20 * time.Second)
	if c := judgeHealth(a, job, []*api.AllocationListStub{al}, now, true); c.Status != "ok" || strings.Contains(c.Finding, "every") {
		t.Fatalf("just started: %+v", c)
	}
	al = running("web", 5, ptrB(true))
	al.TaskStates = map[string]*api.TaskState{"app": {Events: []*api.TaskEvent{{Type: api.TaskRestartSignal, Time: now.Add(-time.Minute).UnixNano(), RestartReason: "healthcheck: check \"web\" unhealthy"}}}}
	if c := judgeHealth(a, job, []*api.AllocationListStub{al}, now, false); c.Status != "warn" || !strings.Contains(c.Finding, "restarted 1 time") {
		t.Fatalf("check_restart: %+v", c)
	}
	al = running("web", 5, nil)
	al.ClientStatus = "failed"
	if c := judgeHealth(a, job, []*api.AllocationListStub{al}, now, false); c.Status != "unknown" || !strings.Contains(c.Finding, "no instance runs") {
		t.Fatalf("nothing runs: %+v", c)
	}
	if c := judgeHealth(a, job, []*api.AllocationListStub{running("web", 5, ptrB(true))}, now, false); c.Status != "ok" {
		t.Fatalf("ok: %+v", c)
	}
}

func TestJudgeMemoryAndCPU(t *testing.T) {
	now := time.Now()
	a := diagApp()
	oom := running("web", 1, nil)
	oom.TaskStates = map[string]*api.TaskState{"app": {Events: []*api.TaskEvent{{Type: api.TaskTerminated, Time: now.Add(-10 * time.Minute).UnixNano(), Details: map[string]string{"oom_killed": "true"}}}}}
	ooms := countOOMs([]*api.AllocationListStub{oom}, now)
	if ooms["web"] != 1 {
		t.Fatalf("ooms: %v", ooms)
	}
	if c := judgeMemory(a, ooms, nil, errors.New("no prometheus")); c.Status != "fail" || !strings.Contains(c.Finding, "running out of memory") {
		t.Fatalf("oom: %+v", c)
	}
	if c := judgeMemory(a, nil, map[string]float64{"web": 95}, nil); c.Status != "warn" || !strings.Contains(c.Finding, "256 MB") {
		t.Fatalf("high: %+v", c)
	}
	if c := judgeMemory(a, nil, nil, errors.New("no prometheus")); c.Status != "unknown" {
		t.Fatalf("no metrics: %+v", c)
	}
	if c := judgeMemory(a, nil, map[string]float64{"web": 40}, nil); c.Status != "ok" || !strings.Contains(c.Finding, "40%") {
		t.Fatalf("ok: %+v", c)
	}
	if c := judgeCPU(a, map[string]float64{"web": 50}, map[string]float64{"web": 0.6}); c.Status != "fail" || !strings.Contains(c.Finding, "60%") {
		t.Fatalf("throttled: %+v", c)
	}
	if c := judgeCPU(a, map[string]float64{"web": 130}, nil); c.Status != "warn" {
		t.Fatalf("over reservation: %+v", c)
	}
	if c := judgeCPU(a, map[string]float64{"web": 30}, map[string]float64{"web": 0}); c.Status != "ok" {
		t.Fatalf("ok: %+v", c)
	}
}

func TestJudgeEdge(t *testing.T) {
	a := diagApp()
	ok := diagDomain{Domain: "shop.example.com", Service: "web", DNS: "ok", DNSText: "resolves", Cert: &certView{Status: "ok", DaysLeft: 60}, Running: 2}
	if c := judgeEdge(a, []diagDomain{ok}, true); c.Status != "ok" {
		t.Fatalf("ok: %+v", c)
	}
	if c := judgeEdge(a, []diagDomain{ok}, false); c.Status != "fail" || !strings.Contains(c.Finding, "no edge node") {
		t.Fatalf("no edge: %+v", c)
	}
	bad := ok
	bad.DNS, bad.DNSText = "missing", "shop.example.com does not resolve"
	bad.Cert = &certView{Status: "missing", ACMEError: "no such host"}
	c := judgeEdge(a, []diagDomain{bad}, true)
	if c.Status != "fail" || !strings.Contains(c.Finding, "DNS: shop.example.com") || !strings.Contains(c.Action, "A record") {
		t.Fatalf("dns: %+v", c)
	}
	cdn := ok
	cdn.DNS = "elsewhere"
	if c := judgeEdge(a, []diagDomain{cdn}, true); c.Status != "warn" {
		t.Fatalf("cdn: %+v", c)
	}
	down := ok
	down.Running = 0
	if c := judgeEdge(a, []diagDomain{down}, true); c.Status != "fail" || !strings.Contains(c.Finding, "no instance") {
		t.Fatalf("no route: %+v", c)
	}
	down.Held = true
	if c := judgeEdge(a, []diagDomain{down}, true); c.Status != "ok" {
		t.Fatalf("held: %+v", c)
	}
	// dnsVerdict is shared with the apps domain check.
	if st, _ := dnsVerdict("x.example.com", "x.example.com", []string{"203.0.113.1"}, nil, []string{"203.0.113.1"}); st != "ok" {
		t.Fatal(st)
	}
}

func TestJudgeTraffic(t *testing.T) {
	a := diagApp()
	quiet := diagTrafficSvc{Service: "web", RPS: 0.001, ErrLimit: 5, LatLimit: 2000}
	if c := judgeTraffic(a, []diagTrafficSvc{quiet}); c.Status != "ok" || !strings.Contains(c.Finding, "too few") {
		t.Fatalf("quiet: %+v", c)
	}
	errs := diagTrafficSvc{Service: "web", RPS: 10, ErrPct: 12, P95ms: 300, ErrLimit: 5, LatLimit: 2000}
	if c := judgeTraffic(a, []diagTrafficSvc{errs}); c.Status != "fail" || !strings.Contains(c.Finding, "12.0% 5xx") {
		t.Fatalf("5xx: %+v", c)
	}
	slow := diagTrafficSvc{Service: "web", RPS: 10, P95ms: 2500, ErrLimit: 5, LatLimit: 2000}
	if c := judgeTraffic(a, []diagTrafficSvc{slow}); c.Status != "warn" {
		t.Fatalf("slow: %+v", c)
	}
	burn := diagTrafficSvc{Service: "web", RPS: 10, ErrLimit: 5, LatLimit: 2000,
		SLO: &sloView{Objectives: []objectiveView{{Kind: "availability", Objective: "99.9%", Fast: true}}}}
	if c := judgeTraffic(a, []diagTrafficSvc{burn}); c.Status != "fail" || !strings.Contains(c.Finding, "fast") {
		t.Fatalf("burn: %+v", c)
	}
	th := scopeThresholds(nil, []string{"error_rate"}, "shop", "prod", "web")
	if th["error_rate"].Threshold != 5 {
		t.Fatalf("default threshold: %+v", th)
	}
	rules := []*store.AlertRule{{Name: "error_rate", Kind: "error_rate", Threshold: 5}, {Name: "strict", Kind: "error_rate", Threshold: 1, Project: "shop"}, {Name: "other", Kind: "error_rate", Threshold: 0.5, Project: "blog"}}
	if th := scopeThresholds(rules, []string{"error_rate"}, "shop", "prod", "web"); th["error_rate"].Rule != "strict" {
		t.Fatalf("scoped: %+v", th)
	}
}

func TestJudgeDatabasesEnvVolumes(t *testing.T) {
	a := diagApp()
	dbs := []diagDB{{ID: "shop--prod--db", Name: "db", Kind: "postgres", Healthy: true, Health: &store.DBHealth{Connections: 90, MaxConnections: 100}, ConnLimit: 80}}
	c := judgeDatabases(a, dbs)
	if c.Status != "warn" || c.Link != "#/addons/shop--prod--db" || !strings.Contains(c.Finding, "90 of 100") {
		t.Fatalf("connections: %+v", c)
	}
	dbs = []diagDB{{ID: "shop--prod--gone", Name: "gone", Missing: true}}
	if c := judgeDatabases(a, dbs); c.Status != "fail" || !strings.Contains(c.Finding, "does not exist") {
		t.Fatalf("missing: %+v", c)
	}
	if c := judgeDatabases(a, []diagDB{{Name: "db", Kind: "redis", Healthy: true}}); c.Status != "ok" {
		t.Fatalf("ok: %+v", c)
	}
	if c := judgeEnvRefs(a, nil); c.Status != "ok" {
		t.Fatalf("env ok: %+v", c)
	}
	if c := judgeEnvRefs(a, []string{`env: ${{api.KEY}}: no app "api"`}); c.Status != "fail" || c.Link != "#/apps/shop--prod--web/config" {
		t.Fatalf("env: %+v", c)
	}
	size := int64(5 << 30)
	vols := []volumeView{{Name: "v1", Volume: "data", Node: "n1", Bytes: &size}}
	disk := []nodeDiskView{{ID: "id1", NodeDisk: &store.NodeDisk{Name: "n1", TotalBytes: 100 << 30, FreeBytes: 3 << 30}}}
	if c := judgeVolumes(a, vols, disk); c.Status != "fail" || !strings.Contains(c.Finding, "97% full") {
		t.Fatalf("volumes: %+v", c)
	}
	disk[0].FreeBytes = 60 << 30
	if c := judgeVolumes(a, vols, disk); c.Status != "ok" {
		t.Fatalf("volumes ok: %+v", c)
	}
	if c := judgeVolumes(a, []volumeView{{Name: "v1"}}, nil); c.Status != "ok" || !strings.Contains(c.Finding, "not measured") {
		t.Fatalf("unmeasured: %+v", c)
	}
}

func TestJudgeAlertsImageChangesLogs(t *testing.T) {
	now := time.Now()
	a := diagApp()
	st := &store.NotifyState{
		Firing: map[string]store.Alert{
			"crash_loop/shop--prod--web/worker":      {Event: "crash_loop", Detail: "crashed", Since: now},
			"memory_high/shop--prod--web/web#strict": {Event: "memory_high", Rule: "strict", Since: now, Silenced: true},
			"crash_loop/shop--prod--webshop/web":     {Event: "crash_loop", Since: now}, // another app with a longer name
		},
		Pending: map[string]time.Time{"error_rate/shop--prod--web/web": now},
	}
	al := alertsAbout(st, a.ID, func(string) bool { return true })
	if len(al) != 3 {
		t.Fatalf("alerts: %+v", al)
	}
	c := judgeAlerts(a, al)
	if c.Status != "fail" || c.Finding != "1 alert firing" || len(c.Items) != 3 {
		t.Fatalf("judge alerts: %+v", c)
	}
	if c := judgeAlerts(a, nil); c.Status != "ok" {
		t.Fatalf("no alerts: %+v", c)
	}
	on := &store.ScanSettings{Enabled: true}
	if c := judgeImage(a, nil, nil, nil); c.Status != "ok" || !strings.Contains(c.Finding, "off") {
		t.Fatalf("scanning off: %+v", c)
	}
	if c := judgeImage(a, on, &store.ScanResult{Counts: map[string]int{"CRITICAL": 2}}, errors.New("image nginx:1 has known vulnerabilities")); c.Status != "fail" {
		t.Fatalf("blocked: %+v", c)
	}
	if c := judgeImage(a, on, &store.ScanResult{Counts: map[string]int{"HIGH": 1}}, nil); c.Status != "warn" {
		t.Fatalf("high: %+v", c)
	}
	f := &app.FreezeState{Reason: "Black Friday", Until: now.Add(time.Hour)}
	c = judgeChanges(a, f, []*store.Approval{{RequestedBy: "bo", Requested: now.Add(-time.Hour)}}, now)
	if c.Status != "warn" || len(c.Items) != 2 || !strings.Contains(c.Finding, "Black Friday") {
		t.Fatalf("changes: %+v", c)
	}
	if c := judgeChanges(a, nil, nil, now); c.Status != "ok" {
		t.Fatalf("no changes: %+v", c)
	}
	if c := judgeLogs(a, 12, []string{"web: boom"}); c.Status != "warn" || !strings.Contains(c.Link, "level=error") {
		t.Fatalf("logs: %+v", c)
	}
}

func TestRunDiagnose(t *testing.T) {
	e := &diagEnv{a: diagApp(), now: time.Now(), logs: false}
	specs := []diagSpec{
		{"a", "A", false, func(context.Context, *diagEnv) *diagCheck { return &diagCheck{Status: "ok", Finding: "fine"} }},
		{"slow", "Slow", false, func(ctx context.Context, _ *diagEnv) *diagCheck {
			time.Sleep(time.Second)
			return &diagCheck{Status: "ok"}
		}},
		{"skip", "Skip", false, func(context.Context, *diagEnv) *diagCheck { return nil }},
		{"boom", "Boom", false, func(context.Context, *diagEnv) *diagCheck { panic("nil map") }},
		{"logs", "Logs", true, func(context.Context, *diagEnv) *diagCheck { return &diagCheck{Status: "fail"} }},
		{"bad", "Bad", false, func(context.Context, *diagEnv) *diagCheck { return &diagCheck{Status: "fail", Finding: "broken"} }},
	}
	start := time.Now()
	rep := runDiagnose(context.Background(), e, specs, 50*time.Millisecond)
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("a slow check blocked the report: %s", time.Since(start))
	}
	var ids []string
	for _, c := range rep.Checks {
		ids = append(ids, c.ID+":"+c.Status)
	}
	if got := strings.Join(ids, " "); got != "a:ok slow:unknown boom:unknown bad:fail" {
		t.Fatalf("checks: %s", got)
	}
	if rep.Status != "fail" || rep.Counts["unknown"] != 2 || !rep.LogsHidden {
		t.Fatalf("report: %+v", rep)
	}
	// With the logs scope the logs check runs.
	e.logs = true
	if rep := runDiagnose(context.Background(), e, specs[4:5], time.Second); len(rep.Checks) != 1 || rep.LogsHidden {
		t.Fatalf("logs: %+v", rep)
	}
}

// TestGetDiagnose runs the whole checklist against a Nomad that has only
// the app's record: every check answers (unknown where its source is
// missing) and the handler never fails.
func TestGetDiagnose(t *testing.T) {
	s := newSecurityServer(t)
	a := diagApp()
	putSecApp(t, s, a)
	r := httptest.NewRequest("GET", "/api/apps/"+a.ID+"/diagnose", nil)
	r.SetPathValue("name", a.ID)
	r = r.WithContext(context.WithValue(r.Context(), idKey{}, identity{Name: "ana", Role: "viewer", Via: "token", Scopes: []string{scopeRead}}))
	w := httptest.NewRecorder()
	s.getDiagnose(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var rep diagReport
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range rep.Checks {
		got[c.ID] = c.Status
		if c.Title == "" || c.Finding == "" {
			t.Errorf("check %s without title or finding: %+v", c.ID, c)
		}
	}
	if got["instances"] != "warn" || got["state"] != "ok" || got["env"] != "ok" {
		t.Fatalf("checks: %v", got)
	}
	if _, ok := got["logs"]; ok || !rep.LogsHidden {
		t.Fatalf("the logs check needs the logs scope: %v", got)
	}
	r.SetPathValue("name", "shop--prod--nope")
	w = httptest.NewRecorder()
	s.getDiagnose(w, r)
	if w.Code != 404 {
		t.Fatalf("unknown app: %d", w.Code)
	}
}
