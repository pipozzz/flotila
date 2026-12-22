package render

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestLogCollectorExclusions(t *testing.T) {
	probe := app.LogExclusion{App: "web", Stream: "stdout", Contains: `GET /healthz "x" {y} it's \`}
	sampled := app.LogExclusion{Environment: "staging", Service: "worker", Regex: `(?i)^debug\b.*'quoted'`, Sample: 10}
	projects := []*app.Project{
		{Name: "blog"},
		{Name: "shop", Environments: []string{"production", "staging"}, Logs: &app.ProjectLogs{Exclude: []app.LogExclusion{probe, sampled}}},
	}
	out := LogCollector(testDrains(), projects)
	if p := os.Getenv("FLOTILA_DUMP_DRAINS"); p != "" {
		os.WriteFile(p, []byte(out), 0o644)
	}
	var cfg struct {
		Transforms map[string]map[string]any
		Sinks      map[string]map[string]any
	}
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatal(err)
	}
	f, s := cfg.Transforms[probe.ComponentID("shop")], cfg.Transforms[sampled.ComponentID("shop")]
	if f["type"] != "filter" || f["inputs"].([]any)[0] != "shape" {
		t.Fatalf("filter %v", f)
	}
	if s["type"] != "sample" || s["rate"] != float64(10) || s["inputs"].([]any)[0] != probe.ComponentID("shop") || s["condition"] != nil {
		t.Fatalf("sample %v", s)
	}
	if k := cfg.Transforms[LogKept]; k["inputs"].([]any)[0] != sampled.ComponentID("shop") || k["condition"] != "true" {
		t.Fatalf("kept %v", k)
	}
	// Drains read what is kept.
	if in := cfg.Transforms["drain__shop__hook__in"]["inputs"].([]any); in[0] != LogKept {
		t.Fatalf("drain input %v", in)
	}
	// The filter keeps what the rule does not match: scope and pattern.
	want := `!(.namespace == "default" && .project == "shop" && .app == "web" && .stream == "stdout" && match(string(.message) ?? "", r'GET /healthz "x" \{y\} it\x27s \\'))`
	if f["condition"] != want {
		t.Fatalf("condition\n%s\nwant\n%s", f["condition"], want)
	}
	cond := s["exclude"].(string)
	if !strings.Contains(cond, `.environment == "staging" && .group == "worker"`) || !strings.Contains(cond, `r'(?i)^debug\b.*\x27quoted\x27'`) {
		t.Fatalf("sample exclude %s", cond)
	}
	// The regex literals have no quote inside and compile as written.
	lit := regexp.MustCompile(`r'([^']*)'`)
	for _, c := range []string{f["condition"].(string), cond} {
		m := lit.FindStringSubmatch(c)
		if m == nil {
			t.Fatalf("no literal in %s", c)
		}
		if _, err := regexp.Compile(m[1]); err != nil {
			t.Fatalf("%s: %v", m[1], err)
		}
	}
	if !regexp.MustCompile(lit.FindStringSubmatch(f["condition"].(string))[1]).MatchString(`- GET /healthz "x" {y} it's \ 200`) {
		t.Fatal("rendered pattern does not match the line")
	}

	// No rules: a pass-through, drains on it; the legacy config keeps shape.
	empty := LogCollector(nil, projects[:1])
	if !strings.Contains(empty, `"logs_kept": {`) || !strings.Contains(empty, `"shape"`) {
		t.Fatalf("empty %s", empty)
	}
	if legacy := LogDrains(testDrains()); strings.Contains(legacy, LogKept) || strings.Contains(legacy, "exclude__") {
		t.Fatalf("legacy %s", legacy)
	}
}

// TestLogCollectorJobFile: the collector's job file reads LogKept in the
// store's sink and defines a pass-through one while its variable is empty.
func TestLogCollectorJobFile(t *testing.T) {
	b, err := os.ReadFile("../../deploy/jobs/log-collector.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !strings.Contains(src, "inputs: [logs_kept, drain_status]") || !strings.Contains(src, `"exclude-metrics"`) {
		t.Fatal("store sink does not read logs_kept")
	}
	m := regexp.MustCompile("\\$d := `([^`]*)`").FindStringSubmatch(src)
	if m == nil {
		t.Fatal("no default for drains.json")
	}
	var def struct{ Transforms map[string]map[string]any }
	if err := json.Unmarshal([]byte(m[1]), &def); err != nil || def.Transforms[LogKept]["inputs"].([]any)[0] != "shape" {
		t.Fatalf("default %s: %v", m[1], err)
	}
}
