package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestRotatePatch(t *testing.T) {
	old := &app.App{Name: "web", Env: map[string]string{"API_KEY": "sk_" + strings.Repeat("Ab1", 10), "DB": "${{db.URL}}"},
		Services: []app.Service{{Name: "worker", Env: map[string]string{"TOKEN": strings.Repeat("ab", 20)}}}}
	pe, svc, keys, err := rotatePatch(old, map[string]any{"keys": []any{"API_KEY"}})
	if err != nil || svc != "" || len(keys) != 1 || keys[0] != "API_KEY" {
		t.Fatalf("got %v %q %v", keys, svc, err)
	}
	nv, _ := pe["API_KEY"].(string)
	if nv == old.Env["API_KEY"] || !strings.HasPrefix(nv, "sk_") || len(nv) != len(old.Env["API_KEY"]) {
		t.Fatal("the new value has another shape")
	}
	_, svc, keys, err = rotatePatch(old, map[string]any{"keys": []any{"TOKEN"}, "service": "worker", "format": "hex:64"})
	if err != nil || svc != "worker" || keys[0] != "worker:TOKEN" {
		t.Fatalf("service: %v %q %v", keys, svc, err)
	}
	for _, bad := range []map[string]any{
		{"keys": []any{"DB"}},
		{"keys": []any{"NOPE"}},
		{"keys": []any{"TOKEN"}, "service": "nope"},
		{"keys": []any{"bad key"}},
		{"keys": []any{"API_KEY"}, "format": "rot13"},
		{"keys": []any{"API_KEY"}, "extra": true},
		{"keys": []any{}},
	} {
		if _, _, _, err := rotatePatch(old, bad); err == nil {
			t.Fatalf("%v: want an error", bad)
		} else if strings.Contains(err.Error(), old.Env["API_KEY"]) {
			t.Fatal("an error names a value")
		}
	}
}

func TestRotateGroup(t *testing.T) {
	g := &app.EnvGroup{Name: "shared", Env: map[string]string{"SECRET": strings.Repeat("x1", 16)}}
	pe, keys, err := rotateGroup(g, &rotateBody{Keys: []string{"SECRET"}})
	if err != nil || len(keys) != 1 || pe["SECRET"] == nil || *pe["SECRET"] == g.Env["SECRET"] {
		t.Fatalf("got %v %v", keys, err)
	}
	if _, _, err := rotateGroup(g, &rotateBody{Keys: []string{"SECRET"}, Service: "web"}); err == nil {
		t.Fatal("a service in a group: want an error")
	}
}
