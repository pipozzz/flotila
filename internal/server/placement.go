package server

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Placement (app.Placement): services and databases name a Nomad node
// pool; render/placement.go turns it into the job's pool and constraints.

// checkPools refuses a required pool no node and no autoscaling group
// serves (the job would wait forever); a preferred one falls back.
func (s *Server) checkPools(ps ...*app.Placement) error {
	var have map[string]bool
	for _, p := range ps {
		pool := p.RequiredPool()
		if pool == "" || pool == app.DefaultPool {
			continue
		}
		if have == nil {
			var err error
			if have, err = s.poolsServed(); err != nil {
				return err
			}
		}
		if !have[pool] {
			return fmt.Errorf("placement: no node in pool %q (add one on the Cluster page, or an autoscaling group for it; or prefer the pool instead)", pool)
		}
	}
	return nil
}

// poolsServed are the pools with a node or an autoscaling group.
func (s *Server) poolsServed() (map[string]bool, error) {
	nodes, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	have := map[string]bool{app.DefaultPool: true}
	for _, n := range nodes {
		have[cmp.Or(n.NodePool, app.DefaultPool)] = true
	}
	if gs, err := s.store.ListGroups(); err == nil {
		for _, g := range gs {
			have[g.NodePool] = true
		}
	}
	return have, nil
}

type poolView struct {
	Name   string `json:"name"`
	Nodes  int    `json:"nodes"`
	Ready  int    `json:"ready"`
	Groups int    `json:"autoscaling_groups,omitempty"`
	// Archs: its nodes' architectures (cpu.arch), for source.platforms.
	Archs []string `json:"archs,omitempty"`
}

// listPools: GET /api/pools → node pools with their nodes (for the
// placement pickers; every role).
func (s *Server) listPools(w http.ResponseWriter, r *http.Request) {
	nodes, _, err := s.nomad.Nodes().List((&api.QueryOptions{AllowStale: true}).WithContext(r.Context()))
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	by := map[string]*poolView{app.DefaultPool: {Name: app.DefaultPool}}
	get := func(n string) *poolView {
		if by[n] == nil {
			by[n] = &poolView{Name: n}
		}
		return by[n]
	}
	for _, n := range nodes {
		p := get(cmp.Or(n.NodePool, app.DefaultPool))
		p.Nodes++
		if n.Status == "ready" && n.SchedulingEligibility == "eligible" && !n.Drain {
			p.Ready++
		}
	}
	if gs, err := s.store.ListGroups(); err == nil {
		for _, g := range gs {
			get(g.NodePool).Groups++
		}
	}
	if archs, err := s.poolArchs(false); err == nil {
		for pool, as := range archs {
			p := get(pool)
			p.Archs = slices.Sorted(maps.Keys(as))
		}
	}
	out := []poolView{}
	for _, p := range by {
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b poolView) int {
		if (a.Name == app.DefaultPool) != (b.Name == app.DefaultPool) {
			if a.Name == app.DefaultPool {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	writeJSON(w, out)
}
