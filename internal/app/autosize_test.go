package app

import (
	"strings"
	"testing"
	"time"
)

func TestNextSize(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	svc := func(cpu, mem int) *Service {
		return &Service{Name: "web", CPU: cpu, MemoryMB: mem, AutoSize: &AutoSize{MinMemoryMB: 128, MaxMemoryMB: 1024, MinCPU: 100, MaxCPU: 1000}}
	}
	last := func(kind string, ago time.Duration, fromCPU, fromMem, cpu, mem int) *SizeChange {
		return &SizeChange{At: now.Add(-ago), Kind: kind, FromCPU: fromCPU, FromMemoryMB: fromMem, CPU: cpu, MemoryMB: mem}
	}
	calm := &SizeUsage{CPUP95: 40, CPUMax: 60, MemP95: 90, MemPeak: 100, Hours: 168}
	held := last(SizeUndone, 3*24*time.Hour, 500, 512, 500, 1024)
	held.Hold = now.Add(24 * time.Hour)
	vol := svc(500, 1024)
	vol.Volumes = []Volume{{Name: "data", Path: "/data"}}
	noCPU := svc(500, 1024)
	noCPU.AutoSize.MinCPU, noCPU.AutoSize.MaxCPU = 0, 0
	short := *calm
	short.Hours = 48
	for _, c := range []struct {
		name     string
		sv       *Service
		f        AutoSizeFacts
		kind     string // "" = stays
		cpu, mem int
		hold     bool
	}{
		{"no metrics", svc(500, 512), AutoSizeFacts{}, "", 0, 0, false},
		{"oom raises", svc(500, 256), AutoSizeFacts{OOMs: 1}, SizeRaised, 500, 384, false},
		{"oom raises up to the bound", svc(500, 800), AutoSizeFacts{OOMs: 1}, SizeRaised, 500, 1024, false},
		{"oom at the bound", svc(500, 1024), AutoSizeFacts{OOMs: 1}, "", 0, 0, false},
		{"lowers by at most half", svc(500, 1024), AutoSizeFacts{Usage: calm}, SizeLowered, 250, 512, false},
		{"not below the bound", svc(150, 200), AutoSizeFacts{Usage: &SizeUsage{CPUP95: 1, MemPeak: 10, Hours: 168}}, SizeLowered, 100, 128, false},
		{"two days of data", svc(500, 1024), AutoSizeFacts{Usage: &short}, "", 0, 0, false},
		{"changed today", svc(500, 1024), AutoSizeFacts{Usage: calm, Last: last(SizeRaised, 3*time.Hour, 500, 512, 500, 1024)}, "", 0, 0, false},
		{"held after an undo", svc(500, 1024), AutoSizeFacts{Usage: calm, Last: held}, "", 0, 0, false},
		{"volumes only grow", vol, AutoSizeFacts{Usage: calm}, "", 0, 0, false},
		{"volumes grow on oom", vol, AutoSizeFacts{OOMs: 1}, "", 0, 0, false},
		{"cpu left alone", noCPU, AutoSizeFacts{Usage: calm}, SizeLowered, 500, 512, false},
		{"smaller size ran out", svc(250, 256), AutoSizeFacts{OOMs: 1, Last: last(SizeLowered, 48*time.Hour, 500, 512, 250, 256)}, SizeUndone, 500, 512, true},
		{"somebody else's size ran out", svc(250, 320), AutoSizeFacts{OOMs: 1, Last: last(SizeLowered, 48*time.Hour, 500, 512, 250, 256)}, SizeRaised, 250, 480, false},
		{"smaller size did not deploy", svc(250, 256), AutoSizeFacts{Failed: true, Last: last(SizeLowered, 10*time.Minute, 500, 512, 250, 256)}, SizeUndone, 500, 512, true},
		{"bigger size did not deploy", svc(500, 768), AutoSizeFacts{Failed: true, Last: last(SizeRaised, 10*time.Minute, 500, 512, 500, 768)}, SizeUndone, 500, 512, false},
		{"no retry right after", svc(500, 512), AutoSizeFacts{OOMs: 1, Last: last(SizeUndone, 10*time.Minute, 500, 768, 500, 512)}, "", 0, 0, false},
		{"an undo is not undone", svc(500, 512), AutoSizeFacts{Failed: true, Last: last(SizeUndone, 10*time.Minute, 250, 256, 500, 512)}, "", 0, 0, false},
		{"busy raises", svc(200, 256), AutoSizeFacts{Usage: &SizeUsage{CPUP95: 300, CPUMax: 400, MemP95: 200, MemPeak: 250, Hours: 30}}, SizeRaised, 390, 320, false},
	} {
		c.f.Now = now
		got := c.sv.NextSize(c.f)
		if c.kind == "" {
			if got != nil {
				t.Errorf("%s: %+v, want no change", c.name, got)
			}
			continue
		}
		if got == nil || got.Kind != c.kind || got.CPU != c.cpu || got.MemoryMB != c.mem || got.Hold.After(now) != c.hold || got.Reason == "" {
			t.Errorf("%s: %+v, want %s %d MHz %d MB hold %v", c.name, got, c.kind, c.cpu, c.mem, c.hold)
		}
	}
}

func TestAutoSizeValidate(t *testing.T) {
	for want, sv := range map[string]Service{
		"":                       {CPU: 200, MemoryMB: 256, AutoSize: &AutoSize{MinMemoryMB: 128, MaxMemoryMB: 512}},
		"outside its bounds":     {CPU: 200, MemoryMB: 1024, AutoSize: &AutoSize{MinMemoryMB: 128, MaxMemoryMB: 512}},
		"min_memory_mb":          {CPU: 200, MemoryMB: 256, AutoSize: &AutoSize{MinMemoryMB: 512, MaxMemoryMB: 128}},
		"or both":                {CPU: 200, MemoryMB: 256, AutoSize: &AutoSize{}},
		"not with memory_max_mb": {CPU: 200, MemoryMB: 256, MemoryMaxMB: 512, AutoSize: &AutoSize{MinMemoryMB: 128, MaxMemoryMB: 512}},
		"not with autoscaling":   {CPU: 200, MemoryMB: 256, Autoscale: &Autoscale{Min: 1, Max: 2, CPU: 70}, AutoSize: &AutoSize{MinCPU: 100, MaxCPU: 512}},
	} {
		var got []string
		for _, e := range sv.validateAutoSize("") {
			got = append(got, e.Error())
		}
		if s := strings.Join(got, "\n"); (want == "") != (s == "") || !strings.Contains(s, want) {
			t.Errorf("want %q, got %q", want, s)
		}
	}
}

func TestKeepAutoSize(t *testing.T) {
	z := &AutoSize{MinMemoryMB: 128, MaxMemoryMB: 512}
	old := &App{Services: []Service{{Name: "web", CPU: 300, MemoryMB: 384, AutoSize: z}, {Name: "big", CPU: 200, MemoryMB: 500, AutoSize: z}}}
	a := &App{Services: []Service{{Name: "web", CPU: 200, MemoryMB: 256, AutoSize: z}, {Name: "big", CPU: 200, MemoryMB: 256, AutoSize: &AutoSize{MinMemoryMB: 128, MaxMemoryMB: 300}}}}
	a.KeepAutoSize(old)
	if a.Services[0].MemoryMB != 384 || a.Services[0].CPU != 200 || a.Services[1].MemoryMB != 256 {
		t.Errorf("sizes: %+v", a.Services)
	}
}
