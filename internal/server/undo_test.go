package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// undoRecords: deploy records of each app state, oldest first.
func undoRecords(states ...*app.App) []*store.Deploy {
	var rs []*store.Deploy
	for i, a := range states {
		rs = append(rs, &store.Deploy{Seq: i + 1, Time: time.Unix(int64(i), 0), Image: a.Image, By: "alice", Spec: deploySpec(a)})
	}
	return rs
}

// applyUndo applies the plan's patch like PATCH does and returns the app.
func applyUndo(t *testing.T, cur *app.App, p undoPlan) *app.App {
	t.Helper()
	b, err := mergedApp(cur, p.patch)
	if err != nil {
		t.Fatal(err)
	}
	var out app.App
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

func undoBase() *app.App {
	return &app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "nginx:1.27",
		Env: map[string]string{"A": "1", "SECRET": "old-secret"},
		Services: []app.Service{
			{Name: "web", Count: 2, CPU: 100, MemoryMB: 128, Port: 8080, Domains: []string{"shop.example.com"},
				Env:   map[string]string{"S": "web-1"},
				Files: []app.File{{Path: "/etc/app.conf", Content: "a=1\n"}}},
			{Name: "worker", Count: 1}}}
}

func TestPlanUndoSettingsAndEnv(t *testing.T) {
	prev := undoBase()
	cur := cloneApp(prev)
	cur.Image = "nginx:1.28"
	cur.Services[0].Count = 4
	cur.Services[0].Env = map[string]string{"S": "web-2"}
	cur.Services[0].Files = []app.File{{Path: "/etc/app.conf", Content: "a=2\n"}, {Path: "/etc/old.conf", Content: "a=1\n"}}
	cur.Services = cur.Services[:1] // worker removed
	cur.Env = map[string]string{"A": "1", "SECRET": "new-secret", "NEW": "x"}
	// The history (newest first) has the old values.
	hist := []store.EnvVersion{
		{Version: 2, Env: app.FlatEnv(cur.Env, cur.ServiceEnv())},
		{Version: 1, Env: app.FlatEnv(prev.Env, prev.ServiceEnv())},
	}
	p := planUndo(cur, undoRecords(prev, cur), hist)
	if !p.Available || p.Action != "patch" {
		t.Fatalf("not available: %+v", p)
	}
	env, _ := p.patch["env"].(map[string]any)
	if env["SECRET"] != "old-secret" || env["NEW"] != nil || len(env) != 2 {
		t.Fatalf("env patch %v", env)
	}
	if _, ok := env["NEW"]; !ok {
		t.Fatal("NEW not removed")
	}
	got := applyUndo(t, cur, p)
	if got.Image != "nginx:1.27" || len(got.Services) != 2 || got.Services[0].Count != 2 || got.Services[0].Env["S"] != "web-1" {
		t.Fatalf("undone app %+v", got)
	}
	if fs := got.Services[0].Files; len(fs) != 1 || fs[0].Content != "a=1\n" {
		t.Fatalf("files %+v", fs)
	}
	if len(specChanges(specDocJSON(deploySpec(got)), specDocJSON(deploySpec(prev)))) != 0 {
		t.Fatalf("undo does not give the earlier record: %v", specChanges(deploySpec(got), deploySpec(prev)))
	}
	// The plan says what comes back, without env values.
	b, _ := json.Marshal(p)
	for _, v := range []string{"old-secret", "new-secret", "web-1", "a=1"} {
		if strings.Contains(string(b), v) {
			t.Fatalf("plan shows %q: %s", v, b)
		}
	}
	paths := map[string]bool{}
	for _, c := range p.Changes {
		paths[c.Path] = true
	}
	for _, want := range []string{"image", "env.SECRET", "env.NEW", "services[web].count", "services[worker].name"} {
		if !paths[want] {
			t.Errorf("changes lack %s: %v", want, p.Changes)
		}
	}
}

func specDocJSON(spec json.RawMessage) json.RawMessage {
	b, _ := json.Marshal(specDoc(spec))
	return b
}

func TestPlanUndoRefusals(t *testing.T) {
	prev := undoBase()
	cur := cloneApp(prev)
	cur.Services[0].Count = 3

	if p := planUndo(cur, undoRecords(cur), nil); p.Available || p.Code != "none" {
		t.Fatalf("one record: %+v", p)
	}
	// Changed after the last deploy (a newer change not deployed yet).
	moved := cloneApp(cur)
	moved.Services[0].CPU = 200
	if p := planUndo(moved, undoRecords(prev, cur), nil); p.Available || p.Code != "changed_since" || !strings.Contains(p.Reason, "deploy history") {
		t.Fatalf("changed since: %+v", p)
	}
	// Platform fields that moved since do not count.
	woke := cloneApp(cur)
	woke.Woken = map[string]time.Time{"web": time.Now()}
	if p := planUndo(woke, undoRecords(prev, cur), nil); !p.Available {
		t.Fatalf("platform field blocks undo: %+v", p)
	}
	// An env value the history no longer has.
	envCur := cloneApp(prev)
	envCur.Env = map[string]string{"A": "2", "SECRET": "old-secret"}
	if p := planUndo(envCur, undoRecords(prev, envCur), nil); p.Available || p.Code != "env_gone" || !strings.Contains(p.Reason, "env A") {
		t.Fatalf("env gone: %+v", p)
	}
	// A config file content nothing has any more.
	fileCur := cloneApp(prev)
	fileCur.Services[0].Files = []app.File{{Path: "/etc/app.conf", Content: "a=9\n"}}
	if p := planUndo(fileCur, undoRecords(prev, fileCur), nil); p.Available || p.Code != "file_gone" {
		t.Fatalf("file gone: %+v", p)
	}
	// A new build of a git app.
	git := cloneApp(prev)
	git.Source = &app.GitSource{Repo: "https://github.com/acme/web"}
	built := cloneApp(git)
	built.Image = "registry/web:b2"
	if p := planUndo(built, undoRecords(git, built), nil); p.Available || p.Code != "build" {
		t.Fatalf("build: %+v", p)
	}
	// A redeploy changes nothing to undo.
	re := cloneApp(prev)
	re.Restarted = "2026-12-25T10:00:00Z"
	if p := planUndo(re, undoRecords(prev, re), nil); p.Available || p.Code != "nothing" {
		t.Fatalf("redeploy: %+v", p)
	}
}

func TestPlanUndoPause(t *testing.T) {
	prev := undoBase()
	paused := cloneApp(prev)
	paused.Paused = &app.Pause{At: time.Now(), By: "alice"}
	paused.PausedCounts = map[string]int{"web": 2, "worker": 1}
	if p := planUndo(paused, undoRecords(prev, paused), nil); !p.Available || p.Action != "resume" {
		t.Fatalf("undo a pause: %+v", p)
	}
	if p := planUndo(prev, undoRecords(paused, prev), nil); !p.Available || p.Action != "pause" {
		t.Fatalf("undo a resume: %+v", p)
	}
}

func TestDiffPatch(t *testing.T) {
	have := map[string]any{"a": 1.0, "b": map[string]any{"x": "1", "y": "2"}, "c": []any{"p"}, "gone": true}
	want := map[string]any{"a": 1.0, "b": map[string]any{"x": "1", "z": "3"}, "c": []any{"q"}}
	got, _ := json.Marshal(diffPatch(have, want))
	if string(got) != `{"b":{"y":null,"z":"3"},"c":["q"],"gone":null}` {
		t.Fatal(string(got))
	}
	if d, _ := diffPatch(want, want).(map[string]any); len(d) != 0 {
		t.Fatal(d)
	}
}
