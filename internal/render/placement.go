package render

import (
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Placement (app.Placement): node pools are Nomad's own. A job whose
// groups all require one pool runs in that pool; any other mix runs in
// "all" with a constraint per group (a group without a pool stays in the
// default pool), a preferred pool being an affinity within "that pool or
// default".

// placeJob sets the job's pool and its groups' pool constraints; ps holds
// each group's placement, in the order of job.TaskGroups.
func placeJob(job *api.Job, ps []*app.Placement) {
	pool, perGroup := app.JobPool(ps)
	if pool == "" {
		return
	}
	job.NodePool = ptr(pool)
	var names []string
	for _, p := range ps {
		if p != nil && p.Pool != "" && !strings.Contains(","+strings.Join(names, ",")+",", ","+p.Pool+",") {
			names = append(names, p.Pool)
		}
	}
	setPools(job, strings.Join(names, ","))
	if !perGroup {
		return
	}
	for i, tg := range job.TaskGroups {
		var p *app.Placement
		if i < len(ps) {
			p = ps[i]
		}
		placeGroup(tg, p)
	}
}

// setPools notes the pools a job names ("": none): autoscaling groups count
// blocked evaluations per pool.
func setPools(job *api.Job, pools string) {
	if pools == "" {
		delete(job.Meta, "flotila.pools")
		return
	}
	if job.Meta == nil {
		job.Meta = map[string]string{}
	}
	job.Meta["flotila.pools"] = pools
}

// placeGroup keeps a group of a job in pool "all" in p's pool.
func placeGroup(tg *api.TaskGroup, p *app.Placement) {
	switch {
	case p == nil || p.Pool == "" || p.Pool == app.DefaultPool && !p.Prefer:
		tg.Constraints = append(tg.Constraints, &api.Constraint{LTarget: "${node.pool}", Operand: "=", RTarget: app.DefaultPool})
	case p.Prefer:
		tg.Constraints = append(tg.Constraints, &api.Constraint{LTarget: "${node.pool}", Operand: "regexp", RTarget: app.PoolRegexp(p.Pool)})
		tg.Affinities = append(tg.Affinities, &api.Affinity{LTarget: "${node.pool}", Operand: "=", RTarget: p.Pool, Weight: ptr[int8](100)})
	default:
		tg.Constraints = append(tg.Constraints, &api.Constraint{LTarget: "${node.pool}", Operand: "=", RTarget: p.Pool})
	}
}

// spreads is how a service's instances spread over nodes.
func spreads(p *app.Placement) []*api.Spread {
	node := &api.Spread{Attribute: "${node.unique.id}", Weight: ptr[int8](100)}
	switch {
	case p == nil || p.Spread == "":
		return []*api.Spread{node}
	case p.Spread == "none":
		return nil
	default:
		node.Weight = ptr[int8](30)
		return []*api.Spread{{Attribute: "${meta." + p.Spread + "}", Weight: ptr[int8](70)}, node}
	}
}

// archConstraint keeps a group on nodes of an architecture the app's
// image was built for (app/platforms.go); nil: any.
func archConstraint(a *app.App) *api.Constraint { return archsConstraint(a.Archs()) }

func archsConstraint(archs []string) *api.Constraint {
	switch len(archs) {
	case 0:
		return nil
	case 1:
		return &api.Constraint{LTarget: "${attr.cpu.arch}", Operand: "=", RTarget: archs[0]}
	}
	return &api.Constraint{LTarget: "${attr.cpu.arch}", Operand: "regexp", RTarget: "^(" + strings.Join(archs, "|") + ")$"}
}

// batchPool puts an app's one-off jobs (cron, release, runs) in the pool
// all its services require, if there is one, and on nodes of the image's
// architectures.
func batchPool(job *api.Job, a *app.App) {
	if c := archConstraint(a); c != nil {
		job.Constraints = append(job.Constraints, c)
	}
	ps := make([]*app.Placement, len(a.Services))
	for i := range a.Services {
		ps[i] = a.Services[i].Placement
	}
	if pool, perGroup := app.JobPool(ps); pool != "" && !perGroup {
		job.NodePool = ptr(pool)
	}
}
