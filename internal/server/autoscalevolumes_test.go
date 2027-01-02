package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/store"
)

type volCloud struct {
	servers []autoscale.Server
	deleted []string
}

func (c *volCloud) List(context.Context, string) ([]autoscale.Server, error) { return c.servers, nil }
func (c *volCloud) Create(context.Context, string, string, string) (*autoscale.Server, error) {
	panic("no server should be created")
}
func (c *volCloud) Delete(_ context.Context, _, id string) error {
	c.deleted = append(c.deleted, id)
	return nil
}

// A server whose disk holds a volume is never removed: not when the pool
// shrinks, not when its node is down, not when its removal had started.
func TestAutoscalingKeepsVolumes(t *testing.T) {
	type M = map[string]any
	node := func(id, status string, drain bool) M {
		el := "eligible"
		if drain {
			el = "ineligible"
		}
		return M{"ID": id, "Name": id, "Status": status, "Drain": drain, "SchedulingEligibility": el, "NodePool": "default"}
	}
	run := func(t *testing.T, nodes, volumes []M, failVolumes bool, g *store.ScalingGroup) (*volCloud, []string) {
		var drains []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch p := r.URL.Path; {
			case p == "/v1/nodes":
				json.NewEncoder(w).Encode(nodes)
			case p == "/v1/volumes":
				if failVolumes {
					http.Error(w, "no", 500)
					return
				}
				vs := []M{}
				for _, v := range volumes {
					if v["Namespace"] == r.URL.Query().Get("namespace") {
						vs = append(vs, v)
					}
				}
				json.NewEncoder(w).Encode(vs)
			case strings.HasSuffix(p, "/drain"):
				var b struct{ DrainSpec *api.DrainSpec }
				json.NewDecoder(r.Body).Decode(&b)
				what := "drain "
				if b.DrainSpec == nil {
					what = "lift "
				}
				drains = append(drains, what+strings.Split(p, "/")[3])
				json.NewEncoder(w).Encode(M{})
			case p == "/v1/allocations" || p == "/v1/evaluations":
				w.Write([]byte("[]"))
			default:
				json.NewEncoder(w).Encode(M{})
			}
		}))
		defer srv.Close()
		nc, err := api.NewClient(&api.Config{Address: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		c := &volCloud{}
		for _, n := range nodes {
			if name := n["Name"].(string); name != "mine" {
				c.servers = append(c.servers, autoscale.Server{ID: "srv-" + name, Name: name, Created: time.Now().Add(-time.Hour)})
			}
		}
		(&Server{nomad: nc, store: store.New(nc)}).runGroup(t.Context(), g, c, true)
		return c, drains
	}
	group := func(desired int) *store.ScalingGroup {
		return &store.ScalingGroup{Name: "w", Enabled: true, NodePool: "default", Min: 0, Max: 5, Desired: desired,
			ScaleUpCPU: 80, ScaleUpMemory: 80, ScaleDownCPU: 20, ScaleDownMemory: 20, DrainDeadline: 60}
	}
	db := M{"Name": "db-data", "Namespace": "default", "NodeID": "a", "PluginID": "mkdir"}
	alias := M{"Name": "flotila-vol-x", "Namespace": "flotila-system", "NodeID": "b", "PluginID": "flotila-alias"}

	t.Run("scale down takes the node without data", func(t *testing.T) {
		_, drains := run(t, []M{node("mine", "ready", false), node("a", "ready", false), node("b", "ready", false)}, []M{db, alias}, false, group(1))
		if !slices.Equal(drains, []string{"drain b"}) {
			t.Errorf("drained %v, want b", drains)
		}
	})
	t.Run("only nodes with data", func(t *testing.T) {
		g := group(0)
		_, drains := run(t, []M{node("mine", "ready", false), node("a", "ready", false)}, []M{db}, false, g)
		if len(drains) > 0 || !strings.Contains(g.Status.Decision, "hold data") {
			t.Errorf("drained %v, decision %q", drains, g.Status.Decision)
		}
	})
	t.Run("a down node with data", func(t *testing.T) {
		c, _ := run(t, []M{node("mine", "ready", false), node("a", "down", false), node("b", "down", false)}, []M{db}, false, group(0))
		if !slices.Equal(c.deleted, []string{"srv-b"}) {
			t.Errorf("deleted %v, want only srv-b", c.deleted)
		}
	})
	t.Run("a removal in progress", func(t *testing.T) {
		g := group(1)
		g.Removing = []store.Removal{{Name: "a", NodeID: "a", ServerID: "srv-a", Since: time.Now().Add(-time.Hour)}}
		c, drains := run(t, []M{node("mine", "ready", false), node("a", "ready", true)}, []M{db}, false, g)
		if len(c.deleted) > 0 || !slices.Equal(drains, []string{"lift a"}) || len(g.Removing) > 0 {
			t.Errorf("deleted %v, drains %v, removing %v", c.deleted, drains, g.Removing)
		}
	})
	t.Run("volumes unknown", func(t *testing.T) {
		g := group(0)
		c, drains := run(t, []M{node("mine", "ready", false), node("a", "ready", false), node("b", "down", false)}, nil, true, g)
		if len(c.deleted)+len(drains) > 0 || g.Status.Error == "" {
			t.Errorf("deleted %v, drained %v, error %q", c.deleted, drains, g.Status.Error)
		}
	})
}
