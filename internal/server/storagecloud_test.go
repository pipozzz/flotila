package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/autoscale/dotest"
	"github.com/pipozzz/flotila/internal/autoscale/hcloudtest"
	"github.com/pipozzz/flotila/internal/store"
)

// storageCloudServer has managed shared storage without servers and both
// cloud accounts; the cluster's servers are at peers.
func storageCloudServer(t *testing.T, peers ...string) *Server {
	t.Helper()
	vars, done := fakeVars(t)
	t.Cleanup(done)
	u, _ := url.Parse(vars.Address())
	rp := httputil.NewSingleHostReverseProxy(u)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/status/peers":
			l := []string{}
			for _, p := range peers {
				l = append(l, p+":4647")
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
	s := &Server{nomad: nc, store: store.New(nc)}
	key, _ := joinKey(t)
	if _, _, err := nc.Variables().Create(&api.Variable{Path: store.ClusterJoinPath, Items: api.VariableItems{"jwt_key": key, "pin": "sha256//x=", "script": "https://example.com/bootstrap.sh", "storage_script": "https://example.com/storage-server.sh"}}, nil); err != nil {
		t.Fatal(err)
	}
	if js, err := s.store.ClusterJoin(); err != nil || js.StorageScript == "" {
		t.Fatalf("join settings: %+v %v", js, err)
	}
	if err := s.store.PutSharedStorage(managedRecord(t, time.Now())); err != nil {
		t.Fatal(err)
	}
	for name, provider := range map[string]string{"hz": "hetzner", "do": "digitalocean"} {
		if err := s.store.PutCloud(&store.CloudAccount{Name: name, Provider: provider, Token: "cloud-secret-" + name}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if s.sharedConn != nil {
			s.sharedConn.stop()
		}
	})
	wait, every := storageAddressFor, storageAddressEvery
	storageAddressFor, storageAddressEvery = 2*time.Second, 5*time.Millisecond
	t.Cleanup(func() { storageAddressFor, storageAddressEvery = wait, every })
	return s
}

func storageCloudCall(t *testing.T, h http.HandlerFunc, method, name, body string) (int, map[string]any, string) {
	t.Helper()
	r := httptest.NewRequest(method, "/x", strings.NewReader(body))
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	h(w, r)
	var m map[string]any
	json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m, w.Body.String()
}

// hetznerFake keeps servers; their private address comes with the second read.
type hetznerFake struct {
	mu      sync.Mutex
	servers map[string]map[string]any
	reads   int
	bodies  []map[string]any
	fail    string // the message POST fails with
	groups  []any  // placement groups
}

func newHetznerFake(t *testing.T) *hetznerFake {
	f := &hetznerFake{servers: map[string]map[string]any{}}
	// The cluster's servers: two in Nuremberg, one in Falkenstein.
	for i, l := range []string{"nbg1", "fsn1", "nbg1"} {
		f.servers[fmt.Sprint(900+i)] = map[string]any{"id": 900 + i, "name": "node", "private_net": []any{map[string]any{"network": 1, "ip": fmt.Sprintf("10.0.0.%d", 2+i)}},
			"datacenter": map[string]any{"location": map[string]any{"name": l}}}
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if hcloudtest.Serve(w, r, r.URL.Path) {
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/servers/")
		switch {
		case r.URL.Path == "/placement_groups" && r.Method == "GET":
			json.NewEncoder(w).Encode(map[string]any{"placement_groups": f.groups})
		case r.URL.Path == "/placement_groups":
			var g map[string]any
			json.NewDecoder(r.Body).Decode(&g)
			g["id"] = 70 + len(f.groups)
			f.groups = append(f.groups, g)
			json.NewEncoder(w).Encode(map[string]any{"placement_group": g})
		case r.Method == "POST":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			f.bodies = append(f.bodies, b)
			if f.fail != "" {
				w.WriteHeader(412)
				json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "resource_unavailable", "message": f.fail}})
				return
			}
			sv := map[string]any{"id": 42, "name": b["name"], "private_net": []any{}}
			f.servers["42"] = sv
			json.NewEncoder(w).Encode(map[string]any{"server": sv})
		case r.Method == "GET" && r.URL.Path == "/servers":
			l := []any{}
			for _, sv := range f.servers {
				l = append(l, sv)
			}
			json.NewEncoder(w).Encode(map[string]any{"servers": l})
		case r.Method == "GET" && f.servers[id] != nil:
			if f.reads++; f.reads > 1 {
				f.servers[id]["private_net"] = []any{map[string]any{"network": 1, "ip": "10.0.0.31"}}
			}
			json.NewEncoder(w).Encode(map[string]any{"server": f.servers[id]})
		case r.Method == "DELETE":
			delete(f.servers, id)
			w.WriteHeader(204)
		}
	}))
	old := autoscale.HetznerEndpoint
	autoscale.HetznerEndpoint = ts.URL
	t.Cleanup(func() { autoscale.HetznerEndpoint = old; ts.Close() })
	return f
}

func TestStorageServerHetzner(t *testing.T) {
	f := newHetznerFake(t)
	s := storageCloudServer(t, "10.0.0.2", "10.0.0.3", "10.0.0.4")

	code, o, raw := storageCloudCall(t, s.storageCloudOffer, "GET", "hz", "")
	if code != 200 || o["location"] != "nbg1" || o["network"] != "cluster" {
		t.Fatalf("offer: %d %s", code, raw)
	}
	var names []string
	for _, x := range o["types"].([]any) {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	// Cheapest first; cx22 is deprecated. ash is in another network zone.
	if !slices.Equal(names, []string{"cax21", "cpx22", "cpx32", "cpx42"}) || strings.Contains(raw, "ash") || strings.Contains(raw, "cloud-secret") {
		t.Fatalf("types %v: %s", names, raw)
	}

	for want, body := range map[string]string{
		"location": `{"cloud":"hz","location":"ash","type":"cpx22"}`,
		"type":     `{"cloud":"hz","location":"nbg1","type":"cx22"}`,
		"cloud":    `{"cloud":"nope","location":"nbg1","type":"cpx22"}`,
		"address":  `{"cloud":"hz","location":"nbg1","type":"cpx22","address":"10.0.0.9"}`,
	} {
		if code, _, raw := storageCloudCall(t, s.addStorageServer, "POST", "", body); code != 422 || !strings.Contains(raw, want+":") {
			t.Errorf("%s: %d %s", want, code, raw)
		}
	}
	if len(f.bodies) != 0 {
		t.Fatal("a server was made for a refused request")
	}

	code, m, raw := storageCloudCall(t, s.addStorageServer, "POST", "", `{"cloud":"hz","location":"nbg1","type":"cax21"}`)
	if code != 200 || m["name"] != "storage-1" || m["address"] != "10.0.0.31" || strings.Contains(raw, "eyJ") {
		t.Fatalf("add: %d %s", code, raw)
	}
	b := f.bodies[0]
	if fmt.Sprint(b["placement_group"]) != "70" || len(f.groups) != 1 || f.groups[0].(map[string]any)["type"] != "spread" {
		t.Errorf("placement group %v of %v", b["placement_group"], f.groups)
	}
	ud := b["user_data"].(string)
	rec, err := s.store.GetSharedStorage(nil)
	if err != nil {
		t.Fatal(err)
	}
	if b["name"] != "flotila-storage-1-"+rec.Setup[:4] || b["image"] != "debian-12" || b["labels"].(map[string]any)[autoscale.GroupLabel] != storageCloudGroup || fmt.Sprint(b["ssh_keys"]) != "[ops]" {
		t.Errorf("body %v", b)
	}
	for _, want := range []string{"'https://example.com/storage-server.sh'", "--join '10.0.0.2'", "--join-token 'eyJ", "--pin 'sha256//x='", "--name 'storage-1'"} {
		if !strings.Contains(ud, want) {
			t.Errorf("no %s in\n%s", want, ud)
		}
	}
	h := rec.Hosts[0]
	if h.Machine == nil || h.Machine.ID != "42" || h.Machine.Cloud != "hz" || !slices.Equal(rec.Servers, []string{"10.0.0.31"}) {
		t.Fatalf("host %+v", h)
	}
	if d, _, err := s.store.GetStorageServer("storage-1"); err != nil || d["address"] != "10.0.0.31" || d["cert"] == "" {
		t.Fatalf("its document: %v %v", d, err)
	}
	late := false
	if s.sharedNow(&late) || !late {
		t.Error("set up, but no node mounts: a new volume must say so")
	}
	none := func(string, string, ...any) {}
	if v := storageHosts(rec, nil, time.Now(), none, none); v[0].State != "installing" {
		t.Error(v[0].State)
	}
	if v := storageHosts(rec, nil, time.Now().Add(time.Hour), none, none); v[0].State != "waiting" {
		t.Error(v[0].State)
	}

	// It never came up: removing it deletes the machine, too.
	if code, _, raw := storageCloudCall(t, s.removeStorageServer, "DELETE", "storage-1", ""); code != 204 || f.servers["42"] != nil {
		t.Fatalf("remove: %d %s %v", code, raw, f.servers["42"])
	}

	f.fail = "sold out, says eyJ-not-a-token"
	if code, _, raw := storageCloudCall(t, s.addStorageServer, "POST", "", `{"cloud":"hz","location":"nbg1","type":"cpx22"}`); code != 502 || !strings.Contains(raw, "sold out") {
		t.Errorf("sold out: %d %s", code, raw)
	}
	if rec, _ := s.store.GetSharedStorage(nil); len(rec.Hosts) != 0 {
		t.Errorf("hosts %v", rec.Hosts)
	}
}

func TestStorageServerDigitalOcean(t *testing.T) {
	f := dotest.New()
	ts := httptest.NewServer(f)
	defer ts.Close()
	old := autoscale.DigitalOceanEndpoint
	autoscale.DigitalOceanEndpoint = ts.URL + "/v2"
	defer func() { autoscale.DigitalOceanEndpoint = old }()

	s := storageCloudServer(t, "10.114.0.2")
	code, o, raw := storageCloudCall(t, s.storageCloudOffer, "GET", "do", "")
	if code != 200 || o["location"] != "fra1" || len(o["locations"].([]any)) != 1 {
		t.Fatalf("offer: %d %s", code, raw)
	}
	// No address in the VPC: the droplet is deleted again.
	f.NoAddress = true
	storageAddressFor = 50 * time.Millisecond
	if code, _, raw := storageCloudCall(t, s.addStorageServer, "POST", "", `{"cloud":"do","location":"fra1","type":"s-2vcpu-4gb"}`); code != 502 || !strings.Contains(raw, "deleted again") || len(f.Droplets()) != 0 {
		t.Fatalf("no address: %d %s", code, raw)
	}
	f.NoAddress = false
	storageAddressFor = 2 * time.Second
	code, m, raw := storageCloudCall(t, s.addStorageServer, "POST", "", `{"cloud":"do","location":"fra1","type":"s-2vcpu-4gb"}`)
	if code != 200 || m["address"] != "10.114.0.102" {
		t.Fatalf("add: %d %s", code, raw)
	}
	d := f.Droplets()[0]
	if d.Image != "debian-12-x64" || d.VPC != dotest.VPCFra1 || !slices.Contains(d.Tags, autoscale.DOGroupTag(storageCloudGroup)) || fmt.Sprint(d.SSHKeys) != "[101]" {
		t.Errorf("droplet %+v", d)
	}
	// Installed: its machine stays, with the data.
	if _, _, err := s.nomad.Variables().Create(&api.Variable{Path: "flotila/cluster/storage/reports/storage-1", Items: api.VariableItems{"state": "running"}}, nil); err != nil {
		t.Fatal(err)
	}
	if code, _, raw := storageCloudCall(t, s.removeStorageServer, "DELETE", "storage-1", ""); code != 409 {
		t.Fatalf("remove: %d %s", code, raw)
	}
	r := httptest.NewRequest("DELETE", "/x?force=true", nil)
	r.SetPathValue("name", "storage-1")
	w := httptest.NewRecorder()
	if s.removeStorageServer(w, r); w.Code != 204 || len(f.Droplets()) != 1 {
		t.Fatalf("forced: %d %s, %d droplets", w.Code, w.Body, len(f.Droplets()))
	}
}

func TestStorageServerOtherCloud(t *testing.T) {
	f := newHetznerFake(t)
	s := storageCloudServer(t, "192.168.7.2")
	if code, _, raw := storageCloudCall(t, s.storageCloudOffer, "GET", "hz", ""); code != 422 || !strings.Contains(raw, "no private network") {
		t.Errorf("%d %s", code, raw)
	}
	if code, _, _ := storageCloudCall(t, s.addStorageServer, "POST", "", `{"cloud":"hz","location":"nbg1","type":"cpx22"}`); code != 422 || len(f.bodies) != 0 {
		t.Errorf("%d", code)
	}
}
