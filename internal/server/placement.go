package server

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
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
	// Databases: new databases without a placement go here.
	Databases bool `json:"databases,omitempty"`
	// Builds: builds run here, unless their project names another pool.
	Builds bool `json:"builds,omitempty"`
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
	if db, err := s.store.DatabasePool(); err == nil {
		get(cmp.Or(db, app.DefaultPool)).Databases = true
	}
	if c, err := s.store.BuildConfig(); err == nil {
		get(cmp.Or(c.Pool, app.DefaultPool)).Builds = true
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

// defaultDBPool places a new database that names no pool in the cluster's
// pool for databases, if one is set.
func (s *Server) defaultDBPool(d *app.Database) error {
	if d.Placement != nil && d.Placement.Pool != "" {
		return nil
	}
	pool, err := s.store.DatabasePool()
	if err == nil && pool != "" {
		d.Placement = &app.Placement{Pool: pool}
	}
	return err
}

// putDatabasePool: PUT /api/cluster/database-pool {pool} (admin): the node
// pool of new databases that name none; "" or "default" turns it off.
// Existing databases stay where their data is.
func (s *Server) putDatabasePool(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Pool string `json:"pool"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if b.Pool == app.DefaultPool {
		b.Pool = ""
	}
	if err := s.checkPools(&app.Placement{Pool: b.Pool}); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutDatabasePool(b.Pool); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.emit(store.Event{Time: time.Now().UTC(), Type: "database_pool_changed", Name: "database-pool", User: who(r).Name, Detail: "new databases go to pool " + cmp.Or(b.Pool, app.DefaultPool)})
	writeJSON(w, map[string]string{"pool": cmp.Or(b.Pool, app.DefaultPool)})
}
