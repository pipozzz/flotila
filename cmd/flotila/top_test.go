package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestFormatTop(t *testing.T) {
	n := func(v int) *int { return &v }
	l := &topList{At: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC), Rows: []topRow{
		{Kind: "app", Project: "shop", Environment: "prod", Name: "web", Service: "web", Status: "running",
			Running: 2, Desired: 2, CPU: n(30), CPUReserved: 200, MemoryMB: n(100), MemoryReservedMB: 256, MemoryMaxMB: 512},
		{Kind: "app", Project: "shop", Environment: "prod", Name: "web", Service: "worker", Status: "running",
			Running: 1, Desired: 1, CPU: n(90), CPUReserved: 100, MemoryMB: n(50), MemoryReservedMB: 128, Restarts: 3},
		{Kind: "addon", Project: "shop", Environment: "prod", Name: "pg", DBKind: "postgres", Status: "running",
			Running: 1, Desired: 1, CPU: n(10), CPUReserved: 500, MemoryMB: n(300), MemoryReservedMB: 512},
	}}
	var b bytes.Buffer
	formatTop(&b, l, "cpu", 0, false)
	out := b.String()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if !strings.Contains(lines[0], "instances 4/4") || !strings.Contains(lines[0], "cpu 130/800 MHz") ||
		!strings.Contains(lines[0], "mem 450/896 MB") || !strings.Contains(lines[0], "restarts 3") {
		t.Errorf("summary: %q", lines[0])
	}
	if !strings.HasPrefix(lines[2], "NAME") || !strings.Contains(lines[2], "RESTARTS") {
		t.Errorf("header: %q", lines[2])
	}
	// Busiest CPU first: worker (90), web (30), pg (10).
	if !strings.Contains(lines[3], "worker") || !strings.Contains(lines[3], "90/100") || !strings.Contains(lines[3], "90%") {
		t.Errorf("first row: %q", lines[3])
	}
	if !strings.Contains(lines[4], "100/256+256") || !strings.Contains(lines[4], "2/2") {
		t.Errorf("web row: %q", lines[4])
	}
	if !strings.Contains(lines[5], "(postgres)") {
		t.Errorf("db row: %q", lines[5])
	}

	b.Reset()
	formatTop(&b, l, "mem", 0, false)
	if lines := strings.Split(b.String(), "\n"); !strings.Contains(lines[3], "pg") {
		t.Errorf("by memory: %q", lines[3])
	}
	b.Reset()
	formatTop(&b, l, "restarts", 0, true)
	if lines := strings.Split(b.String(), "\n"); !strings.Contains(lines[3], "worker") || !strings.Contains(lines[0], "Ctrl-C") {
		t.Errorf("by restarts: %q", b.String())
	}

	// Width cuts lines; without metrics the used columns are "-".
	b.Reset()
	l.MetricsError = "metrics: prometheus not running"
	formatTop(&b, l, "name", 30, false)
	for _, ln := range strings.Split(strings.TrimRight(b.String(), "\n"), "\n") {
		if len([]rune(ln)) > 30 {
			t.Errorf("line longer than 30: %q", ln)
		}
	}
	b.Reset()
	formatTop(&b, l, "name", 0, false)
	if out := b.String(); !strings.Contains(out, "cpu -/800 MHz") || !strings.Contains(out, "no live CPU/memory") || !strings.Contains(out, "-/500") {
		t.Errorf("without metrics: %s", out)
	}

	b.Reset()
	formatTop(&b, &topList{}, "cpu", 0, false)
	if !strings.Contains(b.String(), "(nothing to show)") {
		t.Errorf("empty: %s", b.String())
	}
}

func TestParseInterval(t *testing.T) {
	for in, want := range map[string]time.Duration{"2s": 2 * time.Second, "5": 5 * time.Second, "750ms": 750 * time.Millisecond} {
		if d, err := parseInterval(in); err != nil || d != want {
			t.Errorf("%s: %v %v", in, d, err)
		}
	}
	for _, in := range []string{"0", "100ms", "x"} {
		if _, err := parseInterval(in); err == nil {
			t.Errorf("%s accepted", in)
		}
	}
}
