package server

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// GPUs per service (app/gpu.go): putApp refuses a new or changed GPU
// request that no ready node can satisfy, from the nodes' fingerprinted
// devices (Nomad's node list with resources: one request). The list is
// cached briefly like the scheduler configuration (memorymax.go); a
// refusal reads it again, so a GPU node that joined a moment ago counts.
// A request the stored record already had is kept: the app still saves
// while its GPU node is away (Nomad then waits to place it).

const deviceCacheTTL = 30 * time.Second

type deviceCache struct {
	mu    sync.Mutex
	at    time.Time
	nodes []nodeDevices
}

// nodeDevices: one ready node's device groups.
type nodeDevices struct {
	Node    string
	Pool    string
	Devices []deviceView
}

// deviceView is a group of identical devices on a node (Cluster page).
type deviceView struct {
	Vendor  string `json:"vendor"`
	Type    string `json:"type"`
	Model   string `json:"model"`
	Count   int    `json:"count"`
	Healthy int    `json:"healthy"`
	Used    int    `json:"used,omitempty"` // by running or pending allocations
}

// String: "2 nvidia/gpu NVIDIA A100 (1 unhealthy)".
func (d deviceView) String() string {
	s := fmt.Sprintf("%d %s/%s %s", d.Count, d.Vendor, d.Type, d.Model)
	if d.Healthy < d.Count {
		s += fmt.Sprintf(" (%d unhealthy)", d.Count-d.Healthy)
	}
	return s
}

// devicesOf lists a node's device groups.
func devicesOf(r *api.NodeResources) []deviceView {
	if r == nil {
		return nil
	}
	var out []deviceView
	for _, d := range r.Devices {
		if d == nil {
			continue
		}
		v := deviceView{Vendor: d.Vendor, Type: d.Type, Model: d.Name, Count: len(d.Instances)}
		for _, in := range d.Instances {
			if in != nil && in.Healthy {
				v.Healthy++
			}
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Vendor+out[i].Type+out[i].Model < out[j].Vendor+out[j].Type+out[j].Model
	})
	return out
}

// nodeDeviceList: the devices of the ready nodes, at most deviceCacheTTL
// old (fresh: read now).
func (s *Server) nodeDeviceList(fresh bool) ([]nodeDevices, error) {
	s.devices.mu.Lock()
	defer s.devices.mu.Unlock()
	if !fresh && !s.devices.at.IsZero() && time.Since(s.devices.at) < deviceCacheTTL {
		return s.devices.nodes, nil
	}
	stubs, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true, Params: map[string]string{"resources": "true"}})
	if err != nil {
		return nil, fmt.Errorf("nomad nodes: %w", err)
	}
	nodes := []nodeDevices{}
	for _, st := range stubs {
		if st.Status != "ready" {
			continue
		}
		nodes = append(nodes, nodeDevices{Node: st.Name, Pool: st.NodePool, Devices: devicesOf(st.NodeResources)})
	}
	s.devices.nodes, s.devices.at = nodes, time.Now()
	return nodes, nil
}

// gpuFits: whether a node has one device group with enough healthy
// devices for g (Nomad takes a request's devices from one group).
func gpuFits(g *app.GPU, devs []deviceView) bool {
	for _, d := range devs {
		if g.Matches(d.Vendor, d.Type, d.Model) && d.Healthy >= g.Count {
			return true
		}
	}
	return false
}

// gpuNodes describes the GPUs the ready nodes have ("none" without any).
func gpuNodes(nodes []nodeDevices) string {
	var out []string
	for _, n := range nodes {
		for _, d := range n.Devices {
			if d.Type == app.GPUDeviceType {
				out = append(out, n.Node+": "+d.String())
			}
		}
	}
	if len(out) == 0 {
		return "none"
	}
	return strings.Join(out, "; ")
}

// checkGPU refuses a service's new or changed GPU request that no ready
// node can satisfy.
func (s *Server) checkGPU(a, old *app.App) error {
	for _, sv := range a.Services {
		g := sv.GPU
		if g == nil {
			continue
		}
		if old != nil {
			if prev := old.Service(sv.Name); prev != nil && prev.GPU != nil && *prev.GPU == *g {
				continue
			}
		}
		fits := func(nodes []nodeDevices) bool {
			for _, n := range nodes {
				if gpuFits(g, n.Devices) {
					return true
				}
			}
			return false
		}
		nodes, err := s.nodeDeviceList(false)
		if err == nil && !fits(nodes) {
			nodes, err = s.nodeDeviceList(true) // a GPU node joined a moment ago?
		}
		if err != nil {
			return fmt.Errorf("service %s: gpu: %w", sv.Name, err)
		}
		if !fits(nodes) {
			return fmt.Errorf("service %s: gpu: no ready node has %s healthy (GPUs of the ready nodes: %s); %s",
				sv.Name, g, gpuNodes(nodes), app.GPUPluginHint)
		}
	}
	return nil
}

// usedDevices counts the devices the running and pending allocations
// hold, per node and device group (vendor/type/model).
func usedDevices(allocs []*api.AllocationListStub) map[string]map[string]int {
	out := map[string]map[string]int{}
	for _, a := range allocs {
		if a.ClientStatus != "running" && a.ClientStatus != "pending" || a.DesiredStatus != "run" || a.AllocatedResources == nil {
			continue
		}
		for _, t := range a.AllocatedResources.Tasks {
			if t == nil {
				continue
			}
			for _, d := range t.Devices {
				if d == nil {
					continue
				}
				if out[a.NodeID] == nil {
					out[a.NodeID] = map[string]int{}
				}
				out[a.NodeID][d.Vendor+"/"+d.Type+"/"+d.Name] += len(d.DeviceIDs)
			}
		}
	}
	return out
}
