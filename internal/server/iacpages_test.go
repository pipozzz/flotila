package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Status pages, webhooks and environment schedules in flotila.yaml.
func TestPlanPagesWebhooksSchedules(t *testing.T) {
	nc, done := fakeVars(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc), token: "root-token"}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"shop", "blog"} {
		if err := s.store.PutProject(&app.Project{Name: p, Environments: []string{"prod", "staging"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.store.PutStatusPage(&store.StatusPage{Name: "taken", Project: "blog", Title: "Blog"}); err != nil {
		t.Fatal(err)
	}
	h := s.Handler()
	do := func(method, path, file string) (int, plan, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(file))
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
	envs := "project: shop\nenvironments:\n  prod: {}\n  staging: "
	lists := `
checks:
  web: {target: https://shop.example.com, interval_seconds: 60}
status_pages:
  shop: {title: Shop status, components: [{name: Website, check: web}], branding: {accent: "#AA0000"}}
webhooks:
  audit: {url: https://203.0.113.9/hook, events: [deploy_failed, deploy_failed]}
`
	sched := `{schedule: {pause: ["0 20 * * 1-5"], resume: ["0 7 * * 1-5"], time_zone: Europe/Bratislava}}`
	code, pl, body := do("POST", "/api/apply", envs+sched+lists)
	if want := "check shop--web create, status_page shop create, webhook audit create, schedule staging create"; code != 200 || kinds(pl) != want {
		t.Fatalf("apply: %d %q, want %q\n%s", code, kinds(pl), want, body)
	}
	hook, err := s.store.GetWebhook("shop--audit")
	if err != nil || hook.Secret == "" || len(hook.Events) != 1 {
		t.Fatalf("webhook: %+v %v", hook, err)
	}
	if strings.Contains(body, hook.Secret) {
		t.Error("the signing secret in the answer")
	}
	if p, err := s.store.GetStatusPage("shop"); err != nil || p.Components[0].Check != "shop--web" {
		t.Fatalf("page: %+v %v", p, err)
	}
	if _, pl, body = do("POST", "/api/plan", envs+sched+lists); len(pl.Changes) != 0 {
		t.Errorf("the same file again: %s", body)
	}
	_, _, export := do("GET", "/api/projects/shop/export", "")
	if !strings.Contains(export, "check: web") || !strings.Contains(export, "audit") || !strings.Contains(export, "0 20 * * 1-5") || strings.Contains(export, hook.Secret) {
		t.Errorf("export:\n%s", export)
	}
	if _, pl, body = do("POST", "/api/plan?prune=true", export); len(pl.Changes) != 0 {
		t.Errorf("the export planned: %s", body)
	}

	// A webhook without events gets all again; its secret stays.
	if _, pl, body = do("POST", "/api/apply", envs+"{}\nwebhooks: {audit: {url: https://203.0.113.9/hook}}\n"); kinds(pl) != "webhook audit update" {
		t.Errorf("all events: %s", body)
	}
	if h2, _ := s.store.GetWebhook("shop--audit"); len(h2.Events) != 0 || h2.Secret != hook.Secret {
		t.Errorf("webhook: %+v", h2)
	}

	for file, want := range map[string]string{
		envs + "{}\nstatus_pages: {taken: {title: X}}\n":                                              "another project",
		envs + "{}\nstatus_pages: {shop: {title: X, components: [{name: A, check: nope}]}}\n":         "no check",
		envs + "{}\nstatus_pages: {shop: {title: X, password: secretsecret}}\n":                       "not in a file",
		envs + "{}\nstatus_pages: {shop: {title: X, access: password}}\n":                             "first",
		envs + "{}\nwebhooks: {audit: {url: https://203.0.113.9/hook, secret: aaaaaaaaaaaaaaaaaa}}\n": "secret",
		envs + "{}\nwebhooks: {audit: {url: 'ftp://x'}}\n":                                            "url",
		envs + `{schedule: {pause: ["x"], resume: ["0 7 * * *"]}}`:                                    "cron",
		envs + sched + "\nprotected: [{environment: staging}]\n":                                             "protected",
	} {
		if code, _, body := do("POST", "/api/plan", file); code < 400 || !strings.Contains(body, want) {
			t.Errorf("%s: %d %s, want %q", file, code, body, want)
		}
	}

	// Everything removed; the check after the page that showed it.
	if code, pl, body = do("POST", "/api/apply?prune=true", envs+"{schedule: {}}\nchecks: {}\nstatus_pages: {}\nwebhooks: {}\n"); code != 200 || kinds(pl) != "status_page shop delete, check shop--web delete, webhook audit delete, schedule staging delete" {
		t.Errorf("prune: %d %s", code, body)
	}
}
