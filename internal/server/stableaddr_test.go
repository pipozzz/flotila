package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// stableNomad is a Nomad with variables, volumes and nodes.
type stableNomad struct {
	vars    map[string]*api.Variable
	volumes map[string]string // name -> node ID
	dns     map[string]bool   // node ID -> resolves Consul names
}

func newStable(t *testing.T) (*Server, *stableNomad) {
	n := &stableNomad{vars: map[string]*api.Variable{}, volumes: map[string]string{}, dns: map[string]bool{"a": true, "b": true, "c": true}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		docker := map[string]*api.DriverInfo{"docker": {Detected: true}}
		switch {
		case p == "/v1/vars":
			out := []*api.VariableMetadata{}
			for k := range n.vars {
				if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
					out = append(out, &api.VariableMetadata{Path: k})
				}
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasPrefix(p, "/v1/var/"):
			k := strings.TrimPrefix(p, "/v1/var/")
			if r.Method == http.MethodPut {
				v := &api.Variable{}
				json.NewDecoder(r.Body).Decode(v)
				v.Path = k
				v.ModifyIndex++
				n.vars[k] = v
			}
			if n.vars[k] == nil {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(n.vars[k])
		case p == "/v1/volumes":
			out := []*api.HostVolumeStub{}
			for name, node := range n.volumes {
				out = append(out, &api.HostVolumeStub{Name: name, Namespace: "default", NodeID: node})
			}
			json.NewEncoder(w).Encode(out)
		case p == "/v1/nodes":
			out := []*api.NodeListStub{}
			for id := range n.dns {
				out = append(out, &api.NodeListStub{ID: id, Name: "node-" + id, Status: "ready", Drivers: docker})
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasPrefix(p, "/v1/node/"):
			id := strings.TrimPrefix(p, "/v1/node/")
			nd := &api.Node{ID: id, Meta: map[string]string{}}
			if n.dns[id] {
				nd.Meta[app.DNSNodeMeta] = "true"
			}
			json.NewEncoder(w).Encode(nd)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	c, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &Server{nomad: c, store: store.New(c)}, n
}

func TestSetStableAddress(t *testing.T) {
	db := func(id string) *app.Database {
		d := &app.Database{ID: id, Name: "main", Project: "shop", Environment: "production", Kind: "postgres", Replicas: 1}
		d.Defaults()
		return d
	}
	const id = "shop--production--main"
	set := func(s *Server, d, old *app.Database) (int, bool) {
		t.Helper()
		if err := s.store.PutDB(d); err != nil {
			t.Fatal(err)
		}
		changed, err := s.setStableAddress(d, old)
		if err != nil {
			t.Fatal(err)
		}
		if cur, err := s.store.GetDB(d.ID); err != nil || cur.MemberPort != d.MemberPort {
			t.Fatalf("stored %+v %v, want port %d", cur, err, d.MemberPort)
		}
		return d.MemberPort, changed
	}
	apart := map[string]string{id + "-data": "a", id + "-data-1": "b"}

	s, n := newStable(t)
	n.volumes = apart
	d := db(id)
	if p, changed := set(s, d, nil); p != app.MemberPortMin || !changed {
		t.Fatalf("new database: port %d changed %v", p, changed)
	}
	// Again: the same port. Another database: the next block.
	if p, changed := set(s, d, d); p != app.MemberPortMin || changed {
		t.Fatalf("saved again: port %d changed %v", p, changed)
	}
	n.volumes["shop--production--two-data"], n.volumes["shop--production--two-data-1"] = "a", "b"
	if p, _ := set(s, db("shop--production--two"), nil); p != app.MemberPortMin+app.MaxReplicas+1 {
		t.Fatalf("second database: port %d", p)
	}
	// Two members on one node cannot share a port: it goes.
	n.volumes[id+"-data-1"] = "a"
	if p, changed := set(s, d, d); p != 0 || !changed {
		t.Fatalf("one node: port %d changed %v", p, changed)
	}
	n.volumes[id+"-data-1"] = "b"
	// An existing database: only with a change that restarts it.
	old := db(id)
	d = db(id)
	if p, _ := set(s, d, old); p != 0 {
		t.Fatalf("a save that changes nothing gave it port %d", p)
	}
	d.MemoryMB *= 2
	if p, _ := set(s, d, old); p == 0 {
		t.Fatal("a restarting change gave it no port")
	}
	// Without replicas it goes again.
	d.Replicas = 0
	if p, _ := set(s, d, old); p != 0 {
		t.Fatalf("no replicas: port %d", p)
	}
	// Not while a node's containers cannot resolve it.
	n.dns["c"] = false
	if no, err := s.nodesWithoutDNS(); err != nil || len(no) != 1 || no[0] != "node-c" {
		t.Fatalf("%v %v", no, err)
	}
	if p, _ := set(s, db(id), nil); p != 0 {
		t.Fatalf("a node without DNS: port %d", p)
	}
}

func TestSetLinkPorts(t *testing.T) {
	s, _ := newStable(t)
	for _, d := range []*app.Database{
		{ID: "shop--production--main", Kind: "postgres", Replicas: 1, MemberPort: 11010},
		{ID: "shop--production--one", Kind: "postgres"},
		{ID: "shop--production--docs", Kind: "mongodb", Replicas: 2, MemberPort: 11013},
	} {
		if err := s.store.PutDB(d); err != nil {
			t.Fatal(err)
		}
	}
	link := func(name, kind string) app.DBLink { return app.DBLink{DB: "shop--production--" + name, Kind: kind} }
	a := &app.App{Databases: []app.DBLink{link("main", "postgres"), link("one", "postgres"), link("docs", "mongodb"), link("gone", "mysql")},
		Resolved: &app.ResolvedEnv{Links: []app.DBLink{link("main", "postgres")},
			Services: map[string]*app.ServiceResolvedEnv{"web": {Links: []app.DBLink{link("main", "postgres")}}}},
		FilesResolved: &app.ResolvedFiles{Services: map[string][]app.ResolvedFile{"web": {{DBs: []app.FileDBRef{{Link: link("main", "postgres")}, {Addr: &app.AddrRef{}}}}}}}}
	if err := s.setLinkPorts(a); err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{11010, 0, 0, 0} {
		if a.Databases[i].Port != want {
			t.Errorf("%s: %d", a.Databases[i].DB, a.Databases[i].Port)
		}
	}
	if a.Resolved.Links[0].Port != 11010 || a.Resolved.Services["web"].Links[0].Port != 11010 || a.FilesResolved.Services["web"][0].DBs[0].Link.Port != 11010 {
		t.Error("a reference keeps the changing address")
	}
	if b, _ := json.Marshal(a.Databases[0]); strings.Contains(string(b), "11010") {
		t.Errorf("the port is stored: %s", b)
	}
}
