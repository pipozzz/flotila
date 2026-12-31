package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// The last rebalance of the cluster (server/rebalance.go): its moves are
// carried out one after the other by whichever replica holds the lease.
const (
	rebalancePath      = "flotila/cluster/rebalance"
	rebalanceLeasePath = "flotila/cluster/rebalance-lease"
)

// RebalanceStep is the move of one instance to another node.
type RebalanceStep struct {
	ID        string `json:"id"` // the allocation that moves
	Namespace string `json:"namespace"`
	Job       string `json:"job"`
	Group     string `json:"group"`
	App       string `json:"app,omitempty"` // empty: one of flotila's own services
	Label     string `json:"label"`
	From      string `json:"from_id"`
	FromName  string `json:"from"`
	To        string `json:"to"` // where it likely goes, then where it went
	// How: "redeploy" (the new instance starts first), "stop" (other
	// instances serve meanwhile) or "data" (stops, its local disk is copied).
	How      string `json:"how"`
	CPU      int64  `json:"cpu"`
	MemoryMB int64  `json:"memory_mb"`

	Status  string    `json:"status"` // pending, moving, done, skipped, failed, cancelled
	Detail  string    `json:"detail,omitempty"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
	Version uint64    `json:"version,omitempty"` // the job's before a redeploy
}

type Rebalance struct {
	By       string          `json:"by"`
	Started  time.Time       `json:"started"`
	Ended    time.Time       `json:"ended,omitzero"`
	Status   string          `json:"status"` // running, done, failed, stopped
	Stopping bool            `json:"stopping,omitempty"`
	Steps    []RebalanceStep `json:"steps"`
	// Cordoned: the node made ineligible for the move under way, so that
	// nothing comes back to it; written before, cleared after.
	Cordoned string `json:"cordoned,omitempty"`

	Index uint64 `json:"-"`
}

// GetRebalance reads the last one from the leader, nil without one.
func (s *Store) GetRebalance() (*Rebalance, error) {
	v, _, err := s.c.Variables().Peek(rebalancePath, nil)
	if err != nil || v == nil {
		return nil, err
	}
	var r Rebalance
	if err := json.Unmarshal([]byte(v.Items["run"]), &r); err != nil {
		return nil, fmt.Errorf("decode rebalance: %w", err)
	}
	r.Index = v.ModifyIndex
	return &r, nil
}

// PutRebalance writes it if nobody changed it since it was read (Index).
func (s *Store) PutRebalance(r *Rebalance) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	out, _, err := s.c.Variables().CheckedUpdate(&api.Variable{Path: rebalancePath, ModifyIndex: r.Index, Items: api.VariableItems{"run": string(b)}}, nil)
	if err == nil {
		r.Index = out.ModifyIndex
	}
	return err
}

func (s *Store) TakeRebalanceLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(rebalanceLeasePath, owner, now, until)
}
