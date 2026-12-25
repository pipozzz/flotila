package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// activityNomad serves variables: reads and prefix lists.
func activityNomad(t *testing.T, vars map[string]api.VariableItems) *Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/vars":
			out := []api.VariableMetadata{}
			for p := range vars {
				if strings.HasPrefix(p, r.URL.Query().Get("prefix")) {
					out = append(out, api.VariableMetadata{Path: p})
				}
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasPrefix(r.URL.Path, "/v1/var/"):
			p := strings.TrimPrefix(r.URL.Path, "/v1/var/")
			items, ok := vars[p]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(api.Variable{Path: p, Items: items, ModifyIndex: 1})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &Server{nomad: c, store: store.New(c), token: "root-token"}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func activityFixture(t *testing.T, t0 time.Time) (*Server, *app.App) {
	a := &app.App{ID: app.MakeID("shop", "prod", "web"), Name: "web", Project: "shop", Environment: "prod", Image: "a:2"}
	vars := map[string]api.VariableItems{}
	for i, d := range []store.Deploy{
		{Seq: 1, Time: t0.Add(1 * time.Hour), JobVersion: 0, Image: "a:1", By: "ann"},
		{Seq: 2, Time: t0.Add(3 * time.Hour), JobVersion: 1, Image: "a:2", By: "bob"},
		{Seq: 3, Time: t0.Add(5 * time.Hour), JobVersion: 2, Image: "a:1"},
	} {
		spec := []string{`{"image":"a:1"}`, `{"image":"a:2","env":{"API_KEY":"h1"},"services":[{"name":"web","cpu":200}]}`, `{"image":"a:1"}`}[i]
		vars[fmt.Sprintf("flotila/deploys/%s/%06d", a.ID, d.Seq)] = api.VariableItems{"deploy": mustJSON(d), "spec": spec}
	}
	vars["flotila/env-history/"+a.ID] = api.VariableItems{"versions": mustJSON([]store.EnvVersion{
		{Version: 1, Time: t0.Add(2 * time.Hour), By: "bob", Added: []string{"API_KEY"}, Env: map[string]string{"API_KEY": "secret"}},
	})}
	vars["flotila/oncall/incidents/shop--inc-1"] = api.VariableItems{"incident": mustJSON(store.OncallIncident{
		ID: "shop--inc-1", Project: "shop", Name: a.ID, Event: "service_down", Detail: "web is down",
		Started: t0.Add(4 * time.Hour), Acked: t0.Add(4*time.Hour + time.Minute), AckedBy: "ann"})}
	vars["flotila/oncall/incidents/shop--inc-2"] = api.VariableItems{"incident": mustJSON(store.OncallIncident{
		ID: "shop--inc-2", Project: "shop", Name: "shop--prod--other", Started: t0.Add(4 * time.Hour)})}
	evs := []store.Event{
		{Type: "deploy_succeeded", Name: a.ID, Time: t0.Add(30 * time.Minute)}, // before the records: kept
		{Type: "build_failed", Name: a.ID, Time: t0.Add(150 * time.Minute), Detail: "build 1 of main"},
		{Type: "deploy_succeeded", Name: a.ID, Time: t0.Add(181 * time.Minute)}, // the records have it
		{Type: "service_down", Name: a.ID, Time: t0.Add(235 * time.Minute)},
		{Type: "incident_opened", Name: "shop--inc-1", Time: t0.Add(4 * time.Hour)},
		{Type: "service_down", Name: a.ID, Time: t0.Add(250 * time.Minute), Resolved: true},
		{Type: "audit", Name: a.ID, Method: "PUT", Path: "/api/apps/" + a.ID + "/notes", Status: 200, User: "ann", Time: t0.Add(260 * time.Minute)},
		{Type: "audit", Name: a.ID, Method: "PATCH", Path: "/api/apps/" + a.ID, Status: 200, User: "ann", Time: t0.Add(270 * time.Minute)},
		{Type: "audit", Name: a.ID, Method: "POST", Path: "/api/apps/" + a.ID + "/restart", Status: 403, Time: t0.Add(280 * time.Minute)},
		{Type: "audit", Name: a.ID, Method: "POST", Path: "/api/apps/" + a.ID + "/restart", Status: 200, User: "bob", Time: t0.Add(290 * time.Minute)},
		{Type: "cron_failed", Name: a.ID, Time: t0.Add(310 * time.Minute), Detail: "cron nightly failed"},
		{Type: "build_failed", Name: "shop--prod--other", Time: t0.Add(320 * time.Minute)},
	}
	for i := range evs {
		evs[i].Seq = uint64(i + 1)
	}
	vars["flotila/events/head"] = api.VariableItems{"seg": "0"}
	vars["flotila/events/seg/0"] = api.VariableItems{"events": mustJSON(evs)}
	return activityNomad(t, vars), a
}

func TestAppActivity(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	s, a := activityFixture(t, t0)
	page, err := s.activity(a, activityOptions{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range page.Items {
		got = append(got, it.Kind+":"+it.Title)
	}
	want := []string{
		"cron:Cron run failed",
		"rollback:Rolled back (version 2)",
		"restart:Restarted in place",
		"notes:Notes edited",
		"alert:Alert service_down resolved",
		"incident:Incident acknowledged",
		"incident:Incident opened",
		"alert:Alert service_down",
		"deploy:Deployed (version 1)",
		"build_failed:Build failed",
		"env:Env changed (version 1)",
		"deploy:Deployed (version 0)",
		"deploy:Deployed",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("items:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if page.Next != "" {
		t.Errorf("next on the last page: %q", page.Next)
	}
	dep := page.Items[8]
	if dep.By != "bob" || !slices.Equal(dep.Changes, []string{"env.API_KEY", "image", "services[web].cpu", "services[web].name"}) || dep.Link != "#/apps/"+a.ID+"/deploys" {
		t.Errorf("deploy: %+v", dep)
	}
	env := page.Items[10]
	if !slices.Equal(env.Added, []string{"API_KEY"}) || env.By != "bob" {
		t.Errorf("env: %+v", env)
	}
	b, _ := json.Marshal(page)
	if strings.Contains(string(b), "secret") {
		t.Errorf("an env value in the answer: %s", b)
	}

	// Pages of 4 add up to the whole timeline, without repeats.
	var paged []string
	o := activityOptions{Limit: 4}
	for range 10 {
		p, err := s.activity(a, o)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range p.Items {
			paged = append(paged, it.Kind+":"+it.Title)
		}
		if p.Next == "" {
			break
		}
		if o.Before, err = parseActivityCursor(p.Next); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(paged, want) {
		t.Errorf("paged:\n%s", strings.Join(paged, "\n"))
	}

	// Filters by group.
	p, err := s.activity(a, activityOptions{Limit: 100, Groups: []string{"deploy", "env"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range p.Items {
		if it.Group != "deploy" && it.Group != "env" {
			t.Errorf("filtered: %+v", it)
		}
	}
	if len(p.Items) != 5 {
		t.Errorf("filtered: %d items", len(p.Items))
	}
}

func TestActivityOptions(t *testing.T) {
	c := activityCursor{Time: time.Unix(1797930000, 5).UTC(), Key: "e:00000000000000000012", Seq: 62}
	back, err := parseActivityCursor(c.String())
	if err != nil || back != c {
		t.Fatalf("cursor: %+v %v", back, err)
	}
	o, err := parseActivityOptions(httptest.NewRequest("GET", "/x?limit=10&kinds=deploy,env&before="+c.String(), nil))
	if err != nil || o.Limit != 10 || !slices.Equal(o.Groups, []string{"deploy", "env"}) || o.Before != c {
		t.Errorf("options: %+v %v", o, err)
	}
	for _, q := range []string{"?limit=0", "?limit=201", "?kinds=nope", "?before=x", "?before=" + "YWJj"} {
		if _, err := parseActivityOptions(httptest.NewRequest("GET", "/x"+q, nil)); err == nil {
			t.Errorf("%s: no error", q)
		}
	}
	for _, k := range []string{"deploy", "rollback", "build_failed", "pause", "env", "alert", "notes", "change", "pipeline_held"} {
		if !slices.Contains(activityGroups, activityGroupOf(k)) {
			t.Errorf("%s: group %q", k, activityGroupOf(k))
		}
	}
}
