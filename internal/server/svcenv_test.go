package server

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func svcEnvApp() *app.App {
	return &app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "x:1",
		Env: map[string]string{"A": "1"},
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, CPU: 100, MemoryMB: 128, Health: "/"},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 128, Env: map[string]string{"QUEUE": "high", "TOKEN": "s3cret"}},
		}}
}

func TestServiceEnvPatch(t *testing.T) {
	a := svcEnvApp()
	var patch map[string]any
	json.Unmarshal([]byte(`{"services":{"worker":{"env":{"QUEUE":"low","TOKEN":null,"NEW":"n"}}}}`), &patch)
	body, err := mergedApp(a, patch)
	if err != nil {
		t.Fatal(err)
	}
	var after app.App
	json.Unmarshal(body, &after)
	if got := after.Service("worker").Env; !reflect.DeepEqual(got, map[string]string{"QUEUE": "low", "NEW": "n"}) {
		t.Fatalf("worker env %v", got)
	}
	if after.Service("web").Env != nil || after.Env["A"] != "1" {
		t.Fatalf("other env changed: %+v", after)
	}

	pe := envDiffPatch(map[string]string{"A": "1", "B": "2", "C": "3"}, map[string]string{"A": "1", "B": "x", "D": "4"})
	if want := map[string]any{"B": "x", "C": nil, "D": "4"}; !reflect.DeepEqual(pe, want) {
		t.Fatalf("envDiffPatch %v", pe)
	}
}

func TestServiceEnvDeploySpec(t *testing.T) {
	a := svcEnvApp()
	b := svcEnvApp()
	b.Services[1].Env = map[string]string{"QUEUE": "low", "TOKEN": "s3cret"}
	spec := string(deploySpec(a))
	if strings.Contains(spec, "s3cret") || strings.Contains(spec, "high") {
		t.Fatalf("service env values in the deploy record: %s", spec)
	}
	ch := specChanges(deploySpec(a), deploySpec(b))
	if len(ch) != 1 || ch[0].Path != "services[worker].env.QUEUE" || ch[0].From != "" || ch[0].To != "" {
		t.Fatalf("changes %+v", ch)
	}
}

func TestServiceEnvPromoteAndClone(t *testing.T) {
	src := svcEnvApp()
	dst := svcEnvApp()
	dst.ID, dst.Environment = "shop--staging--web", "staging"
	dst.Services[1].Env = map[string]string{"QUEUE": "low"}
	no := false
	patch, res := promotePatch(src, dst, promoteBody{Image: &no, Env: "keys"}, "", "")
	svcs, _ := patch["services"].(map[string]any)
	w, _ := svcs["worker"].(map[string]any)
	if env, _ := w["env"].(map[string]any); len(env) != 1 || env["TOKEN"] != "" || !slices.Equal(res.EnvKeys, []string{"worker:TOKEN"}) {
		t.Fatalf("promote %v %+v", patch, res)
	}

	c, rep, err := cloneSpec(src, cloneBody{Project: "shop", Environment: "staging", Name: "web2"}, false,
		func(string) bool { return false }, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if env := c.Service("worker").Env; env["QUEUE"] != "" || env["TOKEN"] != "" || len(env) != 2 {
		t.Fatalf("clone env %v", env)
	}
	if !slices.Equal(rep.EnvKeys, []string{"A", "worker:QUEUE", "worker:TOKEN"}) {
		t.Fatalf("clone keys %v", rep.EnvKeys)
	}
	if src.Service("worker").Env["TOKEN"] != "s3cret" {
		t.Fatal("clone changed the source")
	}
	c, _, _ = cloneSpec(src, cloneBody{Project: "shop", Environment: "staging", Name: "web2"}, true,
		func(string) bool { return false }, func(string) bool { return false })
	if c.Service("worker").Env["TOKEN"] != "s3cret" {
		t.Fatalf("clone with values %v", c.Service("worker").Env)
	}
}

func TestServiceEnvIaC(t *testing.T) {
	cur := svcEnvApp()
	// The export shows keys only; applying it keeps the values.
	entry := canonApp(cur, "")
	for _, sv := range entry["services"].([]any) {
		if env, ok := sv.(map[string]any)["env"].(map[string]any); ok {
			for k := range env {
				env[k] = nil
			}
		}
	}
	var e map[string]any
	remarshal(entry, &e)
	body, want, err := desiredApp(e, cur, cur.ID, "shop", "prod", "web", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if f := diff(canonApp(cur, ""), canonApp(want, "")); len(f) != 0 {
		t.Fatalf("round trip differs: %v", f)
	}
	// A service without env in the file has none (sent as {}, not left out).
	for _, sv := range body["services"].([]any) {
		if m := sv.(map[string]any); m["name"] == "web" && m["env"] == nil {
			t.Fatalf("web sent without env: %v", m)
		}
	}
	remarshal(map[string]any{"image": "x:1", "env": map[string]any{"A": "1"}, "services": []any{
		map[string]any{"name": "web", "port": 8080, "health_path": "/"},
		map[string]any{"name": "worker", "env": map[string]any{"QUEUE": "low"}}}}, &e)
	_, want, err = desiredApp(e, cur, cur.ID, "shop", "prod", "web", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := diff(canonApp(cur, ""), canonApp(want, ""))
	if !slices.Contains(got, "services.worker.env.QUEUE") || !slices.Contains(got, "services.worker.env.TOKEN") {
		t.Fatalf("diff %v", got)
	}
	remarshal(map[string]any{"image": "x:1", "services": []any{map[string]any{"name": "worker", "env": map[string]any{"NOPE": nil}}}}, &e)
	if _, _, err := desiredApp(e, cur, cur.ID, "shop", "prod", "web", nil, nil); err == nil {
		t.Fatal("null service env without a current value: no error")
	}
}

func TestKeepServiceEnv(t *testing.T) {
	var stored, body []any
	json.Unmarshal([]byte(`[{"name":"web"},{"name":"worker","env":{"Q":"h"}}]`), &stored)
	json.Unmarshal([]byte(`[{"name":"worker","count":2},{"name":"web","env":{"X":"1"}}]`), &body)
	keepServiceEnv(stored, body)
	if w := body[0].(map[string]any); !reflect.DeepEqual(w["env"], map[string]any{"Q": "h"}) {
		t.Fatalf("worker %v", w)
	}
	if w := body[1].(map[string]any); !reflect.DeepEqual(w["env"], map[string]any{"X": "1"}) {
		t.Fatalf("web %v", w)
	}
}
