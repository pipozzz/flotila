package store

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
)

func TestEnvDiff(t *testing.T) {
	a, c, r := envDiff(map[string]string{"A": "1", "B": "2", "C": "3"}, map[string]string{"A": "1", "B": "x", "D": "4"})
	if fmt.Sprint(a, c, r) != "[D] [B] [C]" {
		t.Fatal(a, c, r)
	}
	if a, c, r := envDiff(nil, map[string]string{"A": "1"}); fmt.Sprint(a, c, r) != "[A] [] []" {
		t.Fatal(a, c, r)
	}
}

func TestKeyChanges(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	vs := []EnvVersion{
		{Version: 3, Time: t0.Add(time.Hour), Changed: []string{"A"}},
		{Version: 4, Time: t0.Add(2 * time.Hour), Added: []string{"B"}},
		{Version: 5, Time: t0.Add(3 * time.Hour), Changed: []string{"B"}},
	}
	rec := map[string]EnvKeyChange{"D": {Time: t0.Add(-time.Hour)}}
	got := keyChanges(rec, vs, []string{"A", "B", "C", "D"}, t0)
	want := map[string]EnvKeyChange{
		"A": {Time: t0.Add(time.Hour)},
		"B": {Time: t0.Add(3 * time.Hour)},
		"C": {Time: t0, Estimated: true}, // older than the history kept
		"D": {Time: t0.Add(-time.Hour)},
	}
	if !maps.Equal(got, want) {
		t.Fatal(got)
	}
	moved := moveKeyChanges(got, []string{"E"}, []string{"A"}, []string{"C"}, t0.Add(5*time.Hour))
	if _, ok := moved["C"]; ok || moved["A"] != (EnvKeyChange{Time: t0.Add(5 * time.Hour)}) || moved["E"].Time != t0.Add(5*time.Hour) || moved["D"] != rec["D"] {
		t.Fatal(moved)
	}
	if _, ok := got["E"]; ok {
		t.Fatal("moveKeyChanges changed its input")
	}
}

func TestEnvVersion(t *testing.T) {
	cur := &api.Variable{ModifyIndex: 40, Items: api.VariableItems{"A": "1"}}
	for _, c := range []struct {
		cur     *api.Variable
		env     map[string]string
		v       uint64
		changed bool
	}{
		{nil, nil, 0, false},
		{cur, nil, 0, true},
		{cur, map[string]string{"A": "1"}, 40, false},
		{cur, map[string]string{"A": "2"}, 41, true},
		{nil, map[string]string{"A": "1"}, 1, true},
	} {
		if v, ch := envVersion(c.cur, c.env); v != c.v || ch != c.changed {
			t.Errorf("%v %v: %d %v", c.cur, c.env, v, ch)
		}
	}
}

func TestWithCredentials(t *testing.T) {
	ch := map[string]EnvKeyChange{"A": {}, "B": {}, "C": {}}
	env := map[string]string{"A": "postgres://u:hunter2hunter2@db/x", "B": "plain value", "C": "${{db.URL}}"}
	got := withCredentials(ch, env)
	if got["A"].Credential != "a password in a URL" || got["B"].Credential != "" || got["C"].Credential != "" {
		t.Fatalf("%+v", got)
	}
	if b, _ := json.Marshal(got["A"]); strings.Contains(string(b), "URL") {
		t.Fatalf("the kind is stored: %s", b)
	}
}
