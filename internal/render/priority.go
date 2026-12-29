package render

import (
	"slices"

	"github.com/pipozzz/flotila/internal/app"
)

// Job priorities. With preemption on for service jobs (install.sh), Nomad
// stops running instances of a job at least 10 below one that does not fit
// and places them elsewhere. A database cannot go elsewhere (its data is
// on its node), so it takes the room of apps there. Everything between
// (the platform, backups, apps with volumes of their own) neither makes
// room for a database nor takes an app's.
const (
	PriorityApp      = 50
	PriorityPlatform = 55 // also "priority" in deploy/jobs/*.nomad.hcl
	PriorityData     = 60
)

// appPriority: an app with a volume is bound to its node like a database,
// so it is not the one to make room.
func appPriority(a *app.App) int {
	if slices.ContainsFunc(a.Services, func(sv app.Service) bool { return len(sv.Volumes) > 0 }) {
		return PriorityPlatform
	}
	return PriorityApp
}
