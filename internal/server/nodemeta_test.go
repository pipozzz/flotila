package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
)

func strp(s string) *string { return &s }

func TestNodeMetaView(t *testing.T) {
	m := &api.NodeMetaResponse{
		Meta:    map[string]string{"zone": "b", "flotila_edge": "true", "rack": "r1", "connect.log_level": "info"},
		Static:  map[string]string{"zone": "a", "flotila_edge": "true", "connect.log_level": "info", "gone": "x"},
		Dynamic: map[string]*string{"zone": strp("b"), "rack": strp("r1"), "gone": nil, "old": nil},
	}
	v := nodeMetaViewOf(&api.Node{ID: "n1", Name: "node-1"}, m)
	keys := []string{}
	by := map[string]nodeMetaEntry{}
	for _, e := range v.Entries {
		keys = append(keys, e.Key)
		by[e.Key] = e
	}
	if !slices.Equal(keys, []string{"connect.log_level", "flotila_edge", "gone", "rack", "zone"}) {
		t.Fatalf("keys %v (an API key removed without a config value is not listed)", keys)
	}
	if e := by["zone"]; e.Source != "api" || e.Value != "b" || e.Overrides == nil || *e.Overrides != "a" {
		t.Errorf("zone %+v", e)
	}
	if e := by["gone"]; !e.Removed || e.Value != "x" || e.Source != "config" {
		t.Errorf("gone %+v", e)
	}
	if e := by["flotila_edge"]; !e.Reserved || e.Source != "config" || e.Value != "true" {
		t.Errorf("flotila_edge %+v", e)
	}
	if e := by["rack"]; e.Source != "api" || e.Overrides != nil || e.Reserved {
		t.Errorf("rack %+v", e)
	}
	if !by["connect.log_level"].Reserved {
		t.Error("connect. keys are reserved")
	}
}

func TestCheckNodeMetaPatch(t *testing.T) {
	cur := &api.NodeMetaResponse{Meta: map[string]string{"zone": "a", "flotila_public_ip": "1.2.3.4", "connect.log_level": "info"}}
	bad := []struct {
		p    nodeMetaPatch
		want string
	}{
		{nodeMetaPatch{}, "nothing to change"},
		{nodeMetaPatch{Set: map[string]string{"rack.a": "x"}}, "letters, digits"},
		{nodeMetaPatch{Set: map[string]string{"rack": strings.Repeat("x", 513)}}, "longer"},
		{nodeMetaPatch{Set: map[string]string{"rack": "a\nb"}}, "control"},
		{nodeMetaPatch{Set: map[string]string{"zone": "b"}, Unset: []string{"zone"}}, "both"},
		{nodeMetaPatch{Unset: []string{"rack"}}, "no such key"},
		{nodeMetaPatch{Unset: []string{"zone", "zone"}}, "twice"},
		{nodeMetaPatch{Unset: []string{"a b"}}, "not a node meta key"},
	}
	for _, c := range bad {
		if _, err := checkNodeMetaPatch(c.p, cur); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.p, err, c.want)
		}
	}
	res, err := checkNodeMetaPatch(nodeMetaPatch{Set: map[string]string{"rack": "r1", "flotila_edge": "true"}, Unset: []string{"connect.log_level", "zone"}}, cur)
	if err != nil || !slices.Equal(res, []string{"connect.log_level", "flotila_edge"}) {
		t.Errorf("reserved %v %v", res, err)
	}
	if res, err := checkNodeMetaPatch(nodeMetaPatch{Set: map[string]string{"rack": ""}}, cur); err != nil || len(res) != 0 {
		t.Errorf("an empty value is fine: %v %v", res, err)
	}
}

func TestNodeMetaChanges(t *testing.T) {
	got := nodeMetaChanges(nodeMetaPatch{Set: map[string]string{"zone": "b", "rack": "r1", "same": "x"}, Unset: []string{"z2", "a1"}},
		map[string]string{"zone": "a", "same": "x"})
	if want := "set rack=r1, zone=b (was a); removed a1, z2"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got := nodeMetaChanges(nodeMetaPatch{Set: map[string]string{"same": "x"}}, map[string]string{"same": "x"}); got != "" {
		t.Errorf("no change: %q", got)
	}
}
