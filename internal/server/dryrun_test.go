package server

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
)

func TestDiffEnvKeys(t *testing.T) {
	c := diffEnvKeys(map[string]string{"A": "1", "B": "2", "web:C": "3"}, map[string]string{"A": "1", "B": "x", "D": "4"})
	if !slices.Equal(c.Added, []string{"D"}) || !slices.Equal(c.Changed, []string{"B"}) || !slices.Equal(c.Removed, []string{"web:C"}) {
		t.Fatalf("%+v", c)
	}
	b, _ := json.Marshal(diffEnvKeys(nil, map[string]string{"SECRET": "hunter2"}))
	if strings.Contains(string(b), "hunter2") {
		t.Fatalf("value leaked: %s", b)
	}
}

func TestSummarizeImpact(t *testing.T) {
	svcs := impactOf(map[string]*api.DesiredUpdates{
		"web":    {DestructiveUpdate: 2},
		"worker": {InPlaceUpdate: 1, Place: 1},
		"gone":   nil,
	})
	if len(svcs) != 2 || svcs[0].Service != "web" || svcs[0].Restart != 2 || svcs[1].InPlace != 1 || svcs[1].Start != 1 {
		t.Fatalf("%+v", svcs)
	}
	kind, sum := summarizeImpact(svcs, false)
	if kind != "restart" || !strings.Contains(sum, "web (2)") || !strings.Contains(sum, "worker +1") {
		t.Fatalf("%s %s", kind, sum)
	}
	if kind, _ := summarizeImpact([]serviceImpact{{Service: "web", InPlace: 2}}, false); kind != "in_place" {
		t.Fatal(kind)
	}
	if kind, _ := summarizeImpact([]serviceImpact{{Service: "web", Unchanged: 2}}, false); kind != "none" {
		t.Fatal(kind)
	}
	if kind, sum := summarizeImpact([]serviceImpact{{Service: "web", Start: 2}}, true); kind != "create" || !strings.Contains(sum, "2 instance") {
		t.Fatal(kind, sum)
	}
}

// Only routes that honour dry_run skip the read-only guard and the audit.
func TestDryRunRoutes(t *testing.T) {
	mux := http.NewServeMux()
	got := map[string]bool{}
	for _, p := range []string{"PUT /api/apps/{name}", "DELETE /api/apps/{name}/runs/{run}", "PUT /api/addons/{name}"} {
		mux.HandleFunc(p, func(w http.ResponseWriter, r *http.Request) { got[p] = readOnlyAllowed(r) })
	}
	for _, c := range [][2]string{{"PUT", "/api/apps/a"}, {"DELETE", "/api/apps/a/runs/r"}, {"PUT", "/api/addons/a"}} {
		mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(c[0], c[1]+"?dry_run=true", nil))
	}
	if !got["PUT /api/apps/{name}"] || got["DELETE /api/apps/{name}/runs/{run}"] || got["PUT /api/addons/{name}"] {
		t.Fatalf("%v", got)
	}
}

// A dry run answers what a save would change and stores nothing.
func TestDryRunStoresNothing(t *testing.T) {
	s, vars := setupNomad(t)
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"},
		Protected: []app.ProtectedEnv{{Environment: "production", Required: 2}},
		Freezes:   []app.Freeze{{Environments: []string{"production"}, From: time.Now().Add(-time.Hour), Until: time.Now().Add(time.Hour), Reason: "launch"}}}); err != nil {
		t.Fatal(err)
	}
	deployer := identity{Name: "dev", Role: auth.Deployer, Via: "session", base: auth.Deployer, baseAll: true}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/apps/{name}", func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, deployer))
		s.gate("app.put", s.putApp)(w, r)
	})
	before := slices.Sorted(maps.Keys(vars))
	body := `{"image":"nginx:1.27","env":{"SECRET_KEY":"hunter2"},"services":[{"name":"web","port":80,"count":1}]}`
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/apps/shop--production--web?dry_run=true", strings.NewReader(body)))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "hunter2") {
		t.Fatalf("env value in the answer: %s", w.Body)
	}
	var out struct {
		DryRun   bool          `json:"dry_run"`
		New      bool          `json:"new"`
		Changes  []specChange  `json:"changes"`
		Env      envKeyChanges `json:"env"`
		Impact   deployImpact  `json:"impact"`
		Approval *dryApproval  `json:"approval"`
		Freeze   *dryFreeze    `json:"freeze"`
	}
	json.Unmarshal(w.Body.Bytes(), &out)
	if !out.DryRun || !out.New || len(out.Changes) == 0 || !slices.Equal(out.Env.Added, []string{"SECRET_KEY"}) {
		t.Fatalf("%s", w.Body)
	}
	if out.Approval == nil || out.Approval.Required != 2 || out.Freeze == nil || out.Freeze.Blocks || !strings.Contains(out.Freeze.Message, "launch") {
		t.Fatalf("gate: %s", w.Body)
	}
	if out.Impact.Kind != "unknown" { // the fake Nomad has no jobs API
		t.Fatalf("impact: %+v", out.Impact)
	}
	if after := slices.Sorted(maps.Keys(vars)); !slices.Equal(before, after) {
		t.Fatalf("variables changed: %v -> %v", before, after)
	}
	// Invalid requests are refused as a save would be.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("PUT", "/api/apps/shop--production--web?dry_run=true", strings.NewReader(`{"image":"","services":[{"name":"web","port":80}]}`)))
	if w.Code != 422 {
		t.Fatalf("invalid: %d %s", w.Code, w.Body)
	}
}

// A dry run's planned job must differ from the registered one only where
// the save's would: the env variable's index (job meta flotila.env) is
// what a Put leaves, so a count change alone plans no destructive update.
func TestDryRunPlansTheSavedJob(t *testing.T) {
	s, _ := setupNomad(t)
	saved := &app.App{ID: "shop--staging--w", Project: "shop", Environment: "staging", Name: "w", Image: "busybox:1.37",
		Env: map[string]string{"A": "one"}, Services: []app.Service{{Name: "worker", Count: 1}}}
	if err := s.store.Put(saved); err != nil {
		t.Fatal(err)
	}
	if saved.EnvVersion == 0 {
		t.Fatal("no env version")
	}
	scaled := *saved
	scaled.EnvVersion = 0 // as decoded from a request
	scaled.Services = []app.Service{{Name: "worker", Count: 2}}
	v, err := s.store.PlannedEnvVersion(&scaled)
	if err != nil || v != saved.EnvVersion {
		t.Fatalf("same env: %d %v, want %d", v, err, saved.EnvVersion)
	}
	scaled.EnvVersion = v
	if a, b := render.AppJob(saved).Meta, render.AppJob(&scaled).Meta; !maps.Equal(a, b) {
		t.Fatalf("meta differs: %v %v", a, b)
	}
	changed := *saved
	changed.Env = map[string]string{"A": "two"}
	if v, _ := s.store.PlannedEnvVersion(&changed); v == saved.EnvVersion {
		t.Fatal("a changed env keeps the version")
	}
	changed.Env = nil
	if v, _ := s.store.PlannedEnvVersion(&changed); v != 0 {
		t.Fatalf("no env: %d", v)
	}
}

func TestKeepScaledCounts(t *testing.T) {
	ptr := func(n int) *int { return &n }
	str := func(s string) *string { return &s }
	cur := &api.Job{TaskGroups: []*api.TaskGroup{{Name: str("web"), Count: ptr(7)}, {Name: str("worker"), Count: ptr(0)}, {Name: str("fixed"), Count: ptr(5)}}}
	scaling := func() *api.ScalingPolicy {
		mn, mx := int64(1), int64(5)
		return &api.ScalingPolicy{Min: &mn, Max: &mx}
	}
	job := &api.Job{TaskGroups: []*api.TaskGroup{
		{Name: str("web"), Count: ptr(1), Scaling: scaling()},
		{Name: str("worker"), Count: ptr(1), Scaling: scaling()},
		{Name: str("fixed"), Count: ptr(2)},
	}}
	keepScaledCounts(&app.App{ResumeCounts: map[string]int{"worker": 3}}, job, cur)
	if got := []int{*job.TaskGroups[0].Count, *job.TaskGroups[1].Count, *job.TaskGroups[2].Count}; !slices.Equal(got, []int{5, 3, 2}) {
		t.Fatalf("counts: %v", got)
	}
}
