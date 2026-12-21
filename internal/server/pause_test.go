package server

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestAppPauseEvents(t *testing.T) {
	t0 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	a := &app.App{ID: "p--prod--web", Project: "p", Paused: &app.Pause{At: t0, By: "ann"}}
	evs := appPauseEvents(a, t0.Add(-time.Minute))
	if len(evs) != 1 || evs[0].Event != "app_paused" || !strings.Contains(evs[0].Detail, "by ann") {
		t.Fatalf("%+v", evs)
	}
	key := evs[0].Key
	// Resumed before the loop saw either: both, the pause with the same key.
	a.Paused, a.Resumed = nil, &app.Pause{At: t0.Add(time.Minute), By: "bob", PausedAt: t0}
	evs = appPauseEvents(a, t0.Add(-time.Minute))
	if len(evs) != 2 || evs[0].Key != key || evs[1].Event != "app_resumed" || !strings.Contains(evs[1].Detail, "by bob") {
		t.Fatalf("%+v", evs)
	}
	if evs = appPauseEvents(a, t0.Add(2*time.Minute)); len(evs) != 0 {
		t.Fatalf("old: %+v", evs)
	}
}

func TestDesiredCountPaused(t *testing.T) {
	a := &app.App{Services: []app.Service{{Name: "web", Count: 3}}}
	if n := desiredCount(a, &a.Services[0], nil); n != 3 {
		t.Fatal(n)
	}
	a.Paused = &app.Pause{At: time.Now()}
	if n := desiredCount(a, &a.Services[0], nil); n != 0 {
		t.Fatal(n)
	}
}

func TestPausedPage(t *testing.T) {
	a := &app.App{Services: []app.Service{{Name: "web", Port: 80, Domains: []string{"shop.example.com"}}}}
	w := httptest.NewRecorder()
	pausedPage(w, a, "web", "shop.example.com")
	if w.Code != 503 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "shop.example.com is paused") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	a.Services[0].Maintenance = &app.Maintenance{Message: "Back <soon>"}
	w = httptest.NewRecorder()
	pausedPage(w, a, "web", "shop.example.com")
	if !strings.Contains(w.Body.String(), "Back &lt;soon&gt;") {
		t.Fatal(w.Body.String())
	}
	if d := pausedDomains(&app.Service{Port: 0, Domains: []string{"x"}}); d != nil {
		t.Fatal(d)
	}
	if d := pausedDomains(&a.Services[0]); len(d) != 1 {
		t.Fatal(d)
	}
}
