package server

// Node meta (admin): a node's metadata as Nomad merges it from the agent's
// configuration (static) and its node meta API (dynamic), and changes to
// the dynamic part from the Cluster page or `flotila nodes meta`. Services
// spread over a meta key (placement.spread) and constraints read it, so a
// label such as zone=a is set here without touching the agent's config.
//
// Keys starting with flotila_ (flotila_edge, flotila_public_ip: the edge
// job and edge DNS follow them) and connect. (Nomad's Consul Connect
// settings) are reserved: changing one needs "confirm". Every change is in
// the audit log and the event log as node_meta_changed.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/store"
)

var (
	// nodeMetaKeyRe: keys flotila sets, the ones placement.spread and
	// ${meta.KEY} use (app.metaKeyRe).
	nodeMetaKeyRe = regexp.MustCompile(`^[a-zA-Z0-9_]{1,64}$`)
	// nodeMetaAnyKeyRe: keys that may be removed (also those from the
	// agent's configuration, such as connect.log_level).
	nodeMetaAnyKeyRe = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
)

const (
	nodeMetaMaxValue   = 512
	nodeMetaMaxChanges = 32
)

// nodeMetaReserved: keys whose change needs confirm.
func nodeMetaReserved(k string) bool {
	return strings.HasPrefix(k, "flotila_") || strings.HasPrefix(k, "connect.")
}

type nodeMetaEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	// Source: "config" (the agent's configuration) or "api" (set through
	// the node meta API, here or with nomad node meta apply).
	Source string `json:"source"`
	// Overrides: the configuration's value an API value replaces.
	Overrides *string `json:"overrides,omitempty"`
	// Removed: a configuration key hidden through the API (unset); it
	// stays hidden until set again.
	Removed  bool `json:"removed,omitempty"`
	Reserved bool `json:"reserved,omitempty"`
}

type nodeMetaView struct {
	Node    string            `json:"node_id"`
	Name    string            `json:"node"`
	Meta    map[string]string `json:"meta"`
	Entries []nodeMetaEntry   `json:"entries"`
}

func nodeMetaViewOf(n *api.Node, m *api.NodeMetaResponse) nodeMetaView {
	v := nodeMetaView{Node: n.ID, Name: n.Name, Meta: map[string]string{}, Entries: []nodeMetaEntry{}}
	if m == nil {
		return v
	}
	if m.Meta != nil {
		v.Meta = m.Meta
	}
	keys := map[string]bool{}
	for k := range m.Meta {
		keys[k] = true
	}
	for k := range m.Static {
		keys[k] = true
	}
	for k := range m.Dynamic {
		keys[k] = true
	}
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		e := nodeMetaEntry{Key: k, Source: "config", Reserved: nodeMetaReserved(k)}
		sv, hasStatic := m.Static[k]
		dv, hasDyn := m.Dynamic[k]
		switch {
		case hasDyn && dv == nil:
			if !hasStatic {
				continue // a removed API key: nothing left
			}
			e.Value, e.Removed = sv, true
		case hasDyn:
			e.Value, e.Source = *dv, "api"
			if hasStatic && sv != *dv {
				e.Overrides = &sv
			}
		default:
			e.Value = cmp.Or(m.Meta[k], sv)
		}
		v.Entries = append(v.Entries, e)
	}
	return v
}

// readNodeMeta reads the node's metadata from its client (through the
// servers): Node.Info lags behind it by up to 10 s.
func (s *Server) readNodeMeta(r *http.Request, n *api.Node) (*api.NodeMetaResponse, error) {
	return s.nomad.Nodes().Meta().Read(n.ID, (&api.QueryOptions{}).WithContext(r.Context()))
}

// getNodeMeta: GET /api/cluster/nodes/{id}/meta.
func (s *Server) getNodeMeta(w http.ResponseWriter, r *http.Request) {
	n := s.nodeByID(w, r)
	if n == nil {
		return
	}
	if n.Status != "ready" {
		// the node meta API answers from the client itself
		v := nodeMetaViewOf(n, &api.NodeMetaResponse{Meta: n.Meta, Static: n.Meta})
		writeJSON(w, v)
		return
	}
	m, err := s.readNodeMeta(r, n)
	if err != nil {
		httpErr(w, 502, fmt.Errorf("node meta: %w", err))
		return
	}
	writeJSON(w, nodeMetaViewOf(n, m))
}

type nodeMetaPatch struct {
	Set     map[string]string `json:"set"`
	Unset   []string          `json:"unset"`
	Confirm bool              `json:"confirm"`
}

// checkNodeMetaPatch validates a change against the node's current meta
// (keys that may be unset) and returns the reserved keys it touches.
func checkNodeMetaPatch(p nodeMetaPatch, current *api.NodeMetaResponse) (reserved []string, err error) {
	if len(p.Set)+len(p.Unset) == 0 {
		return nil, errors.New(`nothing to change: {"set": {"zone": "a"}, "unset": ["rack"]}`)
	}
	if len(p.Set)+len(p.Unset) > nodeMetaMaxChanges {
		return nil, fmt.Errorf("at most %d keys in one change", nodeMetaMaxChanges)
	}
	for _, k := range slices.Sorted(maps.Keys(p.Set)) {
		if !nodeMetaKeyRe.MatchString(k) {
			return nil, fmt.Errorf("key %q: letters, digits and _ (up to 64), so placement.spread and ${meta.%s} can use it", k, k)
		}
		v := p.Set[k]
		if len(v) > nodeMetaMaxValue {
			return nil, fmt.Errorf("%s: the value is longer than %d bytes", k, nodeMetaMaxValue)
		}
		if strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("%s: the value has control characters", k)
		}
		if nodeMetaReserved(k) {
			reserved = append(reserved, k)
		}
	}
	seen := map[string]bool{}
	for _, k := range p.Unset {
		if !nodeMetaAnyKeyRe.MatchString(k) {
			return nil, fmt.Errorf("unset %q: not a node meta key", k)
		}
		if _, ok := p.Set[k]; ok {
			return nil, fmt.Errorf("%s: both set and unset", k)
		}
		if seen[k] {
			return nil, fmt.Errorf("%s: unset twice", k)
		}
		seen[k] = true
		_, inMeta := current.Meta[k]
		if !inMeta {
			return nil, fmt.Errorf("unset %s: the node has no such key", k)
		}
		if nodeMetaReserved(k) {
			reserved = append(reserved, k)
		}
	}
	slices.Sort(reserved)
	return reserved, nil
}

// nodeMetaChanges describes what a change does, for the audit log and the
// event ("set zone=a (was b); removed rack").
func nodeMetaChanges(p nodeMetaPatch, before map[string]string) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(p.Set)) {
		old, had := before[k]
		switch {
		case had && old == p.Set[k]:
			continue
		case had:
			parts = append(parts, fmt.Sprintf("%s=%s (was %s)", k, p.Set[k], old))
		default:
			parts = append(parts, fmt.Sprintf("%s=%s", k, p.Set[k]))
		}
	}
	var out []string
	if len(parts) > 0 {
		out = append(out, "set "+strings.Join(parts, ", "))
	}
	if len(p.Unset) > 0 {
		rm := slices.Clone(p.Unset)
		slices.Sort(rm)
		out = append(out, "removed "+strings.Join(rm, ", "))
	}
	return strings.Join(out, "; ")
}

// patchNodeMeta: PATCH /api/cluster/nodes/{id}/meta
// {"set": {"zone": "a"}, "unset": ["rack"], "confirm": false}.
func (s *Server) patchNodeMeta(w http.ResponseWriter, r *http.Request) {
	n := s.nodeByID(w, r)
	if n == nil {
		return
	}
	var p nodeMetaPatch
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&p); err != nil {
		httpErr(w, 400, fmt.Errorf("body: %w", err))
		return
	}
	if n.Status != "ready" {
		httpErr(w, 409, fmt.Errorf("node %s is %s: its meta changes through its own agent, which must be up", n.Name, n.Status))
		return
	}
	current, err := s.readNodeMeta(r, n)
	if err != nil {
		httpErr(w, 502, fmt.Errorf("node meta: %w", err))
		return
	}
	reserved, err := checkNodeMetaPatch(p, current)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if len(reserved) > 0 && !p.Confirm {
		httpErr(w, 409, fmt.Errorf("%s: reserved (the edge, edge DNS or Nomad follow them); send \"confirm\": true to change them", strings.Join(reserved, ", ")))
		return
	}
	what := nodeMetaChanges(p, current.Meta)
	req := &api.NodeMetaApplyRequest{NodeID: n.ID, Meta: map[string]*string{}}
	for k, v := range p.Set {
		req.Meta[k] = &v
	}
	for _, k := range p.Unset {
		req.Meta[k] = nil
	}
	out, err := s.nomad.Nodes().Meta().Apply(req, (&api.QueryOptions{}).WithContext(r.Context()))
	if err != nil {
		httpErr(w, 502, fmt.Errorf("node meta: %w", err))
		return
	}
	if what != "" {
		addAuditNote(r, "node "+n.Name+": "+what)
		s.emit(store.Event{Time: time.Now().UTC(), Type: "node_meta_changed", Name: n.Name, User: who(r).Name,
			Detail: fmt.Sprintf("%s changed the meta of node %s: %s", who(r).Name, n.Name, what)})
	}
	writeJSON(w, nodeMetaViewOf(n, out))
}
