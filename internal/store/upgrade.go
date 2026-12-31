package store

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Rolling upgrades. The node agent bootstrap.sh installs on every node
// polls flotila/cluster/ops/<node id> for an operation and reports in
// flotila/cluster/agents/<node id>; the control plane walks the nodes of an
// Upgrade one at a time.
const (
	upgradePath  = "flotila/cluster/upgrade"
	nodeOpPrefix = "flotila/cluster/ops/"
	agentPrefix  = "flotila/cluster/agents/"
)

// Upgrade is one rolling upgrade of the cluster.
type Upgrade struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`              // hashicorp (Nomad/Consul packages) or flotila (bootstrap.sh of a release)
	Nomad   string `json:"nomad,omitempty"`   // hashicorp: target versions (empty: keep)
	Consul  string `json:"consul,omitempty"`  //
	Version string `json:"version,omitempty"` // flotila: release

	State    string        `json:"state"` // running, failed, cancelled, done
	Cancel   bool          `json:"cancel,omitempty"`
	Error    string        `json:"error,omitempty"`
	By       string        `json:"by,omitempty"`
	Started  time.Time     `json:"started"`
	Finished time.Time     `json:"finished,omitzero"`
	Steps    []UpgradeStep `json:"steps"`

	Owner      string    `json:"-"`
	LeaseUntil time.Time `json:"-"`
	Index      uint64    `json:"-"`
}

// UpgradeStep is one node of an Upgrade.
type UpgradeStep struct {
	Node     string    `json:"node_id"`
	Name     string    `json:"name"`
	Server   bool      `json:"server,omitempty"`
	First    bool      `json:"first,omitempty"` // the node bootstrap.sh made the cluster on
	State    string    `json:"state"`           // pending, upgrading, done, skipped, failed
	Message  string    `json:"message,omitempty"`
	Op       string    `json:"op,omitempty"` // id of the operation sent to the agent
	Attempts int       `json:"attempts,omitempty"`
	Started  time.Time `json:"started,omitzero"`
	Finished time.Time `json:"finished,omitzero"`
}

// Current is the index of the step being worked on, or -1 when every step
// is finished.
func (u *Upgrade) Current() int {
	for i, st := range u.Steps {
		if st.State == "pending" || st.State == "upgrading" || st.State == "failed" {
			return i
		}
	}
	return -1
}

type upgradeRecord struct {
	Upgrade
	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
}

func (s *Store) GetUpgrade() (*Upgrade, error) {
	v, _, err := s.c.Variables().Peek(upgradePath, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var r upgradeRecord
	if err := json.Unmarshal([]byte(v.Items["upgrade"]), &r); err != nil {
		return nil, fmt.Errorf("decode upgrade: %w", err)
	}
	u := r.Upgrade
	u.Owner, u.LeaseUntil, u.Index = r.Owner, r.LeaseUntil, v.ModifyIndex
	return &u, nil
}

// PutUpgrade writes with check-and-set on Index (0: create or replace a
// finished one: callers pass the index they read).
func (s *Store) PutUpgrade(u *Upgrade) error {
	b, err := json.Marshal(upgradeRecord{Upgrade: *u, Owner: u.Owner, LeaseUntil: u.LeaseUntil})
	if err != nil {
		return err
	}
	v := &api.Variable{Path: upgradePath, Items: api.VariableItems{"upgrade": string(b)}, ModifyIndex: u.Index}
	var out *api.Variable
	if u.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		u.Index = out.ModifyIndex
	}
	return err
}

// NodeOp is what the agent on a node is asked to do. Only these kinds
// exist, and the agent checks the versions itself.
type NodeOp struct {
	ID      string
	Kind    string // hashicorp or flotila
	Nomad   string
	Consul  string
	Version string
}

func (s *Store) PutNodeOp(node string, op NodeOp) error {
	items := api.VariableItems{"id": op.ID, "kind": op.Kind}
	for k, v := range map[string]string{"nomad": op.Nomad, "consul": op.Consul, "version": op.Version} {
		if v != "" {
			items[k] = v
		}
	}
	_, _, err := s.c.Variables().Create(&api.Variable{Path: nodeOpPrefix + node, Items: items}, nil)
	return err
}

func (s *Store) DeleteNodeOp(node string) error {
	_, err := s.c.Variables().Delete(nodeOpPrefix+node, nil)
	return err
}

// Agent is what a node agent last reported.
type Agent struct {
	Node    string `json:"-"`
	Version string `json:"version"`        // of the agent
	Mode    string `json:"mode,omitempty"` // init: the first node; join
	Op      string `json:"op,omitempty"`   // the last operation it worked on
	Kind    string `json:"kind,omitempty"`
	State   string `json:"state,omitempty"` // idle, running, done, failed
	Message string `json:"message,omitempty"`
	Nomad   string `json:"nomad,omitempty"` // installed versions
	Consul  string `json:"consul,omitempty"`
	// MovesData: "yes" when other nodes can copy the local disk of an instance
	// that moves away from here, "no" when they cannot ("": an older agent).
	MovesData string    `json:"moves_data,omitempty"`
	Time      time.Time `json:"time,omitzero"`
}

func agentFrom(node string, it api.VariableItems) *Agent {
	a := &Agent{Node: node, Version: it["agent"], Mode: it["mode"], Op: it["op"], Kind: it["kind"],
		State: it["state"], Message: it["message"], Nomad: it["nomad"], Consul: it["consul"], MovesData: it["moves_data"]}
	a.Time, _ = time.Parse(time.RFC3339, it["time"])
	return a
}

// GetAgent reads from the leader: the control plane waits for a report
// written a moment ago.
func (s *Store) GetAgent(node string) (*Agent, error) {
	v, _, err := s.c.Variables().Peek(agentPrefix+node, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return agentFrom(node, v.Items), nil
}

// ListAgents returns the agents by node ID.
func (s *Store) ListAgents() (map[string]*Agent, error) {
	metas, _, err := s.c.Variables().PrefixList(agentPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := map[string]*Agent{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, &api.QueryOptions{AllowStale: true})
		if err != nil {
			return nil, err
		}
		if v != nil {
			node := strings.TrimPrefix(m.Path, agentPrefix)
			out[node] = agentFrom(node, v.Items)
		}
	}
	return out, nil
}

// ForgetNode drops a removed node's agent report and operation.
func (s *Store) ForgetNode(node string) {
	s.c.Variables().Delete(agentPrefix+node, nil)
	s.c.Variables().Delete(nodeOpPrefix+node, nil)
}
