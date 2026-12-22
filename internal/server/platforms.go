package server

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Multi-platform builds (app/platforms.go): an app whose builds name
// source.platforms runs only on nodes of their architectures
// (render.archConstraint). putApp refuses platforms no node of a
// service's pool runs, which would leave the deploy waiting forever;
// a pool an autoscaling group serves is not checked (its servers'
// architecture is known only once they join). The nodes' architectures
// are cached briefly (every save of such an app would read each node),
// and read again before a refusal.

const archCacheTTL = 30 * time.Second

type archCache struct {
	mu    sync.Mutex
	at    time.Time
	pools map[string]map[string]bool // pool -> cpu.arch -> true
}

// poolArchs are the architectures (cpu.arch) of each pool's nodes.
func (s *Server) poolArchs(fresh bool) (map[string]map[string]bool, error) {
	s.archs.mu.Lock()
	defer s.archs.mu.Unlock()
	if !fresh && s.archs.pools != nil && time.Since(s.archs.at) < archCacheTTL {
		return s.archs.pools, nil
	}
	stubs, _, err := s.nomad.Nodes().List(&api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, fmt.Errorf("nomad nodes: %w", err)
	}
	out := map[string]map[string]bool{}
	for _, st := range stubs {
		n, _, err := s.nomad.Nodes().Info(st.ID, &api.QueryOptions{AllowStale: true})
		if err != nil || n.Attributes["cpu.arch"] == "" {
			continue
		}
		pool := cmp.Or(st.NodePool, app.DefaultPool)
		if out[pool] == nil {
			out[pool] = map[string]bool{}
		}
		out[pool][n.Attributes["cpu.arch"]] = true
	}
	s.archs.pools, s.archs.at = out, time.Now()
	return out, nil
}

// checkPlatforms refuses source.platforms none of whose architectures a
// service's pool (or, preferred, the pool or default) has a node of.
func (s *Server) checkPlatforms(a *app.App) error {
	archs := a.Archs()
	if len(archs) == 0 {
		return nil
	}
	scaled := map[string]bool{}
	if gs, err := s.store.ListGroups(); err == nil {
		for _, g := range gs {
			scaled[g.NodePool] = true
		}
	}
	for fresh := false; ; fresh = true {
		have, err := s.poolArchs(fresh)
		if err != nil {
			return fmt.Errorf("source.platforms: %w", err)
		}
		var bad error
		for _, sv := range a.Services {
			if bad = platformRefusal(a, sv, archs, have, scaled); bad != nil {
				break
			}
		}
		if bad == nil || fresh {
			return bad
		}
	}
}

// platformRefusal is the service's refusal (nil: a node of its pools runs
// one of archs, or the pools are unknown).
func platformRefusal(a *app.App, sv app.Service, archs []string, have map[string]map[string]bool, scaled map[string]bool) error {
	pools := []string{app.DefaultPool}
	if p := sv.Placement; p != nil && p.Pool != "" && p.Pool != app.DefaultPool {
		if p.Prefer {
			pools = append(pools, p.Pool)
		} else {
			pools = []string{p.Pool}
		}
	}
	var seen []string
	for _, pool := range pools {
		if scaled[pool] {
			return nil
		}
		for _, ar := range archs {
			if have[pool][ar] {
				return nil
			}
		}
		for ar := range have[pool] {
			if !slices.Contains(seen, ar) {
				seen = append(seen, ar)
			}
		}
	}
	if len(seen) == 0 {
		return nil // no node there at all: checkPools' matter
	}
	slices.Sort(seen)
	hint := ""
	if p := app.PlatformOf(seen[0]); p != "" {
		hint = " (e.g. " + p + ")"
	}
	return fmt.Errorf("service %s: source.platforms %s: no node of pool %s runs them (its nodes are %s); add a platform of those nodes%s or a node of that architecture",
		sv.Name, strings.Join(a.Source.Platforms, ", "), strings.Join(pools, " or "), strings.Join(seen, ", "), hint)
}
