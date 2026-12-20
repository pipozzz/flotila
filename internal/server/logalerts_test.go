package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// fakeLogStore answers stats queries with n and others with sample lines,
// and keeps the queries.
func fakeLogStore(t *testing.T, n int) (*[]string, func()) {
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		q := r.Form.Get("query")
		mu.Lock()
		queries = append(queries, q)
		mu.Unlock()
		if strings.Contains(q, "| stats count() n") {
			fmt.Fprintf(w, `{"n":"%d"}`+"\n", n)
			return
		}
		fmt.Fprintln(w, `{"_time":"2026-12-20T10:00:00Z","_msg":"payment declined: card_expired","app":"shop--production--api","group":"api"}`)
	}))
	old := LogsAddr
	LogsAddr = strings.TrimPrefix(srv.URL, "http://")
	return &queries, func() { LogsAddr = old; srv.Close() }
}

func TestLogMatchRules(t *testing.T) {
	r := &store.AlertRule{Name: "pay", Kind: "log_match", Threshold: 5, Project: "shop", Environment: "production", App: "api",
		Log: &store.LogMatch{Text: "payment declined", Level: "error", Service: "api", Window: 600}}
	if err := validLogMatch(r); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []*store.AlertRule{
		{Kind: "log_match"},
		{Kind: "log_match", Log: &store.LogMatch{}},
		{Kind: "log_match", Log: &store.LogMatch{Text: "x", Window: 10}},
		{Kind: "log_match", Project: "shop", Log: &store.LogMatch{Text: "x", Service: "web"}},
		{Kind: "log_match", Log: &store.LogMatch{Level: "debug"}},
	} {
		if err := validLogMatch(bad); err == nil {
			t.Errorf("accepted %+v", bad.Log)
		}
	}

	queries, done := fakeLogStore(t, 7)
	defer done()
	other := &store.AlertRule{Name: "other", Kind: "log_match", Threshold: 1, Log: &store.LogMatch{Level: "error", Window: 300}}
	off := &store.AlertRule{Name: "off", Kind: "log_match", Disabled: true, Log: &store.LogMatch{Level: "error", Window: 300}}
	s := &Server{}
	obs, unknown := s.logObservations([]*store.AlertRule{r, other, off}, time.Now())
	if len(unknown) != 0 || len(obs) != 2 {
		t.Fatalf("obs %v unknown %v", obs, unknown)
	}
	q := (*queries)[0]
	for _, want := range []string{`namespace:="default"`, `project:="shop"`, `environment:="production"`, `app:="api"`, `group:="api"`, `i("payment declined")`, `level:in("error")`, `_time:600s | stats count() n`} {
		if !strings.Contains(q, want) {
			t.Errorf("query misses %s: %s", want, q)
		}
	}
	// Each rule sees only its own observation.
	cs := conditions([]*store.AlertRule{r, other}, obs)
	if len(cs) != 2 || cs[0].Key != "log_match/pay#pay" || cs[1].Key != "log_match/other#other" {
		t.Fatalf("conditions %+v", cs)
	}
	if d := cs[0].Detail; !strings.Contains(d, `7 log lines containing "payment declined" at level error or worse of shop/api service api in the last 10m0s (threshold 5)`) ||
		!strings.Contains(d, "shop--production--api/api: payment declined: card_expired") {
		t.Fatalf("detail %q", d)
	}

	// Under the threshold: nothing observed.
	_, done2 := fakeLogStore(t, 4)
	defer done2()
	if obs, _ := s.logObservations([]*store.AlertRule{r}, time.Now()); len(obs) != 0 {
		t.Fatalf("under the threshold: %v", obs)
	}
	// The store down: unknown, so a firing alert stays.
	LogsAddr = "127.0.0.1:1"
	if _, unknown := s.logObservations([]*store.AlertRule{r}, time.Now()); len(unknown) != 1 || unknown[0] != "log_match/pay" {
		t.Fatalf("unknown %v", unknown)
	}
	if bs := builtinRules(); len(bs) != len(alertKinds)-len(customKinds) {
		t.Fatalf("a built-in log_match or metric rule: %d", len(bs))
	}
}
