package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/edgedns"
)

const edgeEntryPath = "flotila/edge/entry"

// EdgeEntry is a Hetzner Cloud load balancer whose targets are the healthy
// edge nodes, or a floating IP kept on one of them. One per cluster.
type EdgeEntry struct {
	Kind          string    `json:"kind"`                    // load_balancer | floating_ip
	Cloud         string    `json:"cloud"`                   // cloud account (CloudAccount.Name)
	LoadBalancer  string    `json:"load_balancer,omitempty"` // Hetzner ID
	FloatingIP    string    `json:"floating_ip,omitempty"`   // Hetzner ID
	ProxyProtocol bool      `json:"proxy_protocol"`          // load balancer only
	Enabled       bool      `json:"enabled"`
	Updated       time.Time `json:"updated,omitzero"`
	UpdatedBy     string    `json:"updated_by,omitempty"`

	Status EdgeEntryStatus `json:"status"`

	// Lease: the replica syncing it and until when.
	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

// EdgeEntryStatus is the last sync.
type EdgeEntryStatus struct {
	Checked time.Time       `json:"checked,omitzero"`
	Changed time.Time       `json:"changed,omitzero"` // targets or assignment last changed
	Error   string          `json:"error,omitempty"`
	Kept    bool            `json:"kept,omitempty"`    // no healthy edge node: left as it was
	Address string          `json:"address,omitempty"` // the public IPv4 to point DNS at
	Name    string          `json:"name,omitempty"`    // of the load balancer
	Nodes   []EdgeEntryNode `json:"nodes"`
	// ProxyProtocolFrom: the addresses the edge accepts PROXY headers from
	// (set before the load balancer starts sending them).
	ProxyProtocolFrom string `json:"proxy_protocol_from,omitempty"`
}

// EdgeEntryNode is an edge node and its place in the entry.
type EdgeEntryNode struct {
	edgedns.Node
	ServerID string `json:"server_id,omitempty"`
	Target   bool   `json:"target"`              // a load balancer target, or holds the floating IP
	LBHealth string `json:"lb_health,omitempty"` // the load balancer's view: healthy | unhealthy | unknown
}

func (s *Store) GetEdgeEntry() (*EdgeEntry, error) {
	v, _, err := s.c.Variables().Peek(edgeEntryPath, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var e EdgeEntry
	if err := json.Unmarshal([]byte(v.Items["entry"]), &e); err != nil {
		return nil, fmt.Errorf("decode edge entry: %w", err)
	}
	e.Index = v.ModifyIndex
	return &e, nil
}

// PutEdgeEntry writes with check-and-set on Index (0: create).
func (s *Store) PutEdgeEntry(e *EdgeEntry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: edgeEntryPath, Items: api.VariableItems{"entry": string(b)}, ModifyIndex: e.Index}
	var out *api.Variable
	if e.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		e.Index = out.ModifyIndex
	}
	return err
}

func (s *Store) DeleteEdgeEntry() error {
	_, err := s.c.Variables().Delete(edgeEntryPath, nil)
	return err
}

// EdgeVarPath is the edge job's own variable (namespace default): its
// settings (ACME, DNS providers, trusted proxies) and secrets.
const EdgeVarPath = "nomad/jobs/flotila-edge"

// EdgeVar reads one item of the edge job's variable ("" if unset).
func (s *Store) EdgeVar(key string) (string, error) {
	v, _, err := s.c.Variables().Peek(EdgeVarPath, &api.QueryOptions{Namespace: "default"})
	if err != nil || v == nil {
		return "", err
	}
	return v.Items[key], nil
}

// SetEdgeVar sets (value "": removes) one item of the edge job's variable,
// keeping the others (check-and-set, so an operator's edit is not lost).
func (s *Store) SetEdgeVar(key, value string) error {
	w := &api.WriteOptions{Namespace: "default"}
	v, _, err := s.c.Variables().Peek(EdgeVarPath, &api.QueryOptions{Namespace: "default"})
	if err != nil {
		return err
	}
	if v == nil {
		if value == "" {
			return nil
		}
		_, _, err = s.c.Variables().CheckedCreate(&api.Variable{Namespace: "default", Path: EdgeVarPath, Items: api.VariableItems{key: value}}, w)
		return err
	}
	if v.Items[key] == value {
		return nil
	}
	if value == "" {
		delete(v.Items, key)
	} else {
		v.Items[key] = value
	}
	if len(v.Items) == 0 {
		_, err = s.c.Variables().CheckedDelete(EdgeVarPath, v.ModifyIndex, w)
		return err
	}
	_, _, err = s.c.Variables().CheckedUpdate(v, w)
	return err
}
