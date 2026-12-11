package crowdsec

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A fake LAPI: machine login, alerts with decisions, ban, delete.
func fakeLAPI(t *testing.T) (*httptest.Server, *int) {
	logins := 0
	decisions := map[int64]map[string]any{1: {"id": 1, "type": "ban", "scope": "Ip", "value": "203.0.113.5", "origin": "crowdsec", "scenario": "crowdsecurity/http-probing", "duration": "3h59m"}}
	next := int64(2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/watchers/login" {
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			if b["machine_id"] != Machine || b["password"] != "pw" {
				w.WriteHeader(401)
				w.Write([]byte(`{"message":"incorrect Username or Password"}`))
				return
			}
			logins++
			json.NewEncoder(w).Encode(map[string]any{"token": "tok", "expire": time.Now().Add(time.Hour)})
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/alerts":
			if r.URL.Query().Get("include_capi") != "false" {
				t.Errorf("alerts without include_capi=false: %s", r.URL.RawQuery)
			}
			var ds []any
			for _, d := range decisions {
				ds = append(ds, d)
			}
			ds = append(ds, map[string]any{"id": 99, "type": "ban", "value": "198.51.100.1", "duration": "-5m"}) // expired
			json.NewEncoder(w).Encode([]any{map[string]any{"id": 7, "scenario": "crowdsecurity/http-probing", "events_count": 11, "machine_id": "flotila",
				"created_at": "2026-12-11T10:00:00Z", "source": map[string]any{"value": "203.0.113.5", "cn": "NL"}, "decisions": ds}})
		case r.Method == "POST" && r.URL.Path == "/v1/alerts":
			var alerts []map[string]any
			json.NewDecoder(r.Body).Decode(&alerts)
			d := alerts[0]["decisions"].([]any)[0].(map[string]any)
			d["id"] = next
			decisions[next] = d
			next++
			w.Write([]byte(`["8"]`))
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/v1/decisions/"):
			for id := range decisions {
				if "/v1/decisions/"+itoa(id) == r.URL.Path {
					delete(decisions, id)
					w.Write([]byte(`{"nbDeleted":"1"}`))
					return
				}
			}
			w.Write([]byte(`{"nbDeleted":"0"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	return srv, &logins
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestClient(t *testing.T) {
	srv, logins := fakeLAPI(t)
	defer srv.Close()
	ctx := context.Background()
	if _, err := (&Client{URL: srv.URL, Password: "wrong"}).Decisions(ctx); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("wrong password: %v", err)
	}
	c := &Client{URL: srv.URL, Password: "pw"}
	ds, err := c.Decisions(ctx)
	if err != nil || len(ds) != 1 || ds[0].Value != "203.0.113.5" || ds[0].Country != "NL" || ds[0].Events != 11 || ds[0].Until.Before(time.Now().Add(3*time.Hour)) {
		t.Fatalf("decisions %+v %v", ds, err)
	}
	if err := c.Ban(ctx, "Range", "198.51.100.0/24", 2*time.Hour, "blocked by admin"); err != nil {
		t.Fatal(err)
	}
	ds, _ = c.Decisions(ctx)
	if len(ds) != 2 || ds[0].Value != "198.51.100.0/24" || ds[0].Scope != "Range" || ds[0].Origin != "flotila" {
		t.Fatalf("after ban %+v", ds)
	}
	if ok, err := c.Delete(ctx, 1); !ok || err != nil {
		t.Fatalf("delete: %v %v", ok, err)
	}
	if ok, err := c.Delete(ctx, 1); ok || err != nil {
		t.Fatalf("delete again: %v %v", ok, err)
	}
	if as, err := c.Alerts(ctx, 24*time.Hour, 10); err != nil || len(as) != 1 || as[0].Scenario != "crowdsecurity/http-probing" || as[0].Source != "203.0.113.5" {
		t.Fatalf("alerts %+v %v", as, err)
	}
	if *logins != 1 {
		t.Fatalf("logged in %d times, want 1 (token cached)", *logins)
	}
}
