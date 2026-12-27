package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRateBucket(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	l := &rateLimiter{now: func() time.Time { return now }}
	for i := range 60 {
		if ok, _ := l.take("k", 60); !ok {
			t.Fatalf("request %d refused within the burst", i)
		}
	}
	ok, wait := l.take("k", 60)
	if ok || wait <= 0 || wait > time.Second {
		t.Fatalf("over the limit: ok %v, wait %v", ok, wait)
	}
	if ok, _ := l.take("other", 60); !ok {
		t.Fatal("another key shares the bucket")
	}
	now = now.Add(time.Second) // one more a second at 60 a minute
	if ok, _ := l.take("k", 60); !ok {
		t.Fatal("not refilled after a second")
	}
	if ok, _ := l.take("k", 60); ok {
		t.Fatal("refilled more than one")
	}
	now = now.Add(time.Hour) // never above the limit
	for range 60 {
		l.take("k", 60)
	}
	if ok, _ := l.take("k", 60); ok {
		t.Fatal("the bucket grew over its limit while idle")
	}
	if ok, _ := l.take("k", 0); !ok {
		t.Fatal("limit 0 (none) refused")
	}
	// Bounded memory: idle buckets go first.
	l.buckets = map[string]*rateBucket{}
	for i := range rateBucketsMax {
		l.buckets[string(rune(i))+"x"] = &rateBucket{tokens: 1, at: now.Add(-2 * time.Minute)}
	}
	l.take("new", 10)
	if len(l.buckets) != 1 {
		t.Fatalf("idle buckets kept: %d", len(l.buckets))
	}
}

func TestRateRefusals(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	l := &rateLimiter{now: func() time.Time { return now }}
	if !l.refused("token:a/1", "read") {
		t.Fatal("first refusal not audited")
	}
	if l.refused("token:a/1", "read") {
		t.Fatal("audited twice within a minute")
	}
	if !l.refused("token:a/1", "write") {
		t.Fatal("another class not audited")
	}
	now = now.Add(time.Minute)
	if !l.refused("token:a/1", "read") {
		t.Fatal("not audited after a minute")
	}
	rec := l.recentRefusals()
	if len(rec) != 2 || rec[0].Class != "read" || rec[0].Count != 3 || rec[1].Class != "write" {
		t.Fatalf("recent %+v", rec)
	}
}

func TestRateLimitsPolicy(t *testing.T) {
	p := readRateLimits(nil)
	if p["read"] != 1200 || p["write"] != 300 || p["exec"] != 300 || p["auth"] != 300 {
		t.Fatalf("defaults %v", p)
	}
	p = readRateLimits(map[string]string{"read": "0", "write": "5", "exec": "60", "auth": "x"})
	if p["read"] != 0 || p["write"] != 300 || p["exec"] != 60 || p["auth"] != 300 {
		t.Fatalf("stored %v", p)
	}
	for _, c := range []struct {
		method, path string
		ws           bool
		want         string
	}{
		{"GET", "/api/apps", false, "read"},
		{"PUT", "/api/apps/a", false, "write"},
		{"DELETE", "/api/apps/a", false, "write"},
		{"GET", "/api/apps/a/exec", false, "exec"},
		{"GET", "/api/apps/a/logs", true, "exec"},
		{"PUT", "/api/addons/d/files", false, "exec"},
		{"POST", "/api/addons/d/query", false, "exec"},
		{"GET", "/api/apps/a/metrics/custom/query", false, "read"},
		{"GET", "/api/projects/p/query", false, "read"},
	} {
		r := httptest.NewRequest(c.method, c.path, nil)
		if c.ws {
			r.Header.Set("Upgrade", "websocket")
		}
		if got := rateClass(r); got != c.want {
			t.Errorf("%s %s: %s, want %s", c.method, c.path, got, c.want)
		}
	}
	for _, c := range []struct {
		id   identity
		want string
	}{
		{identity{Name: "root", Via: "root"}, ""},
		{identity{Name: "dev", Via: "open"}, ""},
		{identity{Name: "ann", Via: "token", cred: "token:ann/x1"}, "token:ann/x1"},
		{identity{Name: "ci:p/gha", Via: "ci"}, "ci:p/gha"},
		{identity{Name: "hook:p--e--a/ci", Via: "deploy hook"}, "hook:p--e--a/ci"},
		{identity{Name: "bob", Via: "session"}, "session:bob"},
	} {
		if got := c.id.credential(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.id, got, c.want)
		}
	}
}

func TestRateLimitOpenRoute(t *testing.T) {
	s := &Server{}
	s.rates.pol, s.rates.polAt = rateLimits{"read": 1200, "write": 300, "exec": 300, "auth": 10}, time.Now().Add(time.Hour)
	s.rates.refused("ip:192.0.2.1", "auth") // already audited: no event log in this test
	h := s.open(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	call := func(ctx bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/badge/x", nil)
		r.RemoteAddr = "192.0.2.1:1234"
		if ctx {
			r = r.WithContext(withInternal(r.Context()))
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	for i := range 10 {
		if w := call(false); w.Code != 204 {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	w := call(false)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("over the limit: %d %q", w.Code, w.Header().Get("Retry-After"))
	}
	if w := call(true); w.Code != 204 {
		t.Fatalf("an in-process call limited: %d", w.Code)
	}
}
