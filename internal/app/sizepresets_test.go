package app

import (
	"strings"
	"testing"
)

func TestSizePresetsForProject(t *testing.T) {
	var none *SizePresets
	if got := none.ForProject("shop"); len(got) != 5 || got[0].Name != "xs" || got[4].Name != "xl" {
		t.Fatalf("defaults: %+v", got)
	}
	rec := &SizePresets{
		Presets: []SizePreset{{Name: "L", CPU: 1000, MemoryMB: 1024}, {Name: "s", CPU: 200, MemoryMB: 256, MemoryMaxMB: 128}},
		Projects: map[string]ProjectSizes{
			"shop":  {Allow: []string{"s", "big"}, Presets: []SizePreset{{Name: "big", CPU: 4000, MemoryMB: 8192}}},
			"empty": {},
		},
	}
	rec.Normalize()
	if rec.Presets[0].Name != "s" || rec.Presets[1].Name != "l" || rec.Presets[0].MemoryMaxMB != 0 {
		t.Fatalf("normalize: %+v", rec.Presets)
	}
	if _, ok := rec.Projects["empty"]; ok {
		t.Fatal("an empty override stays")
	}
	if err := rec.Validate(); err != nil {
		t.Fatal(err)
	}
	got := rec.ForProject("shop")
	if len(got) != 2 || got[0].Name != "s" || got[1].Name != "big" {
		t.Fatalf("shop: %+v", got)
	}
	if got := rec.ForProject("other"); len(got) != 2 || got[1].Name != "l" {
		t.Fatalf("other: %+v", got)
	}
	rec.Projects["shop"] = ProjectSizes{Allow: []string{"nope"}}
	if err := rec.Validate(); err == nil || !strings.Contains(err.Error(), "no preset") {
		t.Fatalf("allow of an unknown preset: %v", err)
	}
	bad := &SizePresets{Presets: []SizePreset{{Name: "x", CPU: 1, MemoryMB: 1}, {Name: "x", CPU: 100, MemoryMB: 100}}}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "cpu") || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("bad: %v", err)
	}
	if err := (&SizePresets{}).Validate(); err == nil {
		t.Fatal("an empty list")
	}
}

func TestPresetMatchNearestFit(t *testing.T) {
	ps := DefaultSizePresets()
	if MatchPreset(ps, 500, 512, 0) != "m" || MatchPreset(ps, 500, 512, 1024) != "m" || MatchPreset(ps, 500, 512, 2048) != "" || MatchPreset(ps, 501, 512, 0) != "" {
		t.Fatal("match")
	}
	if p, _ := NearestPreset(ps, 300, 200); p.Name != "m" {
		t.Fatalf("nearest: %s", p.Name)
	}
	if p, _ := NearestPreset(ps, 100, 2000); p.Name != "xl" {
		t.Fatalf("nearest by memory: %s", p.Name)
	}
	if p, _ := NearestPreset(ps, 9000, 9000); p.Name != "xl" {
		t.Fatalf("larger than all: %s", p.Name)
	}
	if _, ok := NearestPreset(nil, 1, 1); ok {
		t.Fatal("empty")
	}
	if p, ok := FindPreset(ps, " M "); !ok || p.CPU != 500 {
		t.Fatal("find")
	}
	fit := PresetsFit(ps, &Quota{CPU: 2000, MemoryMB: 4096}, Usage{CPU: 1000, MemoryMB: 1024})
	if fit["xs"] != 10 || fit["m"] != 2 || fit["xl"] != 0 {
		t.Fatalf("fit: %v", fit)
	}
	if fit := PresetsFit(ps, &Quota{MemoryMB: 1024}, Usage{}); fit["s"] != 4 {
		t.Fatalf("memory only: %v", fit)
	}
	if PresetsFit(ps, &Quota{Apps: 3}, Usage{}) != nil || PresetsFit(ps, nil, Usage{}) != nil {
		t.Fatal("no cpu/memory quota")
	}
}

func TestPolicySizes(t *testing.T) {
	p := Policy{Name: "sizes", Sizes: []string{"S", "m"}}
	if err := p.Validate(nil); err != nil || p.Sizes[0] != "s" {
		t.Fatalf("validate: %v %v", err, p.Sizes)
	}
	a := &App{Services: []Service{{Name: "web", CPU: 500, MemoryMB: 512}, {Name: "worker", CPU: 300, MemoryMB: 512}}}
	got := p.CheckApp(a)
	if len(got) != 1 || !strings.Contains(got[0], "service worker: 300 MHz / 512 MB matches none of the sizes s, m") {
		t.Fatalf("app: %v", got)
	}
	d := &Database{CPU: 1000, MemoryMB: 1024}
	if got := p.CheckDB(d); len(got) != 1 {
		t.Fatalf("db: %v", got)
	}
	if got := (&Policy{Name: "x", Sizes: []string{"huge"}}).CheckDB(d); len(got) != 1 || !strings.Contains(got[0], "huge: no size preset") {
		t.Fatalf("unknown name: %v", got)
	}
	p.SizeDefs = []SizePreset{{Name: "m", CPU: 1000, MemoryMB: 1024}}
	if got := p.CheckDB(d); len(got) != 0 {
		t.Fatalf("db with the project's presets: %v", got)
	}
	if err := (&Policy{Name: "x", Sizes: []string{"Not OK"}}).Validate(nil); err == nil {
		t.Fatal("a bad size name")
	}
}

func TestSnapToPresets(t *testing.T) {
	doc := &ProjectFile{Environments: map[string]EnvironmentFile{"production": {
		Apps: map[string]map[string]any{"web": {"services": []any{
			map[string]any{"name": "web", "cpu": float64(300), "memory_mb": float64(300), "memory_max_mb": float64(600)},
			map[string]any{"name": "worker"},
		}}},
		Databases: map[string]map[string]any{"db": {"kind": "postgres", "memory_mb": float64(700)}},
	}}}
	notes := SnapToPresets(doc, DefaultSizePresets())
	env := doc.Environments["production"]
	web := env.Apps["web"]["services"].([]any)[0].(map[string]any)
	if web["cpu"] != 500 || web["memory_mb"] != 512 || web["memory_max_mb"] != 1024 {
		t.Fatalf("web: %v", web)
	}
	if w := env.Apps["web"]["services"].([]any)[1].(map[string]any); len(w) != 1 {
		t.Fatalf("worker untouched: %v", w)
	}
	if db := env.Databases["db"]; db["memory_mb"] != 1024 || db["cpu"] != 1000 {
		t.Fatalf("db: %v", db)
	}
	if len(notes) != 2 || !strings.Contains(notes[0], "size") {
		t.Fatalf("notes: %v", notes)
	}
	big := &ProjectFile{Environments: map[string]EnvironmentFile{"p": {Databases: map[string]map[string]any{"db": {"memory_mb": float64(8192)}}}}}
	notes = SnapToPresets(big, DefaultSizePresets())
	if big.Environments["p"].Databases["db"]["memory_mb"] != float64(8192) || !strings.Contains(notes[0], "kept") {
		t.Fatalf("larger than every preset: %v %v", big.Environments["p"].Databases["db"], notes)
	}
}
