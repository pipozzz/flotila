package app

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Placement says where a service's instances (or a database) run: a Nomad
// node pool (bootstrap.sh --node-pool, autoscaling groups), required or
// only preferred, and how instances spread.
type Placement struct {
	// Pool is a Nomad node pool ("" = the default pool, as before).
	Pool string `json:"pool,omitempty"`
	// Prefer: run in Pool when it has room, else in the default pool.
	Prefer bool `json:"prefer,omitempty"`
	// Spread: "" spreads instances over nodes, "none" does not, any other
	// value is a node meta key (e.g. zone) to spread them over.
	Spread string `json:"spread,omitempty"`
}

// DefaultPool is Nomad's pool of nodes that name none.
const DefaultPool = "default"

var (
	poolRe     = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	metaKeyRe  = regexp.MustCompile(`^[a-zA-Z0-9_]{1,64}$`)
	reservedPl = []string{"all"}
)

// Empty reports whether the placement changes nothing.
func (p *Placement) Empty() bool {
	return p == nil || (p.Pool == "" || p.Pool == DefaultPool && !p.Prefer) && p.Spread == ""
}

// RequiredPool is the pool the placement pins to ("" = none).
func (p *Placement) RequiredPool() string {
	if p == nil || p.Prefer {
		return ""
	}
	return p.Pool
}

func (p *Placement) validate(pre string, spread bool) []error {
	if p == nil {
		return nil
	}
	var errs []error
	if p.Pool != "" && (!poolRe.MatchString(p.Pool) || slices.Contains(reservedPl, p.Pool)) {
		errs = append(errs, fmt.Errorf("%splacement.pool %q: letters, digits, - and _ (not \"all\")", pre, p.Pool))
	}
	if p.Prefer && (p.Pool == "" || p.Pool == DefaultPool) {
		errs = append(errs, fmt.Errorf("%splacement.prefer needs a pool other than default", pre))
	}
	if p.Spread != "" && p.Spread != "none" && !metaKeyRe.MatchString(p.Spread) {
		errs = append(errs, fmt.Errorf("%splacement.spread %q: \"none\" or a node meta key (letters, digits, _)", pre, p.Spread))
	}
	if !spread && p.Spread != "" {
		errs = append(errs, fmt.Errorf("%splacement.spread: databases do not spread (replicas each have their node)", pre))
	}
	return errs
}

// Pools lists the pools a's services name (required or preferred).
func (a *App) Pools() []string {
	var out []string
	for _, sv := range a.Services {
		if p := sv.Placement; p != nil && p.Pool != "" && !slices.Contains(out, p.Pool) {
			out = append(out, p.Pool)
		}
	}
	slices.Sort(out)
	return out
}

// JobPool is the node pool of an app's (or database's) job and whether
// its groups need pool constraints: one required pool for every group is
// Nomad's own pool; anything else runs in "all", narrowed per group.
func JobPool(ps []*Placement) (pool string, perGroup bool) {
	req, plain := map[string]bool{}, false
	for _, p := range ps {
		switch {
		case p == nil || p.Pool == "" || p.Pool == DefaultPool && !p.Prefer:
			plain = true
		case p.Prefer:
			return "all", true
		default:
			req[p.Pool] = true
		}
	}
	if len(req) == 0 {
		return "", false
	}
	if len(req) == 1 && !plain {
		for k := range req {
			return k, false
		}
	}
	return "all", true
}

// PoolRegexp matches a preferred pool or the default one.
func PoolRegexp(pool string) string {
	return "^(" + regexp.QuoteMeta(pool) + "|" + DefaultPool + ")$"
}

// placementText describes a placement for messages.
func (p *Placement) String() string {
	if p == nil {
		return ""
	}
	var parts []string
	if p.Pool != "" {
		w := "pool " + p.Pool
		if p.Prefer {
			w += " (preferred)"
		}
		parts = append(parts, w)
	}
	if p.Spread != "" {
		parts = append(parts, "spread "+p.Spread)
	}
	return strings.Join(parts, ", ")
}

// pools are the node pools a placement may run its instances in: the
// default pool without one, the pool when required, the pool and the
// default one (its fallback) when preferred.
func (p *Placement) pools() []string {
	switch {
	case p == nil || p.Pool == "" || p.Pool == DefaultPool:
		return []string{DefaultPool}
	case p.Prefer:
		return []string{p.Pool, DefaultPool}
	}
	return []string{p.Pool}
}

// PoolNames are the pools p allows, in order of preference.
func (p *Placement) PoolNames() []string { return p.pools() }

// BatchPool is the pool an app's cron jobs, release command and one-off
// runs run in (render.batchPool): the pool all its services require,
// else the default pool.
func (a *App) BatchPool() string {
	ps := make([]*Placement, len(a.Services))
	for i := range a.Services {
		ps[i] = a.Services[i].Placement
	}
	if pool, perGroup := JobPool(ps); pool != "" && !perGroup {
		return pool
	}
	return DefaultPool
}
