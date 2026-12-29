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

// New databases stay off the servers autoscaling made, unless the group
// allows them, and go to the cluster's pool for databases.
func TestDatabaseHome(t *testing.T) {
	node := func(id, name, pool string, cpu int64) *api.NodeListStub {
		return &api.NodeListStub{ID: id, Name: name, NodePool: pool, Status: "ready", SchedulingEligibility: "eligible",
			Drivers:       map[string]*api.DriverInfo{"docker": {Healthy: true}},
			NodeResources: &api.NodeResources{Cpu: api.NodeCpuResources{CpuShares: cpu}, Memory: api.NodeMemoryResources{MemoryMB: 4000}, Disk: api.NodeDiskResources{DiskMB: 9000}}}
	}
	type M = map[string]any
	mine, made, db := node("n1", "mine", "default", 1000), node("n2", "web-0a1b2c", "default", 8000), node("n3", "db1", "db", 1000)
	run := func(t *testing.T, allow bool, dbPool string, nodes ...*api.NodeListStub) *Server {
		spec, _ := json.Marshal(store.ScalingGroup{Name: "web", NodePool: "default", AllowVolumes: allow})
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var out any = []M{}
			switch p := r.URL.Path; {
			case p == "/v1/nodes":
				out = nodes
			case p == "/v1/vars" && strings.Contains(r.URL.RawQuery, "autoscaling"):
				out = []M{{"Path": "flotila/autoscaling/web"}}
			case strings.HasPrefix(p, "/v1/var/flotila/autoscaling/"):
				out = M{"Path": "flotila/autoscaling/web", "Items": M{"group": string(spec)}}
			case p == "/v1/var/flotila/database-pool" && dbPool != "":
				out = M{"Path": "flotila/database-pool", "Items": M{"pool": dbPool}}
			case strings.HasPrefix(p, "/v1/var/"):
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(out)
		}))
		t.Cleanup(ts.Close)
		c, err := api.NewClient(&api.Config{Address: ts.URL})
		if err != nil {
			t.Fatal(err)
		}
		return &Server{nomad: c, store: store.New(c)}
	}
	t.Run("own nodes only", func(t *testing.T) {
		if n := run(t, false, "", mine, made).placedNode(nil, nil); n != "n1" {
			t.Errorf("placed on %q", n)
		}
	})
	t.Run("only made nodes", func(t *testing.T) {
		s := run(t, false, "", made)
		if err := s.checkVolumeHome(nil); err == nil || !strings.Contains(err.Error(), "autoscaling group") {
			t.Errorf("checkVolumeHome: %v", err)
		}
		if _, err := s.ensureVol("x", "", 0); err == nil || !strings.Contains(err.Error(), "autoscaling group") {
			t.Errorf("ensureVol: %v", err)
		}
		// The control plane's own spread may still use it.
		if n := s.roomiestNode(nil); n != "n2" {
			t.Errorf("roomiestNode %q", n)
		}
	})
	t.Run("allowed", func(t *testing.T) {
		s := run(t, true, "", made)
		if err := s.checkVolumeHome(nil); err != nil || s.placedNode(nil, nil) != "n2" {
			t.Errorf("%v, placed on %q", err, s.placedNode(nil, nil))
		}
	})
	t.Run("capacity", func(t *testing.T) {
		s := run(t, false, "", mine, made)
		d := app.Database{ID: "p--e--big", Kind: "redis", CPU: 2000, MemoryMB: 100} // fits n2 alone
		if res, _ := s.fitDB(t.Context(), &d); res == nil || res.Fits {
			t.Errorf("fit %+v", res)
		}
		d.CPU = 500
		if res, _ := s.fitDB(t.Context(), &d); res == nil || !res.Fits {
			t.Errorf("fit %+v", res)
		}
	})
	t.Run("pool for databases", func(t *testing.T) {
		s := run(t, false, "db", mine, made, db)
		var d app.Database
		if err := s.defaultDBPool(&d); err != nil || poolOf(d.Placement) != "db" || s.placedNode(d.Placement, nil) != "n3" {
			t.Errorf("%v, placement %v", err, d.Placement)
		}
		d.Placement = &app.Placement{Pool: "default"}
		if s.defaultDBPool(&d); poolOf(d.Placement) != "default" {
			t.Errorf("a named pool was replaced: %v", d.Placement)
		}
		if w := callAs(s.putDatabasePool, rootID, "PUT", "/api/cluster/database-pool", `{"pool":"nope"}`); w.Code != 422 {
			t.Errorf("unknown pool: %d", w.Code)
		}
	})
}
