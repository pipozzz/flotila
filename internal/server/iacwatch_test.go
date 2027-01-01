package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Checks and alert rules of flotila.yaml: created, exported, unchanged on
// the next plan, secrets kept, pruned only when asked, and never a rule of
// another project.
func TestPlanChecksAndAlerts(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc), token: "root-token"}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"shop", "blog"} {
		if err := s.store.PutProject(&app.Project{Name: p, Environments: []string{"prod"}}); err != nil {
			t.Fatal(err)
		}
	}
	h := s.Handler()
	post := func(path, file string) (int, plan, string) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(file))
		req.Header.Set("Authorization", "Bearer root-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var pl plan
		json.Unmarshal(rec.Body.Bytes(), &pl)
		return rec.Code, pl, rec.Body.String()
	}
	kinds := func(pl plan) string {
		var out []string
		for _, c := range pl.Changes {
			out = append(out, c.Kind+" "+c.ID+" "+c.Action)
		}
		return strings.Join(out, ", ")
	}
	head := "project: shop\nenvironments: {prod: {}}\n"
	file := head + `checks:
  web: {target: https://shop.example.com, interval_seconds: 60}
  login:
    type: http-steps
    steps:
      - {method: GET, url: https://shop.example.com/login, headers: [{name: Authorization, value: Bearer abc}]}
alerts:
  shop-slow: {kind: latency_high, threshold: 800, for_seconds: 300}
`
	code, pl, body := post("/api/apply", file)
	if want := "check shop--login create, check shop--web create, alert shop-slow create"; code != 200 || kinds(pl) != want {
		t.Fatalf("apply: %d %q, want %q\n%s", code, kinds(pl), want, body)
	}
	if strings.Contains(body, "Bearer abc") {
		t.Error("a secret header's value in the plan")
	}
	if x, err := s.store.GetAlertRule("shop-slow"); err != nil || x.Project != "shop" || x.Threshold != 800 {
		t.Fatalf("the rule: %+v %v", x, err)
	}
	if _, pl, body = post("/api/plan", file); len(pl.Changes) != 0 {
		t.Errorf("the same file again: %s", body)
	}

	// The export plans to nothing and does not name the secret.
	req := httptest.NewRequest("GET", "/api/projects/shop/export", nil)
	req.Header.Set("Authorization", "Bearer root-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	export := rec.Body.String()
	if !strings.Contains(export, "shop-slow") || !strings.Contains(export, "login") || strings.Contains(export, "Bearer abc") {
		t.Errorf("export:\n%s", export)
	}
	if _, pl, body = post("/api/plan", export); len(pl.Changes) != 0 {
		t.Errorf("the export planned: %s", body)
	}
	if _, pl, _ = post("/api/apply", strings.Replace(export, "threshold: 800", "threshold: 900", 1)); kinds(pl) != "alert shop-slow update" {
		t.Errorf("a changed threshold: %q", kinds(pl))
	}
	if c, err := s.store.GetCheck("shop--login"); err != nil || c.Steps[0].Headers[0].Value != "Bearer abc" {
		t.Errorf("the stored secret: %+v %v", c, err)
	}

	// Left out: kept. An empty list with prune: removed.
	if _, pl, body = post("/api/plan?prune=true", head); len(pl.Changes) != 0 {
		t.Errorf("lists left out: %s", body)
	}
	if _, pl, body = post("/api/plan", head+"alerts: {}\n"); len(pl.Changes) != 0 || !strings.Contains(body, "alert shop-slow is not in the file") {
		t.Errorf("an empty list without prune: %s", body)
	}
	if _, pl, body = post("/api/apply?prune=true", head+"checks: {}\nalerts: {}\n"); kinds(pl) != "check shop--login delete, check shop--web delete, alert shop-slow delete" {
		t.Errorf("prune: %s", body)
	}
	if cs, _ := s.store.ListChecks(); len(cs) != 0 {
		t.Errorf("checks left: %d", len(cs))
	}

	// Refused.
	if err := s.store.PutAlertRule(&store.AlertRule{Name: "blog-slow", Kind: "latency_high", Threshold: 1, Project: "blog"}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"another project's rule":    {"alerts: {blog-slow: {kind: latency_high, threshold: 5}}", "outside this project"},
		"a built-in rule":           {"alerts: {latency_high: {threshold: 5}}", "built-in"},
		"another project":           {"alerts: {x: {kind: latency_high, threshold: 5, project: blog}}", "own project"},
		"a node alert":              {"alerts: {x: {kind: node_down}}", "about nodes"},
		"an unknown field":          {"alerts: {x: {kind: latency_high, treshold: 5}}", "treshold"},
		"an unknown field, check":   {"checks: {x: {target: https://a.example.com, url: y}}", "url"},
		"an invalid check":          {"checks: {x: {type: tcp, target: nope}}", "check x"},
		"no threshold":              {"alerts: {x: {kind: latency_high}}", "threshold"},
		"an unknown kind in a plan": {"alerts: {x: {kind: nope}}", "kind"},
	} {
		if code, _, body := post("/api/plan", head+c[0]+"\n"); code != 422 || !strings.Contains(body, c[1]) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	// A project that comes with the file.
	if code, pl, body := post("/api/plan", "project: neu\nenvironments: {prod: {}}\nchecks: {a: {target: https://a.example.com}}\nalerts: {neu-slow: {kind: latency_high, threshold: 5}}\n"); code != 200 || kinds(pl) != "project neu create, check neu--a create, alert neu-slow create" {
		t.Errorf("a new project: %d %s", code, body)
	}
}
