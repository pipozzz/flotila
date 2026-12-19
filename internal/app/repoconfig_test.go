package app

import (
	"fmt"
	"strings"
	"testing"
)

func TestApplyRepoConfig(t *testing.T) {
	a := &App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod",
		Source: &GitSource{Repo: "https://github.com/acme/web", ConfigPath: "flotila.yaml"},
		Env:    map[string]string{"SECRET": "s", "LOG_LEVEL": "warn"},
		Services: []Service{
			{Name: "web", Port: 3000, Count: 2, Domains: []string{"shop.example.com"}, Health: "/up"},
			{Name: "worker", Command: []string{"bin/old"}, Count: 0},
		},
		Release: []string{"old"},
	}
	out, st, err := ApplyRepoConfig(a, []byte(`
services:
  - name: web
    health_path: /healthz
    memory_mb: 512
  - name: mailer
    command: [bin/mailer]
cron:
  - name: nightly
    schedule: "0 3 * * *"
    command: [bin/nightly]
release: [bin/migrate]
env:
  LOG_LEVEL: info
  WORKERS: 4
  DEBUG: no
  SECRET:
  API_KEY: ~
`))
	if err != nil {
		t.Fatal(err)
	}
	web := out.Services[0]
	if web.Health != "/healthz" || web.MemoryMB != 512 || web.Port != 3000 || web.Count != 2 || web.Domains[0] != "shop.example.com" {
		t.Errorf("web merged: %+v", web)
	}
	if out.Services[1].Command[0] != "bin/old" || out.Services[1].Count != 0 {
		t.Errorf("worker kept: %+v", out.Services[1])
	}
	if len(out.Services) != 3 || out.Services[2].Name != "mailer" || out.Services[2].Count != -1 {
		t.Errorf("mailer added with the default count: %+v", out.Services)
	}
	if len(out.Cron) != 1 || out.Release[0] != "bin/migrate" {
		t.Errorf("cron/release: %+v %v", out.Cron, out.Release)
	}
	// YAML 1.2: "no" stays a string; numbers keep their text.
	if out.Env["LOG_LEVEL"] != "info" || out.Env["WORKERS"] != "4" || out.Env["DEBUG"] != "no" || out.Env["SECRET"] != "s" {
		t.Errorf("env: %v", out.Env)
	}
	if a.Env["LOG_LEVEL"] != "warn" || a.Services[0].Health != "/up" || a.Release[0] != "old" {
		t.Error("the input app changed")
	}
	got := fmt.Sprint(st.Managed, st.Declared)
	if got != "[services.web.health_path services.web.memory_mb services.mailer.command cron release env.DEBUG env.LOG_LEVEL env.WORKERS] [API_KEY SECRET]" {
		t.Errorf("state: %s", got)
	}

	for in, want := range map[string]string{
		"image: nginx": "unknown field image",
		"services: [{name: web, domains: [x.example.com]}]": "domains belongs to the environment",
		"services: [{command: [x]}]":                        "name is required",
		"services: [{name: web, colour: red}]":              "unknown field",
		"env: {A-B: 1}":                                     "invalid name",
		"env: {A: [1, 2]}":                                  "plain value",
		"release: bin/migrate":                              "list of strings",
		"- a\n- b":                                          "must be a mapping",
		"services: [":                                       "not valid YAML",
	} {
		if _, _, err := ApplyRepoConfig(a, []byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
	if _, _, err := ApplyRepoConfig(a, []byte(strings.Repeat("#", MaxRepoConfig+1))); err == nil {
		t.Error("too large accepted")
	}
}
