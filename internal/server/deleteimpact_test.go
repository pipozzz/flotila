package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestCheckHost(t *testing.T) {
	for in, want := range map[string]string{
		"https://Shop.example.com/health": "shop.example.com",
		"shop.example.com:443":            "shop.example.com",
		"http://10.0.0.1:8080/":           "10.0.0.1",
		"heartbeat":                       "",
	} {
		if got := checkHost(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A delete's dry run lists what depends on the target and changes nothing.
func TestDeleteImpact(t *testing.T) {
	s, vars := setupNomad(t)
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	if err := s.writable(); err != nil {
		t.Fatal(err)
	}
	s.Handler()
	s.store.PutUser(&auth.User{Name: "ann", Role: auth.Admin, Created: time.Now()})
	secret, rec := auth.NewToken("ann", "t")
	s.store.PutToken("ann", rec)

	s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production", "staging"},
		Pipeline: &app.Pipeline{Stages: []app.PipelineStage{{Environment: "staging", Soak: "1h"}, {Environment: "production"}}}})
	db := "shop--production--main"
	if err := s.store.PutDB(&app.Database{ID: db, Name: "main", Project: "shop", Environment: "production", Kind: "postgres", Version: "17"}); err != nil {
		t.Fatal(err)
	}
	web := &app.App{ID: "shop--production--web", Name: "web", Project: "shop", Environment: "production", Image: "nginx:1",
		Source:    &app.GitSource{Repo: "https://example.com/shop.git"},
		Services:  []app.Service{{Name: "web", Port: 80, Domains: []string{"shop.example.com"}}},
		Databases: []app.DBLink{{DB: db}}}
	api := &app.App{ID: "shop--production--api", Name: "api", Project: "shop", Environment: "production", Image: "nginx:1",
		Services: []app.Service{{Name: "api", Port: 80, DependsOn: []app.Dependency{{App: "web"}}}}}
	cron := &app.App{ID: "shop--production--cron", Name: "cron", Project: "shop", Environment: "production", Image: "nginx:1",
		Source:   &app.GitSource{FromApp: web.ID},
		Services: []app.Service{{Name: "cron"}}}
	for _, a := range []*app.App{web, api, cron} {
		if err := s.store.Put(a); err != nil {
			t.Fatal(err)
		}
	}
	s.store.PutAlertRule(&store.AlertRule{Name: "web-5xx", Kind: "error_rate", Project: "shop", App: "web"})
	s.store.PutCheck(&store.Check{ID: "shop--front", Project: "shop", Name: "front", Type: "http", Target: "https://shop.example.com/"})
	s.store.PutStatusPage(&store.StatusPage{Name: "status", Project: "shop", Title: "Shop", Components: []store.Component{{Name: "Front", Check: "shop--front"}}})

	snapshot := func() map[string]uint64 {
		m := map[string]uint64{}
		for k, v := range vars {
			if !strings.HasPrefix(k, "flotila/tokens/") { // last_used, at most hourly
				m[k] = v.ModifyIndex
			}
		}
		return m
	}
	before := snapshot()
	call := func(target string) (int, deleteImpact, string) {
		r := httptest.NewRequest("DELETE", target, nil)
		r.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		s.mux.ServeHTTP(w, r)
		var d deleteImpact
		json.Unmarshal(w.Body.Bytes(), &d)
		return w.Code, d, w.Body.String()
	}
	has := func(d deleteImpact, kind, id string) bool {
		return slices.ContainsFunc(d.Dependents, func(x impactDep) bool { return x.Kind == kind && x.ID == id })
	}

	code, d, body := call("/api/apps/" + web.ID + "?dry_run=true")
	if code != 200 || !d.DryRun || d.Kind != "app" || !d.Confirm || d.Trash == nil || d.Trash.Days != 7 {
		t.Fatalf("app: %d %s", code, body)
	}
	for _, want := range [][2]string{{"app", api.ID}, {"app", cron.ID}, {"check", "shop--front"}, {"status_page", "status"}, {"alert_rule", "web-5xx"}, {"pipeline", "shop"}} {
		if !has(d, want[0], want[1]) {
			t.Errorf("app: no %v in %s", want, body)
		}
	}
	if !slices.Equal(d.Addons, []string{db}) {
		t.Fatalf("add-ons only it uses: %v", d.Addons)
	}
	// Not one that another app uses, live or in the trash.
	api.Databases = web.Databases
	s.store.Put(api)
	if _, d, _ := call("/api/apps/" + web.ID + "?dry_run=true"); len(d.Addons) != 0 {
		t.Fatalf("a shared add-on is offered: %v", d.Addons)
	}
	api.Databases = nil
	s.store.Put(api)
	before = snapshot()
	// Skipping the trash: nothing kept in it, the volumes question stands.
	if code, d, body = call("/api/apps/" + web.ID + "?dry_run=true&purge=true"); code != 200 || d.Trash != nil || len(d.Destroyed) < 2 {
		t.Fatalf("purge: %d %s", code, body)
	}

	code, d, body = call("/api/addons/" + db + "?dry_run=true")
	if code != 200 || d.Kind != "addon" || !strings.Contains(d.Refused, web.ID) || !has(d, "app", web.ID) {
		t.Fatalf("db: %d %s", code, body)
	}

	code, d, body = call("/api/projects/shop/environments/production?dry_run=true")
	if code != 200 || d.Kind != "environment" || d.Refused != "" || len(d.Contents) != 4 || has(d, "app", api.ID) || !has(d, "pipeline", "shop") {
		t.Fatalf("environment: %d %s", code, body)
	}
	code, d, body = call("/api/projects/shop?dry_run=true")
	if code != 200 || d.Kind != "project" || !strings.Contains(d.Refused, "not empty") || len(d.Contents) != 4 {
		t.Fatalf("project: %d %s", code, body)
	}

	if after := snapshot(); !maps.Equal(before, after) {
		t.Fatalf("variables changed: %v -> %v", before, after)
	}
	if _, err := s.store.Get(web.ID); err != nil {
		t.Fatalf("the app went: %v", err)
	}
	// Without dry_run the database delete is still refused while linked.
	if code, _, body := call("/api/addons/" + db); code != http.StatusConflict {
		t.Fatalf("real delete: %d %s", code, body)
	}
}
