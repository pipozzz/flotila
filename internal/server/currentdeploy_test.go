package server

import (
	"reflect"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

func TestCurrentDeploy(t *testing.T) {
	rec := func(vs ...uint64) (rs []*store.Deploy) {
		for _, v := range vs {
			rs = append(rs, &store.Deploy{JobVersion: v})
		}
		return rs
	}
	// The stable mark of versions 0, 1, ...
	jobs := func(stable ...bool) (out []*api.Job) {
		for i, s := range stable {
			v := uint64(i)
			out = append([]*api.Job{{Version: &v, Stable: &s}}, out...)
		}
		return out
	}
	failedAt := func(v uint64) []*api.Deployment {
		return []*api.Deployment{{JobVersion: v, Status: api.DeploymentStatusFailed}}
	}
	for name, c := range map[string]struct {
		rs       []*store.Deploy
		versions []*api.Job
		deps     []*api.Deployment
		current  int
		failed   []int
	}{
		"healthy":                     {rec(0, 1), jobs(true, true), nil, 1, nil},
		"rolling out":                 {rec(0, 1), jobs(true, false), nil, 1, nil},
		"failed, not reverted yet":    {rec(0, 1), jobs(true, false), failedAt(1), 0, []int{1}},
		"reverted":                    {rec(0, 1), jobs(true, false, false), failedAt(1), 0, []int{1}},
		"reverted long ago":           {rec(0, 1), jobs(true, false, true), nil, 0, []int{1}},
		"a deploy after the failed":   {rec(0, 1, 3), jobs(true, false, true, true), nil, 2, []int{1}},
		"replaced before it was done": {rec(0, 1, 2), jobs(true, false, true), nil, 2, nil},
		"registered again":            {rec(0), jobs(true, true), nil, 0, nil},
		"the first failed":            {rec(0), jobs(false), failedAt(0), -1, []int{0}},
		"never stable (every node)":   {rec(0, 1), jobs(false, false, false), nil, 1, nil},
		"a job made again":            {rec(5, 6, 0), jobs(true), nil, 2, nil},
		"no job":                      {rec(0), nil, nil, -1, nil},
	} {
		if cur, failed := currentDeploy(c.rs, c.versions, c.deps); cur != c.current || !reflect.DeepEqual(failed, c.failed) {
			t.Errorf("%s: current %d, failed %v", name, cur, failed)
		}
	}
}
