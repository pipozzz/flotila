package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestQuickFixes(t *testing.T) {
	a := diagApp()
	a.Services[1].MemoryMaxMB = 512 // the worker bursts: 128, up to 512
	f := memoryFix(a, []string{"web", "worker", "nope"})
	want := map[string]any{"services": map[string]any{"web": map[string]any{"memory_mb": 384}, "worker": map[string]any{"memory_max_mb": 768}}}
	if f == nil || !reflect.DeepEqual(f.Patch, want) || f.App != a.ID || f.Label != "Raise the memory of web to 384 MB, worker to 768 MB" {
		t.Fatalf("memory: %+v", f)
	}
	a.Services[0].MemoryMB = app.MemoryMaxLimitMB
	if f := memoryFix(a, []string{"web"}); f != nil {
		t.Fatalf("at the limit: %+v", f)
	}
	a.Services[0].CPU = 100
	if f := cpuFix(a, []string{"web"}); f == nil || !reflect.DeepEqual(f.Patch, map[string]any{"services": map[string]any{"web": map[string]any{"cpu": 150}}}) {
		t.Fatalf("cpu: %+v", f)
	}
	if f := cpuFix(a, nil); f != nil {
		t.Fatalf("no services: %+v", f)
	}
	for _, c := range []struct {
		svc     string
		exposed []string
		port    int
	}{
		{"web", []string{"3000/tcp"}, 3000},
		{"web", []string{"3000/tcp", "53/udp"}, 3000},
		{"web", []string{"80/tcp"}, 0},               // the service's own
		{"web", []string{"3000/tcp", "9090/tcp"}, 0}, // no guess
		{"web", nil, 0},
		{"worker", []string{"3000/tcp"}, 0}, // no port
	} {
		f := portFix(a, c.svc, c.exposed)
		if (f != nil) != (c.port != 0) {
			t.Fatalf("%v: %+v", c, f)
		}
		if f != nil && !reflect.DeepEqual(f.Patch, map[string]any{"services": map[string]any{c.svc: map[string]any{"port": c.port}}}) {
			t.Fatalf("%v: %+v", c, f)
		}
	}
}

func TestTodoItems(t *testing.T) {
	a := diagApp()
	apps := map[string]*app.App{a.ID: a}
	items := sizeTodo(apps, []serviceSize{
		{App: a.ID, Service: "web", Count: 2, Verdict: app.SizeUnder, OOMKills: 2, CPU: app.Resource{Reserved: 100, Suggested: 100, Verdict: app.SizeOK},
			Memory: app.Resource{Reserved: 256, Suggested: 384, Verdict: app.SizeUnder, Reason: "2 out-of-memory kills"}},
		{App: a.ID, Service: "worker", Count: 1, Verdict: app.SizeOver, CPU: app.Resource{Reserved: 500, Suggested: 100}, Memory: app.Resource{Reserved: 128, Suggested: 128}},
		{App: "gone", Service: "web", Verdict: app.SizeUnder},
	})
	if len(items) != 2 {
		t.Fatalf("items: %+v", items)
	}
	if it := items[0]; it.Level != "fail" || it.Title != "web needs more room" || !strings.Contains(it.Detail, "out-of-memory") || it.Fix == nil ||
		!reflect.DeepEqual(it.Fix.Patch["services"], map[string]any{"web": map[string]any{"cpu": 100, "memory_mb": 384}}) {
		t.Fatalf("under: %+v", it)
	}
	if it := items[1]; it.Level != "info" || it.Title != "1 service in shop reserves more than it uses" || !strings.Contains(it.Detail, "400 MHz") {
		t.Fatalf("over: %+v", it)
	}

	h := healthTodo(&healthReport{Checks: []healthCheck{{ID: "a", Status: "ok"}, {ID: "certificates", Category: "edge", Title: "Certificates", Status: "fail", Finding: "one expired"}}})
	if len(h) != 1 || h[0].Link != "#/edge" || h[0].Level != "fail" {
		t.Fatalf("health: %+v", h)
	}

	d := &app.Database{ID: "shop--prod--main", Project: "shop", Environment: "prod", Name: "main", Kind: "postgres", Version: "16.1"}
	u := &store.DBUpdate{DB: d.ID, Current: "16.1", Available: "16.4"}
	if _, ok := updateTodo(d, u); ok {
		t.Fatal("updates are off")
	}
	d.Updates = &app.DBUpdates{Minor: app.UpdatesNotify}
	if it, ok := updateTodo(d, u); !ok || it.Level != "info" || !strings.Contains(it.Title, "16.4") {
		t.Fatalf("notify: %+v", it)
	}
	d.Updates.Minor = app.UpdatesApply
	if _, ok := updateTodo(d, u); ok {
		t.Fatal("it updates itself")
	}

	all := []todoItem{{ID: "1", Kind: "oversized", Level: "info"}, {ID: "2", Kind: "health", Level: "warn"}, {ID: "3", Kind: "waiting", Level: "warn"}, {ID: "4", Kind: "size", Level: "fail"}}
	sortTodo(all)
	got := ""
	for _, it := range all {
		got += it.ID
	}
	if got != "4321" {
		t.Fatalf("order: %s", got)
	}
}

func TestAlertTodo(t *testing.T) {
	st := &store.NotifyState{Firing: map[string]store.Alert{
		"crash_loop/shop--production--api/web":     {Detail: "web crashed 5 times"},
		"service_down/shop--production--api/web":   {Detail: "0 of 1 running"},
		"latency_high/shop--production--quiet/web": {Silenced: true},
		"secret_stale/shop--production--api/KEY":   {},
		"db_connections/shop--production--db#mine": {Detail: "90%"},
		"service_down/gone--production--x/web":     {},
	}}
	items := alertTodo(st, func(id string) (string, string, string, string, bool) {
		if !strings.HasPrefix(id, "shop--") {
			return "", "", "", "", false
		}
		link := uiAppLink(id, "diagnose")
		if strings.HasSuffix(id, "db") {
			link = "#/addons/" + id
		}
		return id[len("shop--production--"):], "shop", "production", link, true
	})
	sortTodo(items)
	if len(items) != 2 || items[0].Title != "api: crash loop, service down" || items[0].Level != "fail" || items[0].Button != "Diagnose" ||
		items[1].Title != "db: database connections" || items[1].Level != "warn" || items[1].Button != "Open" {
		t.Fatalf("%+v", items)
	}
	size := todoItem{ID: "z", Kind: "size", Level: "fail", size: &serviceSize{App: "shop--production--api"}}
	if got := dropSized(append(items, size)); len(got) != 2 || got[0].ID != "alert/shop--production--db" {
		t.Fatalf("out of memory twice: %+v", got)
	}
}

func TestTodoSource(t *testing.T) {
	s := &Server{}
	n := 0
	read := func(context.Context) ([]todoItem, error) { n++; return []todoItem{{ID: "x"}}, nil }
	for i := 0; i < 2; i++ {
		if items, ok, err := s.todoSource(t.Context(), "a", time.Minute, false, read); len(items) != 1 || !ok || err != nil {
			t.Fatal(items, ok, err)
		}
	}
	if n != 1 {
		t.Fatalf("read %d times", n)
	}
	if _, _, _ = s.todoSource(t.Context(), "a", time.Minute, true, read); n != 2 {
		t.Fatalf("refresh: read %d times", n)
	}
	if _, ok, err := s.todoSource(t.Context(), "b", time.Minute, false, func(context.Context) ([]todoItem, error) { return nil, errors.New("down") }); !ok || err == nil {
		t.Fatal(ok, err)
	}
	if _, ok, err := s.todoSource(t.Context(), "c", time.Minute, false, func(context.Context) ([]todoItem, error) { panic("boom") }); !ok || err == nil {
		t.Fatal(ok, err)
	}
}

// TestGetTodo: the handler answers with what it can read, and items of a
// project only to those who see it (its settings only to its admins).
func TestGetTodo(t *testing.T) {
	s := newSecurityServer(t)
	a := diagApp()
	a.Services[0].CPU = 100
	putSecApp(t, s, a)
	done := make(chan struct{})
	close(done)
	z := &serviceSize{App: a.ID, Service: "web", CPU: app.Resource{Reserved: 100}, Memory: app.Resource{Reserved: 256}}
	old := &serviceSize{App: a.ID, Service: "web", CPU: app.Resource{Reserved: 100}, Memory: app.Resource{Reserved: 128}}
	run := func(items ...todoItem) *todoRun { return &todoRun{started: time.Now(), done: done, items: items} }
	s.todoRuns = map[string]*todoRun{"updates": run(), "health": run(todoItem{ID: "h", Kind: "health", Level: "warn"}),
		"secrets": run(todoItem{ID: "s", Kind: "stale_secrets", Level: "warn", Project: "shop"}),
		"sizes":   run(todoItem{ID: "z", Kind: "size", Level: "warn", Project: "shop", size: z}, todoItem{ID: "changed", Kind: "size", Level: "warn", Project: "shop", size: old})}
	get := func(id identity) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/todo", nil)
		w := httptest.NewRecorder()
		s.getTodo(w, r.WithContext(context.WithValue(r.Context(), idKey{}, id)))
		var v todoView
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != 200 {
			t.Fatal(w.Code, w.Body, err)
		}
		ids := []string{}
		for _, it := range v.Items {
			ids = append(ids, it.ID)
		}
		return strings.Join(ids, " ")
	}
	if got := get(identity{Name: "root", Role: "admin", base: "admin", baseAll: true}); got != "h z s" {
		t.Errorf("admin: %q", got)
	}
	if got := get(identity{Name: "ana", Role: "viewer", base: "viewer", baseAll: true}); got != "z" {
		t.Errorf("viewer: %q", got)
	}
	if got := get(identity{Name: "eva", Role: "admin", base: "admin", baseAll: true, Projects: []string{"blog"}}); strings.Contains(got, "z") || strings.Contains(got, "s") {
		t.Errorf("another project: %q", got)
	}
}
