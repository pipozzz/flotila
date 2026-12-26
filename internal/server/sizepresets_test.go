package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// sizeNomad serves variables (read, list, write, delete) from vars.
func sizeNomad(t *testing.T, vars map[string]api.VariableItems) *Server {
	t.Helper()
	var mu sync.Mutex
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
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
			switch r.Method {
			case "PUT":
				var v api.Variable
				b, _ := io.ReadAll(r.Body)
				json.Unmarshal(b, &v)
				vars[p] = v.Items
				json.NewEncoder(w).Encode(v)
			case "DELETE":
				delete(vars, p)
			default:
				items, ok := vars[p]
				if !ok {
					http.NotFound(w, r)
					return
				}
				json.NewEncoder(w).Encode(api.Variable{Path: p, Items: items, ModifyIndex: 1})
			}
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

func sizeCall(t *testing.T, h http.HandlerFunc, method, target string, id identity, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), idKey{}, id))
	w := httptest.NewRecorder()
	h(w, r)
	var m map[string]any
	json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func TestSizePresetsAPI(t *testing.T) {
	vars := map[string]api.VariableItems{
		"flotila/pricing":       {"pricing": `{"currency":"EUR","cpu_ghz_month":10,"memory_gb_month":4}`},
		"flotila/projects/shop": {"project": mustJSON(app.Project{Name: "shop", Environments: []string{"prod"}, Quota: &app.Quota{CPU: 1000, MemoryMB: 2048}})},
	}
	s := sizeNomad(t, vars)
	admin := identity{Name: "root", Role: auth.Admin, base: auth.Admin, baseAll: true}
	viewer := identity{Name: "ann", Role: auth.Viewer, base: auth.Viewer, baseIn: []string{"shop"}, Projects: []string{"shop"}}

	code, m := sizeCall(t, s.getSizePresets, "GET", "/api/size-presets", viewer, "")
	ps, _ := m["presets"].([]any)
	if code != 200 || len(ps) != 5 || m["defaults"] != true || m["record"] != nil || m["currency"] != "EUR" {
		t.Fatalf("viewer: %d %v", code, m)
	}
	// m: 0.5 GHz × 10 + 0.5 GB × 4 = 7.
	if mm := ps[2].(map[string]any); mm["name"] != "m" || mm["monthly"] != 7.0 {
		t.Fatalf("m: %v", mm)
	}
	if code, _ := sizeCall(t, s.getSizePresets, "GET", "/api/size-presets?project=other", viewer, ""); code != 404 {
		t.Fatalf("another project: %d", code)
	}

	// An admin limited to projects neither sees the record nor writes it.
	limited := identity{Name: "pat", Role: auth.Admin, base: auth.Admin, baseIn: []string{"shop"}, Projects: []string{"shop"}}
	if _, m := sizeCall(t, s.getSizePresets, "GET", "/api/size-presets?project=shop", limited, ""); m["record"] != nil {
		t.Fatalf("limited admin got the record: %v", m)
	}
	if code, _ := sizeCall(t, s.putSizePresets, "PUT", "/api/size-presets", limited, `{"presets":[{"name":"s","cpu":200,"memory_mb":256}]}`); code != 403 {
		t.Fatalf("limited admin put: %d", code)
	}
	if code, _ := sizeCall(t, s.deleteSizePresets, "DELETE", "/api/size-presets", limited, ""); code != 403 {
		t.Fatalf("limited admin delete: %d", code)
	}
	code, m = sizeCall(t, s.putSizePresets, "PUT", "/api/size-presets", admin, `{"presets":[{"name":"x","cpu":1,"memory_mb":1}]}`)
	if code != 422 {
		t.Fatalf("invalid: %d %v", code, m)
	}
	code, m = sizeCall(t, s.putSizePresets, "PUT", "/api/size-presets", admin,
		`{"presets":[{"name":"small","cpu":250,"memory_mb":512},{"name":"Big","cpu":1000,"memory_mb":1024}],"projects":{"shop":{"allow":["small"]}}}`)
	if code != 200 {
		t.Fatalf("put: %d %v", code, m)
	}
	code, m = sizeCall(t, s.getSizePresets, "GET", "/api/size-presets?project=shop", viewer, "")
	ps, _ = m["presets"].([]any)
	if code != 200 || len(ps) != 1 || m["defaults"] != false {
		t.Fatalf("shop: %d %v", code, m)
	}
	// Quota 1000 MHz / 2048 MB, nothing used: 4 of small (250 MHz).
	if p := ps[0].(map[string]any); p["name"] != "small" || p["fits"] != 4.0 {
		t.Fatalf("small: %v", p)
	}
	code, m = sizeCall(t, s.getSizePresets, "GET", "/api/size-presets", admin, "")
	rec, _ := m["record"].(map[string]any)
	if code != 200 || rec == nil || rec["updated_by"] != "root" || len(m["presets"].([]any)) != 2 {
		t.Fatalf("admin: %d %v", code, m)
	}

	// A sizes policy checks with the project's presets.
	ps2 := s.withSizeDefs([]app.Policy{{Name: "p", Sizes: []string{"small"}}, {Name: "q", NoLatest: true}}, "shop")
	if len(ps2[0].SizeDefs) != 1 || ps2[1].SizeDefs != nil {
		t.Fatalf("defs: %+v", ps2)
	}
	if got := ps2[0].CheckDB(&app.Database{CPU: 250, MemoryMB: 512}); len(got) != 0 {
		t.Fatalf("small db: %v", got)
	}

	// A deleted project's overrides go: a new project of the name starts over.
	if err := s.store.DropProjectSizes("shop"); err != nil {
		t.Fatal(err)
	}
	if p, err := s.store.GetSizePresets(); err != nil || p == nil || len(p.Projects) != 0 || len(p.Presets) != 2 {
		t.Fatalf("after drop: %+v %v", p, err)
	}
	if err := s.store.DropProjectSizes("nope"); err != nil {
		t.Fatal(err)
	}

	if code, _ := sizeCall(t, s.deleteSizePresets, "DELETE", "/api/size-presets", admin, ""); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if _, m = sizeCall(t, s.getSizePresets, "GET", "/api/size-presets", viewer, ""); m["defaults"] != true {
		t.Fatalf("after delete: %v", m)
	}
}
