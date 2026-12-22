package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestBulkCheck(t *testing.T) {
	ids := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "p--e--a" + strings.Repeat("x", i)
		}
		return out
	}
	ok := []bulkBody{
		{IDs: []string{"p--e--a"}, Action: "redeploy"},
		{IDs: ids(bulkMax), Action: "restart"},
		{IDs: append(ids(bulkMax), "p--e--a"), Action: "pause"}, // duplicates count once
		{IDs: []string{"p--e--a"}, Action: "scale", Counts: map[string]int{"web": 0}},
		{IDs: []string{"p--e--a"}, Action: "env_set", Env: map[string]string{"LOG_LEVEL": "debug"}},
		{IDs: []string{"p--e--a"}, Action: "env_unset", Keys: []string{"LOG_LEVEL"}},
	}
	for i, b := range ok {
		if err := b.check(); err != nil {
			t.Errorf("%d: %v", i, err)
		}
	}
	bad := map[string]bulkBody{
		"ids":       {Action: "redeploy"},
		"at most":   {IDs: ids(bulkMax + 1), Action: "redeploy"},
		"action":    {IDs: []string{"a"}, Action: "delete"},
		"counts":    {IDs: []string{"a"}, Action: "scale"},
		"0-100":     {IDs: []string{"a"}, Action: "scale", Counts: map[string]int{"web": 101}},
		"env:":      {IDs: []string{"a"}, Action: "env_set"},
		"invalid":   {IDs: []string{"a"}, Action: "env_set", Env: map[string]string{"1BAD": "x"}},
		"keys:":     {IDs: []string{"a"}, Action: "env_unset"},
		"keys: inv": {IDs: []string{"a"}, Action: "env_unset", Keys: []string{"a-b"}},
	}
	for want, b := range bad {
		if err := b.check(); err == nil || !strings.Contains(err.Error(), strings.TrimSuffix(want, " inv")) {
			t.Errorf("%s: %v", want, err)
		}
	}
	b := bulkBody{IDs: []string{" a ", "a", "", "b"}, Action: "redeploy"}
	if b.check(); strings.Join(b.IDs, ",") != "a,b" {
		t.Fatalf("ids: %q", b.IDs)
	}
}

func TestBulkPatch(t *testing.T) {
	a := &app.App{ID: "p--e--a", Env: map[string]string{"A": "1", "B": "2"},
		Services: []app.Service{{Name: "web", Count: 2}, {Name: "worker", Count: 1}}}
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		b     bulkBody
		patch string
		skip  string
	}{
		{bulkBody{Action: "redeploy"}, `map[restarted:2026-12-22T10:00:00Z]`, ""},
		{bulkBody{Action: "scale", Counts: map[string]int{"web": 3, "cron": 1}}, `map[services:map[web:map[count:3]]]`, ""},
		{bulkBody{Action: "scale", Counts: map[string]int{"web": 2}}, "", "already"},
		{bulkBody{Action: "scale", Counts: map[string]int{"api": 2}}, "", "no service"},
		{bulkBody{Action: "env_set", Env: map[string]string{"A": "1", "C": "3"}}, `map[env:map[C:3]]`, ""},
		{bulkBody{Action: "env_set", Env: map[string]string{"A": "1"}}, "", "already"},
		{bulkBody{Action: "env_unset", Keys: []string{"B", "Z"}}, `map[env:map[B:<nil>]]`, ""},
		{bulkBody{Action: "env_unset", Keys: []string{"Z"}}, "", "none"},
	}
	for i, c := range cases {
		p, skip := bulkPatch(&c.b, a, now)
		got := ""
		if p != nil {
			got = fmtMap(p)
		}
		if got != c.patch || (c.skip == "") != (skip == "") || !strings.Contains(skip, c.skip) {
			t.Errorf("%d: patch %s skip %q", i, got, skip)
		}
	}
}

func fmtMap(m map[string]any) string { return fmt.Sprint(m) }

func TestBulkRoutes(t *testing.T) {
	// /api/apps/bulk next to /api/apps/{name}/...: the mux must take both.
	if (&Server{}).Handler() == nil {
		t.Fatal("no handler")
	}
}
