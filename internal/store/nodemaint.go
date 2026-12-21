package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Scheduled node maintenance, flotila/node-maintenance/<id>: a window in
// which a node is drained and ineligible (server/nodemaint.go).
const nodeMaintPrefix = "flotila/node-maintenance/"

// NodeMaint is one maintenance window of a node.
type NodeMaint struct {
	ID       string    `json:"id"`
	Node     string    `json:"node_id"`
	NodeName string    `json:"node_name"`
	Reason   string    `json:"reason,omitempty"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	// Deadline: seconds the drain gives allocations to move before the
	// rest is stopped (0: stop them at once).
	Deadline int       `json:"deadline_seconds"`
	Force    bool      `json:"force,omitempty"` // drain even when no other node can take the work
	By       string    `json:"by"`
	Created  time.Time `json:"created"`
	// Status: scheduled, active (drained, ineligible), ended (eligible
	// again), cancelled (before it started) or failed (it could not start).
	Status  string    `json:"status"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
	EndedBy string    `json:"ended_by,omitempty"` // who ended or cancelled it; "schedule" at its end
	// Applied: Nomad matches Status (drained for active, eligible again
	// for ended). A status change is written first (check-and-set: one
	// replica wins), then applied; one not applied is retried once its
	// lease runs out.
	Applied bool   `json:"applied"`
	Waiting string `json:"waiting,omitempty"` // why a due start waits (an upgrade working on the node)
	Error   string `json:"error,omitempty"`

	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

// Open: scheduled or active (it still holds the node).
func (m *NodeMaint) Open() bool { return m.Status == "scheduled" || m.Status == "active" }

func nodeMaintPath(id string) string { return nodeMaintPrefix + id }

func (s *Store) GetNodeMaint(id string) (*NodeMaint, error) {
	v, _, err := s.c.Variables().Peek(nodeMaintPath(id), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var out NodeMaint
	if err := json.Unmarshal([]byte(v.Items["window"]), &out); err != nil {
		return nil, fmt.Errorf("decode node maintenance %s: %w", id, err)
	}
	out.Index = v.ModifyIndex
	return &out, nil
}

// PutNodeMaint writes it if nobody changed it since it was read (Index;
// 0: it must not exist yet).
func (s *Store) PutNodeMaint(m *NodeMaint) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	rec := &api.Variable{Path: nodeMaintPath(m.ID), Items: api.VariableItems{"window": string(b)}, ModifyIndex: m.Index}
	var out *api.Variable
	if m.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	if err == nil {
		m.Index = out.ModifyIndex
	}
	return err
}

// ListNodeMaint lists every window, by start.
func (s *Store) ListNodeMaint() ([]*NodeMaint, error) {
	metas, _, err := s.c.Variables().PrefixList(nodeMaintPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*NodeMaint{}
	for _, m := range metas {
		id := strings.TrimPrefix(m.Path, nodeMaintPrefix)
		if id == "" || strings.Contains(id, "/") {
			continue
		}
		w, err := s.GetNodeMaint(id)
		if err != nil {
			continue
		}
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out, nil
}

func (s *Store) DeleteNodeMaint(id string) error {
	_, err := s.c.Variables().Delete(nodeMaintPath(id), nil)
	return err
}
