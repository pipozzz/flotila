package server

import (
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func stepsOf(v progressView) map[string]progressStep {
	m := map[string]progressStep{}
	for _, s := range v.Steps {
		m[s.Key] = s
	}
	return m
}

func keysOf(v progressView) []string {
	var out []string
	for _, s := range v.Steps {
		out = append(out, s.Key)
	}
	return out
}

func TestProgressFrom(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	dep := func(status string, start time.Time, groups map[string]*api.DeploymentState) *api.Deployment {
		return &api.Deployment{JobVersion: 7, Status: status, StatusDescription: "desc", CreateTime: start.UnixNano(), ModifyTime: start.Add(time.Minute).UnixNano(), TaskGroups: groups}
	}
	web := map[string]*api.DeploymentState{"web": {DesiredTotal: 2, PlacedAllocs: 2, HealthyAllocs: 1}}
	plain := &app.App{ID: "p--e--web", Image: "img:2", Services: []app.Service{{Name: "web", Port: 8080}}}

	t.Run("image app rolling out", func(t *testing.T) {
		v := progressFrom(progressIn{app: plain, dep: dep("running", now, web)})
		if v.Status != "running" || !v.Active || v.Key != "v7" {
			t.Fatalf("got %+v", v)
		}
		ro := stepsOf(v)["rollout"]
		if ro.Status != "running" || len(ro.Services) != 1 || ro.Services[0].Healthy != 1 || ro.Services[0].Desired != 2 {
			t.Fatalf("rollout %+v", ro)
		}
	})

	t.Run("succeeded", func(t *testing.T) {
		v := progressFrom(progressIn{app: plain, dep: dep("successful", now, web)})
		if v.Status != "succeeded" || v.Active || v.Finished.IsZero() {
			t.Fatalf("got %+v", v)
		}
	})

	t.Run("failed with nothing deployed", func(t *testing.T) {
		v := progressFrom(progressIn{app: plain, dep: dep("failed", now, web)})
		if v.Status != "failed" || stepsOf(v)["rollout"].Detail != "desc" {
			t.Fatalf("got %+v", v)
		}
	})

	t.Run("no deployment", func(t *testing.T) {
		if v := progressFrom(progressIn{app: plain}); v.Status != "none" || v.Active {
			t.Fatalf("got %+v", v)
		}
	})

	git := &app.App{ID: "p--e--web", Image: "img:1", Source: &app.GitSource{Repo: "x"}, Release: []string{"migrate"},
		Services: []app.Service{{Name: "web", Port: 8080, Verify: &app.Verify{Path: "/"}}}}

	t.Run("new build running: later steps pending", func(t *testing.T) {
		b := &buildView{ID: "b2", Ref: "main", Status: "running", Started: now.Add(time.Minute)}
		v := progressFrom(progressIn{app: git, build: b, release: &releaseView{Command: []string{"migrate"}, Status: "succeeded", Image: "img:1"},
			dep: dep("successful", now, web)})
		if v.Status != "running" || v.Key != "bb2" {
			t.Fatalf("got %+v", v)
		}
		if got := keysOf(v); len(got) != 4 || got[0] != "build" || got[3] != "verify" {
			t.Fatalf("steps %v", got)
		}
		for _, k := range []string{"release", "rollout", "verify"} {
			if st := stepsOf(v)[k]; st.Status != "pending" {
				t.Errorf("%s: %+v", k, st)
			}
		}
	})

	t.Run("built during a freeze", func(t *testing.T) {
		b := &buildView{ID: "b2", Ref: "main", Status: "succeeded", Started: now.Add(time.Minute), Finished: now.Add(2 * time.Minute)}
		v := progressFrom(progressIn{app: git, build: b, freeze: &app.FreezeState{Until: now.Add(time.Hour), Reason: "launch"},
			dep: dep("successful", now, web)})
		if v.Status != "waiting" || stepsOf(v)["freeze"].Status != "waiting" {
			t.Fatalf("got %+v", v)
		}
	})

	t.Run("build waiting for an approval", func(t *testing.T) {
		b := &buildView{ID: "b2", Status: "succeeded", Started: now.Add(time.Minute)}
		ap := &store.Approval{ID: "ap-1", Requested: now.Add(3 * time.Minute), Summary: "deploy build b2"}
		v := progressFrom(progressIn{app: git, build: b, approval: ap, dep: dep("successful", now, web)})
		if v.Status != "waiting" || stepsOf(v)["approval"].Approval != "ap-1" {
			t.Fatalf("got %+v", v)
		}
	})

	t.Run("build handled but not deployed", func(t *testing.T) {
		b := &buildView{ID: "b2", Status: "succeeded", Started: now.Add(time.Minute)}
		g := *git
		g.Build = "b2"
		v := progressFrom(progressIn{app: &g, build: b, dep: dep("successful", now, web)})
		if v.Status != "failed" || stepsOf(v)["rollout"].Status != "failed" {
			t.Fatalf("got %+v", v)
		}
	})

	t.Run("build failed", func(t *testing.T) {
		b := &buildView{ID: "b2", Status: "failed", Started: now.Add(time.Minute), Finished: now.Add(2 * time.Minute)}
		v := progressFrom(progressIn{app: git, build: b, dep: dep("successful", now, web)})
		if v.Status != "failed" || v.Active || stepsOf(v)["build"].Status != "failed" {
			t.Fatalf("got %+v", v)
		}
	})

	t.Run("release failed", func(t *testing.T) {
		v := progressFrom(progressIn{app: git, release: &releaseView{Pending: true, Status: "failed", Error: "Exit Code: 1"}, dep: dep("successful", now, web)})
		if v.Status != "failed" || stepsOf(v)["release"].Detail != "Exit Code: 1" || stepsOf(v)["rollout"].Status != "pending" {
			t.Fatalf("got %+v", v)
		}
	})

	t.Run("deployed build and verification", func(t *testing.T) {
		b := &buildView{ID: "b1", Status: "succeeded", Deployed: true, Started: now.Add(-3 * time.Minute), Finished: now.Add(-time.Minute)}
		in := progressIn{app: git, build: b, release: &releaseView{Status: "succeeded", Image: "img:1"}, dep: dep("successful", now, web),
			verify: store.Verification{Status: "verifying", Since: now.Add(time.Minute)}}
		v := progressFrom(in)
		if v.Status != "running" || v.Key != "v7" || stepsOf(v)["build"].Status != "done" || stepsOf(v)["verify"].Status != "running" {
			t.Fatalf("got %+v", v)
		}
		in.verify.Status, in.verify.RolledBackTo = "rolled_back", 8
		if v := progressFrom(in); v.Status != "failed" {
			t.Fatalf("rolled back: %+v", v)
		}
		// An old build of the same image is not part of a later deploy.
		b.Finished = now.Add(-2 * time.Hour)
		if _, ok := stepsOf(progressFrom(in))["build"]; ok {
			t.Fatal("old build shown")
		}
	})

	t.Run("canary waiting for promotion", func(t *testing.T) {
		a := &app.App{ID: "p--e--web", Image: "img:2", Services: []app.Service{{Name: "web", Port: 8080, Deploy: &app.DeployStrategy{Strategy: "canary"}}}}
		groups := map[string]*api.DeploymentState{"web": {DesiredTotal: 3, DesiredCanaries: 1, PlacedAllocs: 1, HealthyAllocs: 1}}
		v := progressFrom(progressIn{app: a, dep: dep("running", now, groups), weights: map[string]int{a.ConsulName("web"): 25}})
		ro := stepsOf(v)["rollout"]
		if v.Status != "waiting" || ro.Status != "waiting" || !ro.Services[0].Canary || ro.Services[0].Weight != 25 || ro.Services[0].Desired != 1 {
			t.Fatalf("got %+v / %+v", v, ro)
		}
	})
}
