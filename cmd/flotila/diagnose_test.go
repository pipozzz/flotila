package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestPrintDiagnose(t *testing.T) {
	rep := diagReport{Project: "shop", Environment: "prod", Name: "web", Status: "fail",
		Counts: map[string]int{"ok": 1, "fail": 1, "unknown": 1},
		Checks: []diagCheck{
			{ID: "state", Title: "State", Status: "ok", Finding: "running normally"},
			{ID: "cpu", Title: "CPU", Status: "unknown", Finding: "no metrics"},
			{ID: "instances", Title: "Instances", Status: "fail", Finding: "crash loop: worker keeps restarting",
				Items: []string{"service web: 2 of 2 running", "service worker: 0 of 1 running"}, Why: "it serves nothing", Action: "read the logs", Link: "#/apps/shop--prod--web/logs"},
		}, LogsHidden: true}
	var b bytes.Buffer
	printDiagnose(&b, rep, "https://admin.example.com", false)
	out := b.String()
	for _, want := range []string{"Diagnose shop/prod/web", "FAIL  Instances", "- service worker: 0 of 1 running", "why: it serves nothing", "→ read the logs",
		"https://admin.example.com/#/apps/shop--prod--web/logs", "????  CPU", "1 ok, 0 warning(s), 1 failure(s), 1 unknown: FAIL", "no logs scope"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Index(out, "FAIL  Instances") > strings.Index(out, "ok    State") {
		t.Errorf("failures first:\n%s", out)
	}
	b.Reset()
	printDiagnose(&b, rep, "", true)
	if strings.Contains(b.String(), "State") {
		t.Errorf("-q prints only what is not ok:\n%s", b.String())
	}
}
