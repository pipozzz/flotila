package server

import (
	"reflect"
	"testing"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

func TestParseUpgradeTables(t *testing.T) {
	out := "flotila: copying a into b\nflotila: table 3 3 public.t\nflotila: table 0 - odd name\nnoise\nflotila: check failed"
	want := []app.TableCheck{{Name: "public.t", Source: 3, Target: 3}, {Name: "odd name", Source: 0, Target: -1}}
	if got := parseUpgradeTables(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestStartsFailed(t *testing.T) {
	for _, c := range []struct {
		status []string
		want   bool
	}{
		{nil, false},
		{[]string{"failed"}, false},
		{[]string{"failed", "failed"}, true},
		{[]string{"pending", "failed", "failed"}, false},
		{[]string{"running", "failed", "failed"}, false},
	} {
		var allocs []*api.AllocationListStub
		for _, s := range c.status {
			allocs = append(allocs, &api.AllocationListStub{ClientStatus: s})
		}
		if got := startsFailed(allocs); got != c.want {
			t.Errorf("%v: %v", c.status, got)
		}
	}
}
