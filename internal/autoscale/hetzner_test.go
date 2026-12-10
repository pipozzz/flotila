package autoscale

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHetzner(t *testing.T) {
	var created []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/servers":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			created = append(created, b)
			if b["server_type"] == "cpx22" {
				w.WriteHeader(412)
				w.Write([]byte(`{"error":{"code":"resource_unavailable","message":"sold out"}}`))
				return
			}
			w.Write([]byte(`{"server":{"id":42,"name":"web-abc","status":"initializing","server_type":{"name":"cpx32"},"created":"2026-12-10T10:00:00Z"}}`))
		case r.Method == "GET" && r.URL.Path == "/servers":
			if r.URL.Query().Get("label_selector") != "flotila-group=web" {
				t.Errorf("selector %s", r.URL.RawQuery)
			}
			if r.URL.Query().Get("page") == "1" {
				w.Write([]byte(`{"servers":[{"id":1,"name":"web-a"}],"meta":{"pagination":{"next_page":2}}}`))
			} else {
				w.Write([]byte(`{"servers":[{"id":2,"name":"web-b"}],"meta":{"pagination":{"next_page":null}}}`))
			}
		case r.Method == "DELETE":
			w.WriteHeader(404)
			w.Write([]byte(`{"error":{"code":"not_found","message":"gone"}}`))
		}
	}))
	defer srv.Close()
	old := HetznerEndpoint
	HetznerEndpoint = srv.URL
	defer func() { HetznerEndpoint = old }()

	h := &Hetzner{Token: "tok"}
	ctx := context.Background()
	s, err := h.Create(ctx, "web", "web-abc", "#!/bin/sh", Template{ServerTypes: []string{"cpx22", "cpx32"}, Location: "nbg1", Image: "ubuntu-24.04", Network: "7", Firewalls: []string{"9"}})
	if err != nil || s.ID != "42" || s.Type != "cpx32" || len(created) != 2 {
		t.Fatalf("create: %+v %v %d", s, err, len(created))
	}
	b := created[1]
	if b["labels"].(map[string]any)[GroupLabel] != "web" || b["networks"].([]any)[0].(float64) != 7 || b["user_data"] != "#!/bin/sh" {
		t.Fatalf("body %v", b)
	}
	if _, err := h.Create(ctx, "web", "x", "", Template{ServerTypes: []string{"a"}, Network: "net"}); err == nil || !strings.Contains(err.Error(), "network") {
		t.Fatal("network must be an ID")
	}
	list, err := h.List(ctx, "web")
	if err != nil || len(list) != 2 || list[1].Name != "web-b" {
		t.Fatalf("list %v %v", list, err)
	}
	if err := h.Delete(ctx, "1"); err != nil {
		t.Fatal("delete of a gone server:", err)
	}
	if _, err := (&Hetzner{Token: "bad"}).List(ctx, "web"); err == nil {
		t.Fatal("bad token")
	}
}
