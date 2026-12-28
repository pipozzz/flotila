package server

import (
	"context"
	"log/slog"
	"os"
	"time"

	"github.com/hashicorp/nomad/api"
)

// The first node runs both replicas of the control plane, and Nomad never
// moves a running instance when other nodes join: losing that node would
// take the UI and every change with it until Nomad starts them elsewhere.
// This loop stops one replica in that case; the job's spread puts the new
// one on another node.

const (
	cpSpreadSettled = 5 * time.Minute // both replicas run this long first
	cpSpreadPause   = time.Hour       // and it is tried once in this time
)

// SpreadReplicas keeps the control plane's replicas on more than one node.
func (s *Server) SpreadReplicas(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("control-plane-spread", func() { s.spreadReplicasOnce(time.Now().UTC()) })
		}
	}
}

func (s *Server) spreadReplicasOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	allocs, _, err := s.nomad.Jobs().Allocations("flotila", false, nil)
	if err != nil {
		if !isNotFound(err) {
			slog.Warn("control plane spread: allocations", "err", err)
		}
		return
	}
	stop := crowdedReplica(allocs, os.Getenv("NOMAD_ALLOC_ID"), now)
	if stop == nil || s.roomiestNode(func(id string) bool { return id != stop.NodeID }) == "" {
		return
	}
	// Held for the whole pause: a replacement that lands on the same node
	// (no room elsewhere) is not stopped over and over.
	if held, err := s.store.TakeCPSpreadLease(stop.ID, now, now.Add(cpSpreadPause)); err != nil || !held {
		return
	}
	if _, err := s.nomad.Allocations().Stop(&api.Allocation{ID: stop.ID}, nil); err != nil {
		slog.Warn("control plane spread: stopping a replica", "alloc", stop.ID, "err", err)
		return
	}
	slog.Info("control plane spread: every replica ran on one node, moving one", "alloc", stop.ID, "node", stop.NodeName)
}

// crowdedReplica is the replica to stop when all of them (two or more, one
// version, settled) run on one node; not self, which asks. nil: nothing.
func crowdedReplica(allocs []*api.AllocationListStub, self string, now time.Time) *api.AllocationListStub {
	var stop, first *api.AllocationListStub
	n := 0
	for _, a := range allocs {
		if a.DesiredStatus != api.AllocDesiredStatusRun ||
			a.ClientStatus != api.AllocClientStatusRunning && a.ClientStatus != api.AllocClientStatusPending {
			continue
		}
		if first == nil {
			first = a
		}
		if a.ClientStatus != api.AllocClientStatusRunning || a.NodeID != first.NodeID || a.JobVersion != first.JobVersion ||
			now.Sub(time.Unix(0, a.CreateTime)) < cpSpreadSettled {
			return nil
		}
		n++
		if a.ID != self {
			stop = a
		}
	}
	if n < 2 {
		return nil
	}
	return stop
}
