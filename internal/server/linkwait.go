package server

import (
	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// startingLinks names the app's linked databases whose job is still
// starting: registered and not stopped, without a running allocation
// that is healthy (#622). The app's services wait for them
// (app.WaitLinks), because the link's template renders once and then only
// on a change: rendered before the database's Consul service exists, the
// task would start without the link's variables. A database that is gone,
// stopped or unreadable is not waited for (the deploy behaves as before).
func (s *Server) startingLinks(a *app.App) []string {
	var out []string
	for _, l := range a.Databases {
		if s.dbStarting(l.DB) {
			out = append(out, app.DBName(l.DB))
		}
	}
	return out
}

// dbStarting reports whether job id is registered, not stopped and has
// no healthy running allocation yet.
func (s *Server) dbStarting(id string) bool {
	job, _, err := s.nomad.Jobs().Info(id, nil)
	if err != nil || job == nil || (job.Stop != nil && *job.Stop) {
		return false
	}
	allocs, _, err := s.nomad.Jobs().Allocations(id, false, nil)
	if err != nil {
		return false
	}
	return !anyHealthy(allocs)
}

// anyHealthy: a running allocation whose deployment health is known good
// (or that is not part of a deployment).
func anyHealthy(allocs []*api.AllocationListStub) bool {
	for _, al := range allocs {
		if al.ClientStatus != api.AllocClientStatusRunning || al.DesiredStatus != api.AllocDesiredStatusRun {
			continue
		}
		ds := al.DeploymentStatus
		if ds == nil || (ds.Healthy != nil && *ds.Healthy) {
			return true
		}
	}
	return false
}
