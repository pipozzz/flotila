package server

import (
	"cmp"
	"slices"

	"github.com/pipozzz/flotila/internal/app"
)

// poolUse is an app or database of a node pool: it names the pool in its
// placement (or names none: the default pool), or has instances there.
type poolUse struct {
	Kind      string `json:"kind"` // app | database
	ID        string `json:"id"`
	Instances int    `json:"instances"` // running or starting on the pool's nodes
	// Requires: runs only in this pool (never set for the default pool).
	Requires bool `json:"requires,omitempty"`
}

// addPoolUse fills UsedBy, adding the pools that are only named in a
// placement: without a node nothing that requires them can start.
func addPoolUse(pools []poolCapacity, snap *capSnapshot, apps []*app.App, dbs []*app.Database) []poolCapacity {
	uses := map[string][]poolUse{}
	add := func(kind, id string, ps []*app.Placement) {
		by := map[string]*poolUse{}
		get := func(pool string) *poolUse {
			if by[pool] == nil {
				by[pool] = &poolUse{Kind: kind, ID: id}
			}
			return by[pool]
		}
		for _, p := range ps {
			u := get(p.PoolNames()[0])
			if r := p.RequiredPool(); r != "" && r != app.DefaultPool {
				u.Requires = true
			}
		}
		for _, al := range snap.Jobs[id] {
			if pool := snap.NodePools[al.Node]; pool != "" {
				get(pool).Instances++
			}
		}
		for pool, u := range by {
			uses[pool] = append(uses[pool], *u)
		}
	}
	for _, a := range apps {
		if a == nil {
			continue
		}
		ps := make([]*app.Placement, len(a.Services))
		for i := range a.Services {
			ps[i] = a.Services[i].Placement
		}
		add("app", a.ID, ps)
	}
	for _, d := range dbs {
		if d != nil {
			add("database", d.ID, []*app.Placement{d.Placement})
		}
	}
	for pool := range uses {
		if !slices.ContainsFunc(pools, func(p poolCapacity) bool { return p.Pool == pool }) {
			pools = append(pools, poolCapacity{Pool: pool})
		}
	}
	for i := range pools {
		us := uses[pools[i].Pool]
		slices.SortFunc(us, func(a, b poolUse) int { return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID)) })
		pools[i].UsedBy = us
	}
	sortPools(pools)
	return pools
}
