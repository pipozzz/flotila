package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestTraceTarget(t *testing.T) {
	web := &app.App{ID: "shop--prod--web", Name: "web", Environment: "prod", Services: []app.Service{{Name: "web"}},
		Databases: []app.DBLink{{DB: "shop--prod--main"}, {DB: "shop--prod--cache"}}}
	api := &app.App{ID: "shop--prod--api", Name: "api", Environment: "prod", Services: []app.Service{{Name: "web"}, {Name: "worker"}}}
	byName := map[string]*app.App{"prod/web": web, "prod/web-web": web, "prod/api": api, "prod/api-worker": api}
	dbs := map[string]*app.Database{"shop--prod--main": {ID: "shop--prod--main", Kind: "postgres"}, "shop--prod--cache": {ID: "shop--prod--cache", Kind: "valkey"}}
	hostOf := map[string]string{"api.example.com": api.ID}
	s := &Server{}
	for want, attrs := range map[string]map[string]string{
		api.ID:                     {"span_attr:peer.service": "api-worker"},
		api.ID + " ":               {"span_attr:server.address": "API.example.com"},
		"shop--prod--main":         {"span_attr:server.address": "shop--prod--main.service.consul"},
		"shop--prod--cache":        {"span_attr:db.system": "redis", "span_attr:server.address": "127.0.0.1"}, // a valkey database
		"shop--prod--cache ":       {"span_attr:db.system": "valkey"},
		"ext:api.stripe.com":       {"span_attr:server.address": "api.stripe.com"},
		"":                         {"span_attr:server.address": "localhost"},
		"shop--prod--main ":        {"span_attr:db.system": "postgresql"},
		"ext:payments.example.org": {"span_attr:net.peer.name": "payments.example.org"},
	} {
		if got := s.traceTarget(web, attrs, byName, dbs, hostOf); got != strings.TrimSpace(want) {
			t.Errorf("%v: %q, want %q", attrs, got, want)
		}
	}
}

func TestTraceEdges(t *testing.T) {
	var query string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		query = r.Form.Get("query")
		for _, row := range []map[string]string{
			{"resource_attr:flotila.environment": "prod", "resource_attr:flotila.app": "web", "span_attr:server.address": "api.stripe.com", "calls": "120", "errors": "6"},
			{"resource_attr:flotila.environment": "prod", "resource_attr:flotila.app": "web", "span_attr:server.address": "api.stripe.com", "calls": "60", "errors": "0"},
			{"resource_attr:flotila.environment": "prod", "resource_attr:flotila.app": "other", "span_attr:server.address": "x.example", "calls": "1"},
		} {
			b, _ := json.Marshal(row)
			w.Write(append(b, '\n'))
		}
	}))
	defer ts.Close()
	TracesAddr = strings.TrimPrefix(ts.URL, "http://")
	defer func() { TracesAddr = "" }()
	web := &app.App{ID: "shop--prod--web", Name: "web", Environment: "prod"}
	b := &mapBuilder{nodes: map[string]*mapNode{}, edges: map[string]*mapEdge{}}
	if err := (&Server{}).traceEdges(context.Background(), identity{}, "shop", "prod", time.Hour, []*app.App{web}, nil, nil, b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, `"resource_attr:flotila.project":="shop"`) || !strings.Contains(query, "kind:=3") || !strings.Contains(query, `"resource_attr:flotila.environment":="prod"`) {
		t.Fatalf("query %s", query)
	}
	e := b.edges["shop--prod--web|ext:api.stripe.com|trace|"]
	if e == nil || e.PerMinute != 3 || e.ErrorPct != 3.3 || b.nodes["ext:api.stripe.com"].Kind != "external" || len(b.edges) != 1 {
		t.Fatalf("edges %+v nodes %v", e, b.nodes)
	}
}
