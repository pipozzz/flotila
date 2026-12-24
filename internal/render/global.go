package render

import (
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Global apps (app/global.go): the app's job is a Nomad system job, one
// instance of each service on every eligible node of its pool. The groups
// are rendered like a replicated service's (env, links, files, sidecars,
// checks, the edge's tags), then globalGroup takes off what a system job
// has not: a count, spreads, scaling, canaries.

// NowhereNode is a node ID no node has: a global service that must not
// run (the app paused) gets a constraint on it, which stops its
// instances on every node while the job stays registered (a system job
// has no count to set to 0).
const NowhereNode = "flotila-nowhere"

func globalGroup(a *app.App, sv *app.Service, tg *api.TaskGroup) {
	tg.Count = ptr(1)
	tg.Spreads, tg.Affinities, tg.Scaling = nil, nil, nil
	if tg.Update != nil {
		// Node by node; no canary, no auto-revert (system jobs have
		// neither).
		tg.Update.Canary, tg.Update.AutoPromote, tg.Update.AutoRevert = ptr(0), ptr(false), ptr(false)
	}
	if a.IsPaused() || a.Asleep(sv.Name) || a.RestoringService(sv.Name) {
		tg.Constraints = append(tg.Constraints, &api.Constraint{LTarget: "${node.unique.id}", Operand: "=", RTarget: NowhereNode})
	}
}
