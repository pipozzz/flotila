package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/autoscale/dotest"
	"github.com/pipozzz/flotila/internal/store"
)

// nodeFake is Nomad's side of a made node.
type nodeFake struct {
	node    *api.Node
	allocs  []*api.Allocation
	volumes int
	purged  bool
	intro   map[string]any
}

func nodeCloudServer(t *testing.T, peers ...string) (*Server, *nodeFake) {
	s, f := storageCloudServer(t, peers...), &nodeFake{}
	u, _ := url.Parse(s.nomad.Address())
	rp := httputil.NewSingleHostReverseProxy(u)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/v1/acl/identity/client-introduction-token":
			json.NewDecoder(r.Body).Decode(&f.intro)
			json.NewEncoder(w).Encode(map[string]string{"JWT": "intro-jwt-secret"})
		case p == "/v1/nodes":
			l := []*api.NodeListStub{}
			if f.node != nil {
				l = append(l, &api.NodeListStub{ID: f.node.ID, Name: f.node.Name})
			}
			json.NewEncoder(w).Encode(l)
		case strings.HasSuffix(p, "/purge"):
			f.purged = true
			json.NewEncoder(w).Encode(map[string]any{})
		case strings.HasSuffix(p, "/allocations") && strings.HasPrefix(p, "/v1/node/"):
			json.NewEncoder(w).Encode(f.allocs)
		case strings.HasPrefix(p, "/v1/node/"):
			json.NewEncoder(w).Encode(f.node)
		case strings.HasPrefix(p, "/v1/volumes"):
			l := []*api.HostVolumeStub{}
			for range f.volumes {
				if r.URL.Query().Get("namespace") == "default" {
					l = append(l, &api.HostVolumeStub{NodeID: f.node.ID, PluginID: "mkdir"})
				}
			}
			json.NewEncoder(w).Encode(l)
		default:
			rp.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	nc, err := api.NewClient(&api.Config{Address: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	s.nomad, s.store = nc, store.New(nc)
	return s, f
}

func removeNodeCall(s *Server, query string) (int, string) {
	r := httptest.NewRequest("DELETE", "/x"+query, nil)
	r.SetPathValue("id", "n1")
	w := httptest.NewRecorder()
	s.removeNode(w, r)
	return w.Code, w.Body.String()
}

func TestNodeHetzner(t *testing.T) {
	hz := newHetznerFake(t)
	s, f := nodeCloudServer(t, "10.0.0.2", "10.0.0.3", "10.0.0.4")
	code, o, raw := storageCloudCall(t, s.nodeCloudOffer, "GET", "hz", "")
	if code != 200 || o["location"] != "nbg1" {
		t.Fatalf("offer: %d %s", code, raw)
	}
	for want, body := range map[string]string{
		"location": `{"cloud":"hz","location":"ash","type":"cpx22"}`,
		"type":     `{"cloud":"hz","location":"nbg1","type":"nope"}`,
		"cloud":    `{"cloud":"nope","location":"nbg1","type":"cpx22"}`,
		"pool":     `{"cloud":"hz","location":"nbg1","type":"cpx22","pool":"a b"}`,
	} {
		if code, _, raw := storageCloudCall(t, s.createNode, "POST", "", body); code != 422 || !strings.Contains(raw, want+":") {
			t.Errorf("%s: %d %s", want, code, raw)
		}
	}
	if len(hz.bodies) != 0 {
		t.Fatal("a server was made for a refused request")
	}
	hz.fail = "no room for intro-jwt-secret"
	if code, _, raw := storageCloudCall(t, s.createNode, "POST", "", `{"cloud":"hz","location":"nbg1","type":"cpx22"}`); code != 502 || strings.Contains(raw, "intro-jwt") || !strings.Contains(raw, "no room") {
		t.Errorf("failure: %d %s", code, raw)
	}
	hz.fail = ""

	code, m, raw := storageCloudCall(t, s.createNode, "POST", "", `{"cloud":"hz","location":"nbg1","type":"cpx22","pool":"web's","edge":true}`)
	if code != 422 {
		t.Fatalf("pool: %d %s", code, raw)
	}
	code, m, raw = storageCloudCall(t, s.createNode, "POST", "", `{"cloud":"hz","location":"nbg1","type":"cpx22","pool":"web"}`)
	name, _ := m["name"].(string)
	if code != 200 || !machineNameRe.MatchString(name) || strings.Contains(raw, "jwt") || strings.Contains(raw, "eyJ") {
		t.Fatalf("create: %d %s", code, raw)
	}
	b := hz.bodies[len(hz.bodies)-1]
	ud := b["user_data"].(string)
	for _, want := range []string{"'https://example.com/bootstrap.sh'", "--join '10.0.0.2'", "--join-token 'eyJ", "--intro-token 'intro-jwt-secret'", "--client --node-pool 'web' --no-edge"} {
		if !strings.Contains(ud, want) {
			t.Errorf("no %s in\n%s", want, ud)
		}
	}
	if b["name"] != name || b["labels"].(map[string]any)[autoscale.GroupLabel] != nodeCloudGroup || b["placement_group"] != nil || f.intro["NodeName"] != name || f.intro["NodePool"] != "web" {
		t.Errorf("body %v, intro %v", b, f.intro)
	}

	// The account cannot go while its server is a node.
	if code, _, raw := storageCloudCall(t, s.deleteCloud, "DELETE", "hz", ""); code != 409 {
		t.Errorf("delete cloud: %d %s", code, raw)
	}

	// It joined: removing the node deletes the server, once nothing is on it.
	f.node = &api.Node{ID: "n1", Name: name, Status: "ready", SchedulingEligibility: "eligible"}
	if code, _, _ := storageCloudCall(t, s.removeMachine, "DELETE", name, ""); code != 409 {
		t.Errorf("machine of a node: %d", code)
	}
	if code, raw := removeNodeCall(s, ""); code != 409 || !strings.Contains(raw, "drain it first") {
		t.Errorf("eligible: %d %s", code, raw)
	}
	f.node.SchedulingEligibility = "ineligible"
	typ := func(v string) *api.Job { return &api.Job{Type: &v} }
	f.allocs = []*api.Allocation{{DesiredStatus: "run", ClientStatus: "running", Job: typ("system")}, {DesiredStatus: "run", ClientStatus: "running", Job: typ("service")}}
	if code, raw := removeNodeCall(s, "?force=true"); code != 409 || !strings.Contains(raw, "1 instances") {
		t.Errorf("busy: %d %s", code, raw)
	}
	f.allocs, f.volumes = f.allocs[:1], 2
	if code, raw := removeNodeCall(s, ""); code != 409 || !strings.Contains(raw, "2 volumes") || hz.servers["42"] == nil || f.purged {
		t.Errorf("volumes: %d %s", code, raw)
	}
	if code, raw := removeNodeCall(s, "?force=true"); code != 204 || hz.servers["42"] != nil || !f.purged {
		t.Errorf("remove: %d %s", code, raw)
	}
	if _, err := s.store.GetMachine(name); err != store.ErrNotFound {
		t.Errorf("record: %v", err)
	}
	// A node of someone else's machine that is up stays refused.
	f.node = &api.Node{ID: "n1", Name: "own", Status: "ready", SchedulingEligibility: "ineligible"}
	if code, _ := removeNodeCall(s, "?force=true"); code != 409 {
		t.Errorf("own machine: %d", code)
	}
}

// A server of an autoscaling group that is off goes by hand too.
func TestRemoveNodeOfGroup(t *testing.T) {
	hz := newHetznerFake(t)
	s, f := nodeCloudServer(t, "10.0.0.2")
	g := &store.ScalingGroup{Name: "workers", Cloud: "hz", NodePool: "default",
		Status:   store.GroupStatus{Nodes: []store.GroupNode{{Name: "workers-3f2a1c", NodeID: "n1", ServerID: "77", ServerType: "cx23"}}},
		Removing: []store.Removal{{Name: "workers-3f2a1c", NodeID: "n1", ServerID: "77"}}}
	if err := s.store.PutGroup(g); err != nil {
		t.Fatal(err)
	}
	if m := groupMachineSeen([]*store.ScalingGroup{g}, "n1"); m == nil || m.Group != "workers" || m.ID != "77" || groupMachineSeen([]*store.ScalingGroup{g}, "n2") != nil {
		t.Errorf("seen: %+v", m)
	}
	// Named like the group's servers, but the cloud does not know it.
	f.node = &api.Node{ID: "n1", Name: "workers-3f2a1c", Status: "ready", SchedulingEligibility: "ineligible"}
	if code, raw := removeNodeCall(s, "?force=true"); code != 409 || f.purged {
		t.Errorf("not the group's: %d %s", code, raw)
	}
	hz.servers["77"] = map[string]any{"id": 77, "name": "workers-3f2a1c", "private_net": []any{}}
	f.node.SchedulingEligibility = "eligible"
	if code, raw := removeNodeCall(s, ""); code != 409 || !strings.Contains(raw, "drain it first") {
		t.Errorf("eligible: %d %s", code, raw)
	}
	f.node.SchedulingEligibility, f.volumes = "ineligible", 1
	if code, raw := removeNodeCall(s, ""); code != 409 || !strings.Contains(raw, "1 volumes") || hz.servers["77"] == nil {
		t.Errorf("volumes: %d %s", code, raw)
	}
	f.volumes = 0
	n := len(hz.servers)
	if code, raw := removeNodeCall(s, ""); code != 204 || hz.servers["77"] != nil || len(hz.servers) != n-1 || !f.purged {
		t.Errorf("remove: %d %s", code, raw)
	}
	g, err := s.store.GetGroup("workers")
	if err != nil || len(g.Removing)+len(g.Status.Nodes) != 0 || len(g.Events) != 1 || !strings.Contains(g.Events[0].Message, "by hand") {
		t.Errorf("group: %+v %v", g, err)
	}
}

func TestNodeDigitalOceanNeverJoined(t *testing.T) {
	f := dotest.New()
	ts := httptest.NewServer(f)
	defer ts.Close()
	old := autoscale.DigitalOceanEndpoint
	autoscale.DigitalOceanEndpoint = ts.URL + "/v2"
	defer func() { autoscale.DigitalOceanEndpoint = old }()
	s, _ := nodeCloudServer(t, "10.114.0.2")
	code, m, raw := storageCloudCall(t, s.createNode, "POST", "", `{"cloud":"do","location":"fra1","type":"s-2vcpu-4gb","edge":true}`)
	if code != 200 || len(f.Droplets()) != 1 {
		t.Fatalf("create: %d %s", code, raw)
	}
	d := f.Droplets()[0]
	if !slices.Contains(d.Tags, autoscale.DOGroupTag(nodeCloudGroup)) || d.VPC != dotest.VPCFra1 || strings.Contains(d.UserData, "--no-edge") {
		t.Errorf("droplet %+v", d)
	}
	ms, err := s.store.ListMachines()
	if err != nil || len(ms) != 1 || ms[0].ID == "" || !ms[0].Edge || time.Since(ms[0].At) > time.Minute {
		t.Fatalf("records %+v %v", ms, err)
	}
	if code, _, raw := storageCloudCall(t, s.removeMachine, "DELETE", m["name"].(string), ""); code != 204 || len(f.Droplets()) != 0 {
		t.Fatalf("remove: %d %s", code, raw)
	}
	if code, _, _ := storageCloudCall(t, s.removeMachine, "DELETE", m["name"].(string), ""); code != 404 {
		t.Errorf("again: %d", code)
	}
}

func TestHeldTasks(t *testing.T) {
	a := &api.AllocationListStub{
		AllocatedResources: &api.AllocatedResources{Tasks: map[string]*api.AllocatedTaskResources{"app": {Memory: api.AllocatedMemoryResources{MemoryMB: 128}}, "init": {Memory: api.AllocatedMemoryResources{MemoryMB: 256}}}},
		TaskStates:         map[string]*api.TaskState{"init": {State: "dead"}, "app": {State: "running"}},
	}
	if l := heldTasks(a); len(l) != 1 || l[0].Memory.MemoryMB != 128 {
		t.Errorf("%v", l)
	}
	a.TaskStates = nil // not started
	if l := heldTasks(a); len(l) != 2 {
		t.Errorf("%v", l)
	}
}
