package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/registry"
	"github.com/pipozzz/flotila/internal/store"
)

// secNomad: variables only (read, write, list by prefix).
func newSecurityServer(t *testing.T) *Server {
	t.Helper()
	var mu sync.Mutex
	vars := map[string]*api.Variable{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := r.URL.Path
		switch {
		case p == "/v1/vars":
			out := []*api.VariableMetadata{}
			for k := range vars {
				if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
					out = append(out, &api.VariableMetadata{Path: k})
				}
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasPrefix(p, "/v1/var/") && r.Method == http.MethodGet:
			v, ok := vars[strings.TrimPrefix(p, "/v1/var/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(v)
		case strings.HasPrefix(p, "/v1/var/") && r.Method == http.MethodPut:
			var v api.Variable
			json.NewDecoder(r.Body).Decode(&v)
			v.Path = strings.TrimPrefix(p, "/v1/var/")
			v.ModifyIndex = 1
			vars[v.Path] = &v
			json.NewEncoder(w).Encode(v)
		case strings.HasPrefix(p, "/v1/var/") && r.Method == http.MethodDelete:
			delete(vars, strings.TrimPrefix(p, "/v1/var/"))
			w.WriteHeader(204)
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

func (s *Server) seedInspect(image string, cfg *registry.ImageConfig) {
	s.imgInspect.mu.Lock()
	defer s.imgInspect.mu.Unlock()
	if s.imgInspect.m == nil {
		s.imgInspect.m = map[string]imageInspectEntry{}
	}
	s.imgInspect.m[image] = imageInspectEntry{cfg: cfg, until: time.Now().Add(time.Hour)}
}

func putSecApp(t *testing.T, s *Server, a *app.App) {
	t.Helper()
	b, _ := json.Marshal(a)
	if _, _, err := s.nomad.Variables().Create(&api.Variable{Path: "flotila/apps/" + a.ID, Items: api.VariableItems{"spec": string(b)}}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSecurityFacts(t *testing.T) {
	s := newSecurityServer(t)
	s.seedInspect("acme/web:1", &registry.ImageConfig{User: "1000"})
	if err := s.store.PutScanResult(&store.ScanResult{Image: "acme/web:1", Counts: map[string]int{"HIGH": 3}}); err != nil {
		t.Fatal(err)
	}
	a := &app.App{ID: "shop--prod--web", Image: "acme/web:1", Services: []app.Service{{Name: "web"}}}
	f := s.securityFacts(context.Background(), a, &store.ScanSettings{Enabled: true})
	if !f.ImageRead || f.ImageUser != "1000" || f.Scan == nil || f.Scan.High != 3 || !f.ScanEnabled {
		t.Fatalf("facts: %+v", f)
	}
	// Every service names its user: the image is not read.
	a.Image = "acme/other:2"
	a.Services[0].Container = &app.Container{User: "1000"}
	if f := s.securityFacts(context.Background(), a, nil); f.ImageRead || f.ImageError != "" || f.Scan != nil {
		t.Fatalf("no inspect needed: %+v", f)
	}
}

func TestGetSecurity(t *testing.T) {
	s := newSecurityServer(t)
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"prod", "dev"}}); err != nil {
		t.Fatal(err)
	}
	on := true
	hard := &app.App{ID: "shop--prod--api", Name: "api", Project: "shop", Environment: "prod", Image: "acme/api@sha256:" + strings.Repeat("a", 64),
		Services: []app.Service{{Name: "web", Container: &app.Container{User: "1000", ReadOnly: true, CapDrop: []string{"ALL"}, NoNewPrivileges: &on}}}}
	soft := &app.App{ID: "shop--prod--web", Name: "web", Project: "shop", Environment: "prod", Image: "acme/web:1",
		Services: []app.Service{{Name: "web", Domains: []string{"shop.example.com"}, Files: []app.File{{Path: "/etc/app.conf", Content: "password = hunter2hunter2"}}}}}
	dev := &app.App{ID: "shop--dev--web", Name: "web", Project: "shop", Environment: "dev", Image: "acme/web:1", Services: []app.Service{{Name: "web"}}}
	other := &app.App{ID: "blog--prod--web", Name: "web", Project: "blog", Environment: "prod", Image: "x:1", Services: []app.Service{{Name: "web"}}}
	for _, a := range []*app.App{hard, soft, dev, other} {
		putSecApp(t, s, a)
	}
	s.seedInspect("acme/web:1", &registry.ImageConfig{User: ""})

	r := httptest.NewRequest("GET", "/api/apps/shop--prod--web/security", nil)
	r.SetPathValue("name", soft.ID)
	w := httptest.NewRecorder()
	s.getAppSecurity(w, r)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "hunter2") {
		t.Fatalf("file content leaked: %s", w.Body)
	}
	var sec app.AppSecurity
	json.Unmarshal(w.Body.Bytes(), &sec)
	if sec.Fail != 2 || sec.Fixes != 2 || len(sec.Services) != 1 || len(sec.Services[0].Checks) != 6 {
		t.Fatalf("app: %s", w.Body)
	}
	// A printed secret fails secret_output; the dismissal clears it.
	if _, err := s.store.NoteSecretLeaks(dev.ID, "logs", []string{"API_KEY"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	rd := httptest.NewRequest("GET", "/api/apps/x/security", nil)
	rd.SetPathValue("name", dev.ID)
	w = httptest.NewRecorder()
	s.getAppSecurity(w, rd)
	var devSec app.AppSecurity
	json.Unmarshal(w.Body.Bytes(), &devSec)
	if c := findCheck(devSec.Checks, app.SecOutput); c == nil || c.Status != app.SecFail || len(devSec.SecretLeaks) != 1 || devSec.SecretLeaks[0].Key != "API_KEY" {
		t.Fatalf("leak: %s", w.Body)
	}
	w = httptest.NewRecorder()
	s.dismissSecretLeaks(w, rd)
	if w.Code != 204 {
		t.Fatalf("dismiss: %d %s", w.Code, w.Body)
	}
	if l, _ := s.store.SecretLeaks(dev.ID); len(l) != 0 {
		t.Fatalf("not dismissed: %v", l)
	}
	r.SetPathValue("name", "shop--prod--none")
	w = httptest.NewRecorder()
	s.getAppSecurity(w, r)
	if w.Code != 404 {
		t.Fatalf("missing app: %d", w.Code)
	}

	project := func(env string) map[string]any {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/projects/shop/security?environment="+env, nil)
		r.SetPathValue("project", "shop")
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, identity{Name: "v", Role: auth.Viewer, base: auth.Viewer, baseAll: true}))
		w := httptest.NewRecorder()
		s.getProjectSecurity(w, r)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return out
	}
	out := project("")
	rows := out["apps"].([]any)
	if len(rows) != 3 {
		t.Fatalf("rows: %v", out)
	}
	first, last := rows[0].(map[string]any), rows[2].(map[string]any)
	if first["app"] != soft.ID || last["app"] != hard.ID || last["score"].(float64) != 94 || last["grade"] != "A" {
		t.Fatalf("order: %v", rows)
	}
	if f := first["failing"].([]any); len(f) != 2 {
		t.Fatalf("failing: %v", first)
	}
	if out = project("dev"); len(out["apps"].([]any)) != 1 || out["environment"] != "dev" {
		t.Fatalf("dev: %v", out)
	}
}

func TestSortSecurityRows(t *testing.T) {
	rows := []securityRow{{Name: "b", Environment: "prod", Score: 50}, {Name: "a", Environment: "prod", Score: 50}, {Name: "z", Environment: "dev", Score: 10}, {Name: "c", Environment: "dev", Score: 50}}
	sortSecurityRows(rows)
	var got []string
	for _, r := range rows {
		got = append(got, r.Environment+"/"+r.Name)
	}
	if strings.Join(got, ",") != "dev/z,dev/c,prod/a,prod/b" {
		t.Fatal(got)
	}
}
