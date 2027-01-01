package server

import (
	"net/http/httptest"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// A deleted project takes what watched it and who could get in with it;
// other projects keep theirs.
func TestDeleteProjectTakesItsRecords(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc), token: "root-token"}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.store.PutSchema(&store.Schema{Version: SchemaVersion}))
	for _, p := range []string{"shop", "blog"} {
		must(s.store.PutProject(&app.Project{Name: p, Environments: []string{"prod"}}))
		must(s.store.PutCheck(&store.Check{ID: p + "--web", Project: p, Name: "web", Type: "http", Target: "https://x"}))
		must(s.store.PutStatusPage(&store.StatusPage{Name: p, Project: p, Title: p}))
		must(s.store.PutAlertRule(&store.AlertRule{Name: p + "-slow", Kind: "latency_high", Project: p}))
		must(s.store.PutAlertEndpoint(&store.AlertEndpoint{Project: p, Name: "am", Hash: p + "0123456789abcdef"}))
		must(s.store.PutPolicy(&store.EscalationPolicy{ID: p + "--ops", Project: p, Name: "ops"}))
		must(s.store.PutSchedule(&store.Schedule{ID: p + "--ops", Project: p, Name: "ops"}))
		must(s.store.PutWatch(&store.Watch{Name: p, Selector: store.Selector{Project: p, Labels: map[string]string{"a": "b"}}}))
		must(s.store.PutCITrust(&store.CITrust{Project: p, Name: "ci"}))
		must(s.store.PutSecretStore(&app.SecretStore{Project: p, Name: "vault"}))
	}
	must(s.store.PutAlertRule(&store.AlertRule{Name: "node_down", Kind: "node_down", Escalation: "shop--ops"}))

	req := httptest.NewRequest("DELETE", "/api/projects/shop", nil)
	req.Header.Set("Authorization", "Bearer root-token")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 204 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	count := func(what string, n int, err error, want int) {
		t.Helper()
		if err != nil || n != want {
			t.Errorf("%s: %d left, want %d (%v)", what, n, want, err)
		}
	}
	checks, err := s.store.ListChecks()
	count("checks", len(checks), err, 1)
	pages, err := s.store.ListStatusPages()
	count("pages", len(pages), err, 1)
	rules, err := s.store.ListAlertRules()
	count("rules", len(rules), err, 2)
	for _, x := range rules {
		if x.Project == "shop" || x.Escalation != "" {
			t.Errorf("rule %+v", x)
		}
	}
	ps, err := s.store.ListPolicies()
	count("policies", len(ps), err, 1)
	scs, err := s.store.ListSchedules()
	count("schedules", len(scs), err, 1)
	ws, err := s.store.ListWatches()
	count("watches", len(ws), err, 1)
	for p, want := range map[string]int{"shop": 0, "blog": 1} {
		es, err := s.store.AlertEndpoints(p)
		count(p+" endpoints", len(es), err, want)
		ts, err := s.store.ListCITrust(p)
		count(p+" CI trust", len(ts), err, want)
		ss, err := s.store.ListSecretStores(p)
		count(p+" secret stores", len(ss), err, want)
	}
}
