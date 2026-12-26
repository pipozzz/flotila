package main

import (
	"strings"
	"testing"
	"time"
)

func TestPrintEventsDiff(t *testing.T) {
	page := cliEvents{Events: []cliEvent{{Seq: 42, Time: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC), Type: "audit", User: "ana",
		Method: "PATCH", Path: "/api/apps/shop--prod--web", Status: 200, ChangesMore: 2, Changes: []cliChange{
			{Path: "services[web].memory_mb", Kind: "changed", From: "256", To: "512"},
			{Path: "env.API_KEY", Kind: "changed", To: "(changed)"},
			{Path: "env.NEW", Kind: "added", To: "(set)"},
			{Path: "env.OLD", Kind: "removed"},
		}}}, Next: 41}
	var b strings.Builder
	printEvents(&b, page, true, time.UTC)
	out := b.String()
	for _, want := range []string{"#42", "ana PATCH /api/apps/shop--prod--web 200", "~ services[web].memory_mb: 256 -> 512",
		"~ env.API_KEY: (changed)", "+ env.NEW = (set)", "- env.OLD", "… and 2 more", "flotila events -before 41"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	b.Reset()
	printEvents(&b, page, false, time.UTC)
	if !strings.Contains(b.String(), "6 changes (-diff)") || strings.Contains(b.String(), "memory_mb") {
		t.Errorf("without -diff:\n%s", b.String())
	}
}
