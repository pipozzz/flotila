package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/autoscale"
)

const groupPrefix = "flotila/autoscaling/"

// ClusterJoinPath is written by bootstrap.sh on the first node: what a new
// node needs to join (a token that reads the client join bundle, the pin
// of the servers' HTTPS key, the bootstrap.sh URL).
const ClusterJoinPath = "flotila/cluster/join"

// ScalingGroup is a Nomad node pool whose node count flotila keeps between
// Min and Max, making and deleting cloud servers.
type ScalingGroup struct {
	Name     string             `json:"name"`
	Enabled  bool               `json:"enabled"`
	NodePool string             `json:"node_pool"`
	Cloud    string             `json:"cloud"` // the CloudAccount its servers are made in
	Hetzner  autoscale.Template `json:"hetzner"`
	// DigitalOcean is set for a group in a DigitalOcean account (then
	// Hetzner is empty).
	DigitalOcean *autoscale.DOTemplate `json:"digitalocean,omitempty"`

	// How many servers the group makes; nodes people added to the pool
	// themselves are not counted.
	Min     int `json:"min"`
	Max     int `json:"max"`
	Desired int `json:"desired"`
	// CountsOwn marks a record whose numbers mean that. Before v0.90.0 they
	// counted every node of the pool; a migration converts those once.
	CountsOwn bool `json:"counts_own,omitempty"`

	ScaleUpCPU      int `json:"scale_up_cpu"`
	ScaleUpMemory   int `json:"scale_up_memory"`
	ScaleDownCPU    int `json:"scale_down_cpu"`
	ScaleDownMemory int `json:"scale_down_memory"`
	Cooldown        int `json:"cooldown_seconds"`
	DrainDeadline   int `json:"drain_deadline_seconds"`
	// ExtraArgs are more bootstrap.sh flags for new nodes, e.g.
	// --cpu-total-compute 4000.
	ExtraArgs string `json:"bootstrap_args,omitempty"`
	// AllowVolumes lets new databases and volumes go to the group's nodes.
	// Off, their data stays on nodes of your own; a node that holds data is
	// never removed, so it would keep the group from shrinking.
	AllowVolumes bool `json:"allow_volumes,omitempty"`

	Status    GroupStatus  `json:"status"`
	LastScale time.Time    `json:"last_scale,omitzero"`
	Removing  []Removal    `json:"removing,omitempty"`
	Events    []GroupEvent `json:"events,omitempty"`

	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

// Provider is the cloud the group's servers are made in, by its template.
func (g *ScalingGroup) Provider() string {
	if g.DigitalOcean != nil {
		return "digitalocean"
	}
	return "hetzner"
}

// GroupStatus is what the last check saw.
type GroupStatus struct {
	Checked  time.Time   `json:"checked,omitzero"`
	Ready    int         `json:"ready"` // ready nodes of the pool
	Made     int         `json:"made"`  // those of them this group made
	Joining  int         `json:"joining"`
	CPU      float64     `json:"cpu_percent"`
	Memory   float64     `json:"memory_percent"`
	Blocked  int         `json:"blocked_evals"`
	Decision string      `json:"decision,omitempty"`
	Error    string      `json:"error,omitempty"`
	Nodes    []GroupNode `json:"nodes,omitempty"`
}

// GroupNode is a node of the pool.
type GroupNode struct {
	Name       string `json:"name"`
	NodeID     string `json:"node_id,omitempty"`
	ServerID   string `json:"server_id,omitempty"` // set: made by this group
	ServerType string `json:"server_type,omitempty"`
	Status     string `json:"status"` // ready | joining | draining | down | ineligible
	Allocs     int    `json:"allocs"`
	Volumes    int    `json:"volumes,omitempty"` // with data: the group never removes the node
}

// Removal is a node being drained before its server is deleted.
type Removal struct {
	Name     string    `json:"name"`
	NodeID   string    `json:"node_id"`
	ServerID string    `json:"server_id"`
	Since    time.Time `json:"since"`
}

type GroupEvent struct {
	Time    time.Time `json:"time"`
	Type    string    `json:"type"` // scale_up | scale_down | removed | error | config
	Message string    `json:"message"`
}

const maxGroupEvents = 50

// Event records what the group did (newest first, the last 50).
func (g *ScalingGroup) Event(typ, format string, args ...any) {
	e := GroupEvent{Time: time.Now().UTC(), Type: typ, Message: fmt.Sprintf(format, args...)}
	g.Events = append([]GroupEvent{e}, g.Events...)
	if len(g.Events) > maxGroupEvents {
		g.Events = g.Events[:maxGroupEvents]
	}
}

func (s *Store) GetGroup(name string) (*ScalingGroup, error) {
	v, _, err := s.c.Variables().Peek(groupPrefix+name, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var g ScalingGroup
	if err := json.Unmarshal([]byte(v.Items["group"]), &g); err != nil {
		return nil, fmt.Errorf("decode autoscaling group %s: %w", name, err)
	}
	g.Index = v.ModifyIndex
	return &g, nil
}

// PutGroup writes with check-and-set on Index (0: create).
func (s *Store) PutGroup(g *ScalingGroup) error {
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: groupPrefix + g.Name, Items: api.VariableItems{"group": string(b)}, ModifyIndex: g.Index}
	var out *api.Variable
	if g.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		g.Index = out.ModifyIndex
	}
	return err
}

func (s *Store) DeleteGroup(name string) error {
	_, err := s.c.Variables().Delete(groupPrefix+name, nil)
	return err
}

func (s *Store) ListGroups() ([]*ScalingGroup, error) {
	metas, _, err := s.c.Variables().PrefixList(groupPrefix, nil)
	if err != nil {
		return nil, err
	}
	var out []*ScalingGroup
	for _, m := range metas {
		g, err := s.GetGroup(strings.TrimPrefix(m.Path, groupPrefix))
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// JoinSettings is what bootstrap.sh stored in ClusterJoinPath.
type JoinSettings struct {
	// Key is the PEM (PKCS #8) ed25519 key flotila signs short-lived join
	// JWTs with; Nomad's auth method "flotila-join" trusts its public half
	// and logs a JWT in as a 10-minute token that reads only the client
	// join bundle (bootstrap.sh v0.28.0 and newer).
	Key string
	// Token is the long-lived ACL token older bootstrap.sh runs stored
	// instead of Key (it never expires); used only while Key is missing.
	Token  string
	Pin    string
	Script string
	// StorageScript installs a database server of shared storage; empty until
	// a bootstrap.sh that prepares the cluster for them ran.
	StorageScript string
}

// ClusterJoin returns what bootstrap.sh stored for joining new nodes, or
// ErrNotFound (a cluster bootstrapped without TLS, or by an older script).
func (s *Store) ClusterJoin() (JoinSettings, error) {
	v, _, err := s.c.Variables().Peek(ClusterJoinPath, nil)
	if err != nil {
		return JoinSettings{}, err
	}
	if v == nil || v.Items["jwt_key"] == "" && v.Items["join_token"] == "" {
		return JoinSettings{}, ErrNotFound
	}
	return JoinSettings{Key: v.Items["jwt_key"], Token: v.Items["join_token"], Pin: v.Items["pin"], Script: v.Items["script"], StorageScript: v.Items["storage_script"]}, nil
}
