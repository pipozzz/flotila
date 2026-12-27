package main

import (
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// sessionReady asks for a grant with the reason and waits until it is
// approved; the reason goes along as X-Flotila-Reason.
func TestSessionReady(t *testing.T) {
	var mu sync.Mutex
	polls, state, reasonSeen := 0, "", ""
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/api/apps/shop--prod--web/session-access":
			reasonSeen = r.Header.Get("X-Flotila-Reason")
			json.NewEncoder(w).Encode(map[string]any{"require_approval": true, "environment": "prod"})
		case r.URL.Path == "/api/access" && r.Method == "POST":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if b["kind"] != "session" || b["target"] != "shop--prod--web" || b["reason"] != "INC-9" || b["minutes"] != float64(30) {
				t.Errorf("request %v", b)
			}
			state = "pending"
			w.WriteHeader(201)
			json.NewEncoder(w).Encode(map[string]any{"id": "ac-1", "state": state})
		case r.URL.Path == "/api/access":
			polls++
			if polls == 2 {
				state = "approved"
			}
			json.NewEncoder(w).Encode(map[string]any{"requests": []map[string]any{{"id": "ac-1", "kind": "session", "state": state, "decided_by": "eve"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c := &client{base: ts.URL, token: "tok", http: ts.Client()}
	accessPoll = 0
	t.Setenv(reasonEnv, "")
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	sf := addSessionFlags(fs)
	fs.Parse([]string{"-reason", "INC-9", "-minutes", "30"})
	if err := c.sessionReady("apps", "shop--prod--web", sf); err != nil {
		t.Fatal(err)
	}
	if polls != 2 || reasonSeen != "INC-9" {
		t.Fatalf("polls %d, reason %q", polls, reasonSeen)
	}
	// Without a reason: refused before asking.
	t.Setenv(reasonEnv, "")
	fs = flag.NewFlagSet("x", flag.ContinueOnError)
	sf = addSessionFlags(fs)
	if err := c.sessionReady("apps", "shop--prod--web", sf); err == nil || !strings.Contains(err.Error(), "-reason") {
		t.Fatalf("no reason: %v", err)
	}
	// An older control plane without the route: nothing to check.
	if err := c.sessionReady("addons", "old", sf); err != nil {
		t.Fatal(err)
	}
}
