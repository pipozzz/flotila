package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/netiso"
	"github.com/pipozzz/flotila/internal/store"
)

// fakeNetisoNomad serves jobs, allocations, nodes and variables.
func fakeNetisoNomad(t *testing.T) (*api.Client, func()) {
	var mu sync.Mutex
	vars := map[string]*api.Variable{}
	var idx uint64
	jobs := []*api.JobListStub{
		{ID: "shop--prod--web", Name: "shop--prod--web", Namespace: "default", Meta: map[string]string{"flotila": "app", "flotila.project": "shop"}},
		{ID: "shop--prod--pg", Name: "shop--prod--pg", Namespace: "default", Meta: map[string]string{"flotila": "db", "flotila.project": "shop"}},
		{ID: "blog--prod--web", Name: "blog--prod--web", Namespace: "default", Meta: map[string]string{"flotila": "app", "flotila.project": "blog"}},
		{ID: "flotila", Name: "flotila", Namespace: "default"},
		{ID: "grafana", Name: "grafana", Namespace: "monitoring"},
	}
	alloc := func(id, ns, job, node, ip string, port int) *api.AllocationListStub {
		return &api.AllocationListStub{ID: id, Namespace: ns, JobID: job, NodeID: node, ClientStatus: "running", DesiredStatus: "run",
			AllocatedResources: &api.AllocatedResources{Shared: api.AllocatedSharedResources{Ports: []api.PortMapping{{Label: "p", Value: port, HostIP: ip}}}}}
	}
	allocs := []*api.AllocationListStub{
		alloc("11111111-1111-1111-1111-111111111111", "default", "shop--prod--web", "n1", "10.0.0.1", 23001),
		alloc("22222222-2222-2222-2222-222222222222", "default", "shop--prod--pg", "n2", "10.0.0.2", 25432),
		alloc("33333333-3333-3333-3333-333333333333", "default", "blog--prod--web", "n1", "10.0.0.1", 23002),
		alloc("44444444-4444-4444-4444-444444444444", "default", "flotila", "n2", "10.0.0.2", 24000),
		alloc("55555555-5555-5555-5555-555555555555", "monitoring", "grafana", "n2", "10.0.0.2", 3000),
	}
	nodes := []*api.NodeListStub{{ID: "n1", Name: "node-1", Address: "10.0.0.1", Status: "ready"}, {ID: "n2", Name: "node-2", Address: "10.0.0.2", Status: "ready"}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/v1/jobs":
			json.NewEncoder(w).Encode(jobs)
		case r.URL.Path == "/v1/allocations":
			json.NewEncoder(w).Encode(allocs)
		case r.URL.Path == "/v1/nodes":
			json.NewEncoder(w).Encode(nodes)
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
				// Check-and-set like Nomad: a PUT of the settings also starts
				// a run in the background, which writes the same rules.
				cur := vars[path]
				if cur == nil {
					cur = &api.Variable{Path: path}
				}
				if cas := r.URL.Query().Get("cas"); cas != "" && cas != strconv.FormatUint(cur.ModifyIndex, 10) {
					w.WriteHeader(http.StatusConflict)
					json.NewEncoder(w).Encode(cur)
					return
				}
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
	return c, ts.Close
}

func netisoCall(t *testing.T, s *Server, method, body string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(method, "/api/cluster/network-isolation", strings.NewReader(body))
	r = withAuditNote(r)
	w := httptest.NewRecorder()
	if method == "GET" {
		s.getNetiso(w, r)
	} else {
		s.putNetiso(w, r)
	}
	var m map[string]any
	json.NewDecoder(w.Body).Decode(&m)
	return w.Code, m
}

func TestNetworkIsolation(t *testing.T) {
	nc, done := fakeNetisoNomad(t)
	defer done()
	s := &Server{nomad: nc, store: store.New(nc)}
	if err := s.store.PutSchema(&store.Schema{Version: SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"shop", "blog"} {
		if err := s.store.PutProject(&app.Project{Name: p, Environments: []string{"prod"}}); err != nil {
			t.Fatal(err)
		}
	}
	// An old link from blog to shop's database.
	if err := s.store.Put(&app.App{ID: "blog--prod--web", Project: "blog", Environment: "prod", Name: "web", Image: "nginx",
		Databases: []app.DBLink{{DB: "shop--prod--pg"}}}); err != nil {
		t.Fatal(err)
	}

	// The dry run with isolation off.
	code, m := netisoCall(t, s, "GET", "")
	if code != 200 || m["mode"] != "off" {
		t.Fatalf("get: %d %v", code, m)
	}
	ps := m["projects"].([]any)
	if len(ps) != 2 {
		t.Fatalf("projects %v", ps)
	}
	shop := ps[1].(map[string]any)
	if shop["project"] != "shop" || shop["endpoints"].(float64) != 2 || shop["allocations"].(float64) != 2 ||
		len(shop["cross_links"].([]any)) != 1 || !strings.Contains(shop["cross_links"].([]any)[0].(string), "blog/prod/web -> shop--prod--pg") {
		t.Errorf("shop %v", shop)
	}
	if u := m["unknown_jobs"].([]any); len(u) != 1 || u[0] != "monitoring/grafana" {
		t.Errorf("unknown %v", u)
	}
	// No agents: the nodes say why (a warning only once it is on).
	for _, n := range m["nodes"].([]any) {
		if !strings.Contains(n.(map[string]any)["problem"].(string), "no node agent") {
			t.Errorf("node %v", n)
		}
	}
	if ws := m["warnings"].([]any); len(ws) != 2 {
		t.Errorf("warnings %v", ws)
	}
	// The loop writes nothing while it was never on.
	s.netisoOnce(context.Background(), time.Now().UTC())
	if r, _ := s.store.GetNetisoRules(); r != nil {
		t.Fatalf("rules written while off: %+v", r)
	}

	// Refusals.
	for _, bad := range []string{`{"mode":"on"}`, `{"trusted_jobs":["nope"]}`, `{"trusted_jobs":["default/shop--prod--web"]}`,
		`{"trusted_jobs":["monitoring/*"]}`, `{"trusted_jobs":["a b/c"]}`} {
		if code, m := netisoCall(t, s, "PUT", bad); code != 422 {
			t.Errorf("%s: %d %v", bad, code, m)
		}
	}
	if code, _ := netisoCall(t, s, "PUT", `{"mode":`); code != 400 {
		t.Errorf("bad JSON: %d", code)
	}

	// Trusting grafana makes it platform.
	code, m = netisoCall(t, s, "PUT", `{"mode":"audit","trusted_jobs":["monitoring/grafana"," monitoring/grafana"]}`)
	if code != 200 || m["mode"] != "audit" || len(m["trusted_jobs"].([]any)) != 1 || len(m["unknown_jobs"].([]any)) != 0 {
		t.Fatalf("put: %d %v", code, m)
	}
	s.netisoOnce(context.Background(), time.Now().UTC())
	r, err := s.store.GetNetisoRules()
	if err != nil || r == nil || r.Mode != "audit" || r.Endpoints != 3 || r.Groups != 2 {
		t.Fatalf("rules %+v %v", r, err)
	}
	text, err := netiso.Unpack(r.Rules)
	if err != nil || netiso.Hash(text) != r.Hash || netiso.Validate(text) != nil {
		t.Fatalf("document: %v", err)
	}
	if !strings.Contains(text, "job monitoring/grafana platform\n") || !strings.Contains(text, "-A "+netiso.Chain("p:shop")+" -j RETURN") {
		t.Errorf("document:\n%s", text)
	}
	// Unchanged: not written again.
	s.netisoOnce(context.Background(), time.Now().UTC())
	if r2, _ := s.store.GetNetisoRules(); r2.Index != r.Index {
		t.Error("rewritten without a change")
	}

	// An agent's report: in sync, its counters by project.
	if err := s.store.PutVar("default", "flotila/cluster/netiso/nodes/n1", map[string]string{"state": "applied", "mode": "audit",
		"hash": r.Hash, "containers": "3", "unknown": "0", "blocked": netiso.Chain("p:shop") + " 7," + netiso.Chain("p:gone") + " 2", "agent": "3",
		"time": time.Now().UTC().Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	_, m = netisoCall(t, s, "GET", "")
	n1 := m["nodes"].([]any)[0].(map[string]any)
	if n1["name"] != "node-1" || n1["in_sync"] != true || n1["problem"] != nil || n1["blocked"].(map[string]any)["shop"].(float64) != 7 {
		t.Errorf("node-1 %v", n1)
	}
	if b := m["projects"].([]any)[1].(map[string]any)["blocked"].(float64); b != 7 {
		t.Errorf("shop blocked %v", b)
	}
	if n2 := m["nodes"].([]any)[1].(map[string]any); n2["problem"] == nil {
		t.Errorf("node-2 without an agent has no problem: %v", n2)
	}

	// Off: the agents are told once.
	if code, _ := netisoCall(t, s, "PUT", `{"mode":"off"}`); code != 200 {
		t.Fatal(code)
	}
	s.netisoOnce(context.Background(), time.Now().UTC())
	if r, _ := s.store.GetNetisoRules(); r == nil || r.Mode != "off" || r.Rules != "" {
		t.Fatalf("off: %+v", r)
	}
}

func TestNormalizeTrusted(t *testing.T) {
	got, err := normalizeTrusted([]string{" ops/b", "ops/a*", "", "ops/b"})
	if err != nil || strings.Join(got, ",") != "ops/a*,ops/b" {
		t.Fatalf("%v %v", got, err)
	}
	many := make([]string, netisoMaxTrusted+1)
	for i := range many {
		many[i] = "ops/j" + string(rune('a'+i))
	}
	if _, err := normalizeTrusted(many); err == nil {
		t.Error("too many accepted")
	}
}
