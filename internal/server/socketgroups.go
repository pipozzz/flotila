package server

import (
	"log/slog"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/render"
)

// The system jobs that read the Docker socket (the log collector, CrowdSec's
// agents) have a group per mode: *-docker-volume on nodes bootstrap.sh set
// up again (node meta flotila_docker_volume), a bind mount of the socket on
// the others (render/volumealias.go). When a node's meta changes, Nomad
// places the new group there but leaves the other group's allocation
// running although its constraint no longer holds (only a new job version
// checks it again): two collectors on the node (every line stored twice),
// two agents, and an old one whose next restart fails without bind mounts
// (#639). The re-render loop stops such an allocation once the node runs
// the right group, so nothing is left without one.
var socketJobs = []string{render.LogCollectorJob, render.CrowdSecAgentJob}

const socketVolumeSuffix = "-docker-volume"

// straySocketAllocs returns the IDs of allocations to stop among a job's:
// running ones of the group a node's mode does not choose, on nodes that
// run the job's group of their mode. viaVolume reports a node's mode.
func straySocketAllocs(allocs []*api.AllocationListStub, viaVolume func(nodeID string) (bool, bool)) []*api.AllocationListStub {
	live := func(a *api.AllocationListStub) bool {
		return a.DesiredStatus == api.AllocDesiredStatusRun && (a.ClientStatus == api.AllocClientStatusRunning || a.ClientStatus == api.AllocClientStatusPending)
	}
	type key struct {
		node string
		vol  bool
	}
	running := map[key]bool{}
	for _, a := range allocs {
		if live(a) && a.ClientStatus == api.AllocClientStatusRunning {
			running[key{a.NodeID, strings.HasSuffix(a.TaskGroup, socketVolumeSuffix)}] = true
		}
	}
	var out []*api.AllocationListStub
	for _, a := range allocs {
		if !live(a) {
			continue
		}
		vol := strings.HasSuffix(a.TaskGroup, socketVolumeSuffix)
		want, ok := viaVolume(a.NodeID)
		if !ok || want == vol || !running[key{a.NodeID, want}] {
			continue
		}
		out = append(out, a)
	}
	return out
}

// stopStraySocketAllocs stops the allocations straySocketAllocs finds in
// each socket job. Best effort: logged, tried again on the next tick.
func (s *Server) stopStraySocketAllocs() {
	if s.writable() != nil {
		return
	}
	q := &api.QueryOptions{Namespace: render.SystemNamespace}
	modes := map[string]*bool{}
	viaVolume := func(id string) (bool, bool) {
		if m, ok := modes[id]; ok {
			return m != nil && *m, m != nil
		}
		n, _, err := s.nomad.Nodes().Info(id, &api.QueryOptions{AllowStale: true})
		if err != nil || n == nil {
			modes[id] = nil
			return false, false
		}
		v := n.Meta[render.DockerVolumeMeta] == "true"
		modes[id] = &v
		return v, true
	}
	for _, job := range socketJobs {
		allocs, _, err := s.nomad.Jobs().Allocations(job, false, q)
		if err != nil {
			if !isNotFound(err) {
				slog.Warn("socket groups: allocations", "job", job, "err", err)
			}
			continue
		}
		for _, a := range straySocketAllocs(allocs, viaVolume) {
			if _, err := s.nomad.Allocations().Stop(&api.Allocation{ID: a.ID, Namespace: render.SystemNamespace}, q); err != nil {
				slog.Warn("socket groups: stop", "job", job, "alloc", a.ID, "err", err)
				continue
			}
			slog.Info("socket groups: stopped an allocation of the other mode", "job", job, "group", a.TaskGroup, "node", a.NodeName, "alloc", a.ID)
		}
	}
}
