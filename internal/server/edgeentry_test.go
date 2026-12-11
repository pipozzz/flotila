package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/autoscale"
	"github.com/pipozzz/flotila/internal/edgedns"
)

var entryServers = map[string]autoscale.CloudServer{
	"203.0.113.1": {ID: "1", Name: "e1", PublicIP: "203.0.113.1"},
	"203.0.113.2": {ID: "2", Name: "e2", PublicIP: "203.0.113.2"},
	"203.0.113.3": {ID: "3", Name: "e3", PublicIP: "203.0.113.3"},
}

func entryTestNodes(healthy ...bool) []edgedns.Node {
	var out []edgedns.Node
	for i, h := range healthy {
		n := edgedns.Node{ID: "n" + string(rune('1'+i)), Name: "e" + string(rune('1'+i)), PublicIP: "203.0.113." + string(rune('1'+i)), Healthy: h}
		if !h {
			n.Reason = "edge not running"
		}
		out = append(out, n)
	}
	return out
}

func TestLBPlan(t *testing.T) {
	lb := &autoscale.LoadBalancer{ID: "9", Targets: []autoscale.LBTarget{{ServerID: "1"}, {ServerID: "77"}}}
	// e1 targeted and healthy; e2 healthy, new; e3 down; 77 is not an edge node.
	out, add, remove, kept := lbPlan(entryTestNodes(true, true, false), nil, entryServers, lb)
	if kept || len(add) != 1 || add[0] != "2" || len(remove) != 1 || remove[0] != "77" {
		t.Fatalf("add %v remove %v kept %v", add, remove, kept)
	}
	if !out[0].Target || !out[1].Target || out[2].Target || out[0].ServerID != "1" {
		t.Fatalf("nodes %+v", out)
	}

	// A targeted node fails once: it stays; twice: it goes.
	lb.Targets = []autoscale.LBTarget{{ServerID: "1"}, {ServerID: "2"}}
	_, add, remove, _ = lbPlan(entryTestNodes(true, false), nil, entryServers, lb)
	if len(add)+len(remove) != 0 {
		t.Fatalf("first failure: add %v remove %v", add, remove)
	}
	_, _, remove, _ = lbPlan(entryTestNodes(true, false), map[string]int{"n2": 1}, entryServers, lb)
	if len(remove) != 1 || remove[0] != "2" {
		t.Fatalf("second failure: remove %v", remove)
	}

	// No healthy node: nothing changes.
	_, add, remove, kept = lbPlan(entryTestNodes(false, false), map[string]int{"n1": 5, "n2": 5}, entryServers, lb)
	if !kept || len(add)+len(remove) != 0 {
		t.Fatalf("none healthy: add %v remove %v kept %v", add, remove, kept)
	}

	// A healthy node without a server in the account is not a target.
	only := map[string]autoscale.CloudServer{"203.0.113.1": entryServers["203.0.113.1"]}
	out, add, _, _ = lbPlan(entryTestNodes(true, true), nil, only, &autoscale.LoadBalancer{})
	if len(add) != 1 || out[1].Healthy || out[1].Target || out[1].Reason == "" {
		t.Fatalf("no server: add %v nodes %+v", add, out)
	}
}

func TestFIPPlan(t *testing.T) {
	// Unassigned: to the first healthy node.
	out, assign, _ := fipPlan(entryTestNodes(false, true, true), nil, entryServers, &autoscale.FloatingIP{ID: "5"})
	if assign != "2" || !out[1].Target || out[2].Target {
		t.Fatalf("assign %q nodes %+v", assign, out)
	}
	// On a healthy node: stays.
	_, assign, _ = fipPlan(entryTestNodes(true, true, true), nil, entryServers, &autoscale.FloatingIP{ID: "5", ServerID: "3"})
	if assign != "" {
		t.Fatalf("moved from a healthy node to %q", assign)
	}
	// Holder fails once: stays; twice: moves.
	_, assign, _ = fipPlan(entryTestNodes(true, true, false), nil, entryServers, &autoscale.FloatingIP{ID: "5", ServerID: "3"})
	if assign != "" {
		t.Fatalf("moved after one failure to %q", assign)
	}
	out, assign, _ = fipPlan(entryTestNodes(true, true, false), map[string]int{"n3": 1}, entryServers, &autoscale.FloatingIP{ID: "5", ServerID: "3"})
	if assign != "1" || !out[0].Target || out[2].Target {
		t.Fatalf("assign %q nodes %+v", assign, out)
	}
	// None healthy: stays.
	_, assign, kept := fipPlan(entryTestNodes(false, false, false), map[string]int{"n1": 3, "n2": 3, "n3": 3}, entryServers, &autoscale.FloatingIP{ID: "5", ServerID: "3"})
	if assign != "" || !kept {
		t.Fatalf("none healthy: assign %q kept %v", assign, kept)
	}
}

func TestLBHealth(t *testing.T) {
	for h, want := range map[string]string{"": "unknown", "healthy healthy": "healthy", "healthy unhealthy": "unhealthy", "healthy unknown": "unknown"} {
		m := map[string]string{}
		for i, v := range strings.Fields(h) {
			m[string(rune('0'+i))] = v
		}
		if got := lbHealth(m); got != want {
			t.Errorf("%q: %s, want %s", h, got, want)
		}
	}
}
