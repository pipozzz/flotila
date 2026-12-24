package server

import (
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Global apps (app/global.go): the app's job is a Nomad system job under
// the app's ID, so status, logs, exec, explain, deploy history, pause,
// trash and delete find it as they find a replicated app's job. What
// differs: its instance count is the number of eligible nodes, and a
// switch between replicated and global changes the job's type, which
// Nomad does not allow in place (registerApp purges the old job first).

// setGlobalNodes fills a global app's GlobalNodes: the ready nodes of
// each service's pool (the cached node list, nodeDeviceList), for its
// quota, the app list's desired count and live usage.
func (s *Server) setGlobalNodes(a *app.App) {
	if a == nil || !a.Global() {
		return
	}
	nodes, err := s.nodeDeviceList(false)
	if err != nil {
		return // counted as one instance each
	}
	a.GlobalNodes = map[string]int{}
	for _, sv := range a.Services {
		pool, n := poolOf(sv.Placement), 0
		for _, nd := range nodes {
			if nd.Pool == pool {
				n++
			}
		}
		a.GlobalNodes[sv.Name] = n
	}
}

// jobTypeOf is the Nomad job type an app renders to.
func jobTypeOf(a *app.App) string {
	if a.Global() {
		return api.JobTypeSystem
	}
	return api.JobTypeService
}

// switchJobType purges the app's job when it runs as the other type
// (cur: the job as Nomad has it, nil: none): its instances stop before
// the new job's start. It reports whether the job was purged.
func (s *Server) switchJobType(a *app.App, cur *api.Job) (bool, error) {
	if cur == nil || cur.Type == nil || *cur.Type == jobTypeOf(a) {
		return false, nil
	}
	return true, s.purgeJob(a.ID, nil)
}
