package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

func TestFeaturesFor(t *testing.T) {
	f := featureFacts{Logs: true, Autoscaling: true,
		Protected: map[string]bool{"shop": true, "blog": false},
		Access:    map[string]bool{"shop": false, "blog": true}}
	admin := identity{Name: "a", Role: auth.Admin, base: auth.Admin, baseAll: true}
	if got := featuresFor(admin, f); got != (sysFeatures{Logs: true, Autoscaling: true, Approvals: true, Access: true}) {
		t.Errorf("admin: %+v", got)
	}
	// A viewer limited to blog: no autoscaling (admins only), approvals
	// only from projects it sees.
	blog := identity{Name: "v", Role: auth.Viewer, Projects: []string{"blog"}, base: auth.Viewer, baseIn: []string{"blog"}}
	if got := featuresFor(blog, f); got != (sysFeatures{Logs: true, Access: true}) {
		t.Errorf("blog viewer: %+v", got)
	}
	shop := identity{Name: "s", Role: auth.Deployer, Projects: []string{"shop"}, base: auth.Deployer, baseIn: []string{"shop"}}
	if got := featuresFor(shop, f); got != (sysFeatures{Logs: true, Approvals: true}) {
		t.Errorf("shop deployer: %+v", got)
	}
	// A binding in a project (an account limited to no project otherwise).
	bound := identity{Name: "b", Role: auth.Viewer, Projects: []string{"shop"}, base: auth.Viewer, ProjectRoles: map[string]auth.Role{"shop": auth.Deployer}}
	if got := featuresFor(bound, f); !got.Approvals || got.Access {
		t.Errorf("bound: %+v", got)
	}
	// Projects that could not be read: shown rather than hidden.
	if got := featuresFor(blog, featureFacts{Unknown: true}); !got.Approvals || !got.Access || got.Logs {
		t.Errorf("unknown: %+v", got)
	}
}

// fakeFeatureNomad answers what featureFacts reads: variables (list, get,
// put) and the services of flotila-system.
func fakeFeatureNomad(t *testing.T, services map[string]bool, down *atomic.Bool) (*api.Client, *atomic.Int32, func()) {
	var mu sync.Mutex
	var reads atomic.Int32
	vars := map[string]*api.Variable{}
	var idx uint64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if down.Load() {
			http.Error(w, "no leader", 500)
			return
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/service/"):
			reads.Add(1)
			var regs []*api.ServiceRegistration
			if name := strings.TrimPrefix(r.URL.Path, "/v1/service/"); services[name] {
				regs = append(regs, &api.ServiceRegistration{ServiceName: name, Address: "10.0.0.1", Port: 9428})
			}
			json.NewEncoder(w).Encode(regs)
		case r.URL.Path == "/v1/vars":
			metas := []*api.VariableMetadata{}
			for p, v := range vars {
				if strings.HasPrefix(p, r.URL.Query().Get("prefix")) {
					metas = append(metas, &api.VariableMetadata{Path: p, ModifyIndex: v.ModifyIndex})
				}
			}
			json.NewEncoder(w).Encode(metas)
		case strings.HasPrefix(r.URL.Path, "/v1/var/"):
			path := strings.TrimPrefix(r.URL.Path, "/v1/var/")
			switch r.Method {
			case "GET":
				v, ok := vars[path]
				if !ok {
					http.NotFound(w, r)
					return
				}
				json.NewEncoder(w).Encode(v)
			case "PUT":
				var v api.Variable
				json.NewDecoder(r.Body).Decode(&v)
				idx++
				v.Path, v.ModifyIndex, v.CreateIndex = path, idx, idx
				vars[path] = &v
				json.NewEncoder(w).Encode(v)
			case "DELETE":
				delete(vars, path)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c, &reads, ts.Close
}

func TestFeatureFacts(t *testing.T) {
	var down atomic.Bool
	nc, reads, done := fakeFeatureNomad(t, map[string]bool{LogsService: true}, &down)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	// A fresh cluster: central logs run, nothing else is set up.
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"}}); err != nil {
		t.Fatal(err)
	}
	f := s.featureFacts()
	if !f.Logs || f.Traces || f.Autoscaling || f.Builds || f.Unknown || f.Protected["shop"] || f.Access["shop"] {
		t.Fatalf("fresh: %+v", f)
	}
	// Cached: a second read asks Nomad nothing.
	n := reads.Load()
	s.featureFacts()
	if reads.Load() != n {
		t.Error("not cached")
	}
	// Set up: a protected environment, an access policy, a cloud account.
	if err := s.store.PutProject(&app.Project{Name: "shop", Environments: []string{"production"},
		Protected: []app.ProtectedEnv{{Environment: "production"}}, Access: &app.AccessPolicy{MaxHours: 8}}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.PutCloud(&store.CloudAccount{Name: "hetzner", Provider: "hetzner", Token: "secret"}); err != nil {
		t.Fatal(err)
	}
	// install.sh asked for the build registry on a private address.
	if _, _, err := nc.Variables().Create(&api.Variable{Path: managedRegistryPath, Items: api.VariableItems{"registry": `{"address":"10.250.0.1:5000","install":true}`}}, nil); err != nil {
		t.Fatal(err)
	}
	s.feats.at = time.Time{}
	f = s.featureFacts()
	if !f.Autoscaling || !f.Builds || !f.Protected["shop"] || !f.Access["shop"] {
		t.Fatalf("set up: %+v", f)
	}
	// Nomad not answering: everything counts as set up (pages shown).
	down.Store(true)
	s.feats.at = time.Time{}
	f = s.featureFacts()
	if !f.Logs || !f.Traces || !f.Autoscaling || !f.Builds || !f.Unknown {
		t.Fatalf("down: %+v", f)
	}
	// FLOTILA_TRACES set: tracing counts as running without the service.
	down.Store(false)
	TracesAddr = "127.0.0.1:10428"
	defer func() { TracesAddr = "" }()
	s.feats.at = time.Time{}
	if f = s.featureFacts(); !f.Traces {
		t.Fatalf("traces addr: %+v", f)
	}
}

// The features are always present, as plain booleans (nothing of a cloud
// account or project leaves but the fact that it exists).
func TestSystemFeaturesJSON(t *testing.T) {
	b, err := json.Marshal(systemView{Features: sysFeatures{Logs: true}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"features":{"logs":true,"traces":false,"autoscaling":false,"approvals":false,"access":false,"builds":false}`) {
		t.Errorf("json: %s", b)
	}
}
