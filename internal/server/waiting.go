package server

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// Platform jobs that run once (builds, backups, restores) wait in Nomad
// while no node has room for them. On a small server that can be for good,
// so what waits says why, and a build asks for no more memory than some
// node has free.

// waitingAfter: a job this young is still being placed; not a word yet.
const waitingAfter = 5 * time.Second

// waitsForRoom says why a job of flotila-system has no instance yet: ""
// when it has one, is new, or Nomad cannot be read.
func (s *Server) waitsForRoom(id string) string {
	q := &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true}
	job, _, err := s.nomad.Jobs().Info(id, q)
	if err != nil || job.SubmitTime == nil || time.Since(time.Unix(0, *job.SubmitTime)) < waitingAfter {
		return ""
	}
	evals, _, err := s.nomad.Jobs().Evaluations(id, &api.QueryOptions{Namespace: render.SystemNamespace, AllowStale: true})
	if err != nil {
		return ""
	}
	return waitingReason(job, evals)
}

func waitingReason(job *api.Job, evals []*api.Evaluation) string {
	e := &explanation{}
	if !blockedPlacement(e, job, evals) {
		return ""
	}
	_, why, _ := strings.Cut(e.Reason, ": ")
	r := groupResources(job, e.Service, "")
	cpu, mem := groupNeeds(findGroup(job, e.Service))
	if cpu > 0 {
		why += fmt.Sprintf("; it needs %s of memory and %d MHz of CPU", app.FmtMB(int64(mem)), cpu)
	} else if r.total != "" {
		why += "; it needs " + r.total
	}
	return "waiting for room on a node (" + why + "): it starts by itself once something is scaled down or a node is added"
}

// groupNeeds is what a node must have free for the group, as Nomad sizes
// it: of the phases that run after one another (before, main, after) the
// largest counts.
func groupNeeds(g *api.TaskGroup) (cpu, mem int) {
	if g == nil {
		return 0, 0
	}
	var main, pre, post [2]int
	for _, t := range g.Tasks {
		if t.Resources == nil || t.Resources.CPU == nil || t.Resources.MemoryMB == nil {
			continue
		}
		to := &main
		switch lc := t.Lifecycle; {
		case lc == nil || lc.Sidecar:
		case lc.Hook == api.TaskLifecycleHookPrestart:
			to = &pre
		case lc.Hook == api.TaskLifecycleHookPoststop:
			to = &post
		}
		to[0], to[1] = to[0]+*t.Resources.CPU, to[1]+*t.Resources.MemoryMB
	}
	return max(main[0], pre[0], post[0]), max(main[1], pre[1], post[1])
}

// sizeBuild fits a build's reservation to the room there is: a 4 GB server
// running the platform has about 1 GB free, and a build that reserves the
// full 2 GiB would wait there for good. The build may still use up to
// render.BuildMemoryMB (its hard limit).
func (s *Server) sizeBuild(job *api.Job, onArchs []string) {
	pool := app.DefaultPool
	if job.NodePool != nil && *job.NodePool != "" {
		pool = *job.NodePool
	}
	snap, err := s.capacitySnapshot(context.Background(), true)
	if err != nil {
		slog.Warn("builds: free resources not read", "err", err)
		return
	}
	full := app.CapDemand{CPU: render.BuildCPU, MemoryMB: render.BuildMemoryMB}
	nodes := snap.nodesFor("", false)
	if len(onArchs) > 0 {
		archs := s.nodeArchs()
		nodes = slices.DeleteFunc(nodes, func(n app.CapNode) bool { return !slices.Contains(onArchs, archs[n.ID].arch) })
	}
	cpu, mem := buildSize(nodes, pool, snap.grows(pool, full) != "")
	render.SizeBuild(job, cpu, mem)
}

// buildSize is a build's reservation: the full one where it fits, else the
// memory of the node with the most of it free (in steps of 64 MiB, at least
// BuildMinMemoryMB). grows: a node is added for a full one that waits.
func buildSize(nodes []app.CapNode, pool string, grows bool) (cpu, mem int) {
	nodes = slices.DeleteFunc(slices.Clone(nodes), func(n app.CapNode) bool { return n.Pool != pool || n.CPU < render.BuildMinCPU })
	var best app.CapNode
	for _, n := range nodes {
		if n.CPU >= render.BuildCPU && n.MemoryMB >= render.BuildMemoryMB {
			return render.BuildCPU, render.BuildMemoryMB
		}
		if n.MemoryMB > best.MemoryMB {
			best = n
		}
	}
	switch {
	case grows:
		return render.BuildCPU, render.BuildMemoryMB
	case best.MemoryMB < render.BuildMinMemoryMB: // none has room: the least, so it waits for less
		return render.BuildMinCPU, render.BuildMinMemoryMB
	}
	return int(min(best.CPU, render.BuildCPU)), int(min(best.MemoryMB/64*64, render.BuildMemoryMB))
}
