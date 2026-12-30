package store

import (
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Network isolation between projects (server/netiso.go):
//
//	flotila/network-isolation          the admin's settings
//	flotila/cluster/netiso/rules       the document the node agents apply
//	flotila/cluster/netiso/nodes/<id>  what each agent last applied
//	flotila/cluster/netiso/lease       the loop that writes the document
const (
	netisoSettingsPath = "flotila/network-isolation"
	netisoRulesPath    = "flotila/cluster/netiso/rules"
	netisoNodePrefix   = "flotila/cluster/netiso/nodes/"
)

// NetisoSettings is the cluster's choice.
type NetisoSettings struct {
	Mode        string    `json:"mode"` // off, audit, enforce
	TrustedJobs []string  `json:"trusted_jobs"`
	By          string    `json:"changed_by,omitempty"`
	At          time.Time `json:"changed_at,omitzero"`
}

// GetNetisoSettings reads the settings (mode off when never set).
func (s *Store) GetNetisoSettings() (*NetisoSettings, error) {
	v, _, err := s.c.Variables().Peek(netisoSettingsPath, nil)
	if err != nil {
		return nil, err
	}
	st := &NetisoSettings{Mode: "off", TrustedJobs: []string{}}
	if v == nil {
		return st, nil
	}
	if m := v.Items["mode"]; m != "" {
		st.Mode = m
	}
	for _, l := range strings.Split(v.Items["trusted_jobs"], "\n") {
		if l = strings.TrimSpace(l); l != "" {
			st.TrustedJobs = append(st.TrustedJobs, l)
		}
	}
	st.By = v.Items["changed_by"]
	st.At, _ = time.Parse(time.RFC3339, v.Items["changed_at"])
	return st, nil
}

// PutNetisoSettings writes the settings.
func (s *Store) PutNetisoSettings(st *NetisoSettings) error {
	return s.PutVar("default", netisoSettingsPath, map[string]string{
		"mode": st.Mode, "trusted_jobs": strings.Join(st.TrustedJobs, "\n"),
		"changed_by": st.By, "changed_at": st.At.UTC().Format(time.RFC3339)})
}

// NetisoRules is the published document and what describes it.
type NetisoRules struct {
	Mode      string    `json:"mode"`
	Hash      string    `json:"hash,omitempty"`
	Rules     string    `json:"-"` // gzip + base64
	Generated time.Time `json:"generated,omitzero"`
	Endpoints int       `json:"endpoints"`
	Groups    int       `json:"groups"`
	Size      int       `json:"size"` // bytes in the variable
	Error     string    `json:"error,omitempty"`
	Index     uint64    `json:"-"`
}

// GetNetisoRules reads the document (nil when never written).
func (s *Store) GetNetisoRules() (*NetisoRules, error) {
	v, _, err := s.c.Variables().Peek(netisoRulesPath, nil)
	if err != nil || v == nil {
		return nil, err
	}
	r := &NetisoRules{Mode: v.Items["mode"], Hash: v.Items["hash"], Rules: v.Items["rules"], Error: v.Items["error"], Index: v.ModifyIndex}
	r.Generated, _ = time.Parse(time.RFC3339, v.Items["generated"])
	r.Endpoints, _ = strconv.Atoi(v.Items["endpoints"])
	r.Groups, _ = strconv.Atoi(v.Items["groups"])
	r.Size = len(r.Rules)
	return r, nil
}

// PutNetisoRules writes the document check-and-set on the index it was
// read at (0: it must not exist), so two replicas never interleave.
func (s *Store) PutNetisoRules(r *NetisoRules) error {
	items := api.VariableItems{"mode": r.Mode, "generated": r.Generated.UTC().Format(time.RFC3339),
		"endpoints": strconv.Itoa(r.Endpoints), "groups": strconv.Itoa(r.Groups)}
	if r.Hash != "" {
		items["hash"] = r.Hash
	}
	if r.Rules != "" {
		items["rules"] = r.Rules
	}
	if r.Error != "" {
		items["error"] = r.Error
	}
	return s.checkedPut(&api.Variable{Path: netisoRulesPath, ModifyIndex: r.Index, Items: items})
}

// TakeNetisoLease: one replica at a time computes the document.
func (s *Store) TakeNetisoLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/cluster/netiso/lease", owner, now, until)
}

// TakeGeoDBLease: one replica updates the edge's country database.
func (s *Store) TakeGeoDBLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/edge/geo-db/lease", owner, now, until)
}

// NetisoNode is what a node agent last reported.
type NetisoNode struct {
	Node       string    `json:"-"`
	State      string    `json:"state"` // applied, off, error
	Mode       string    `json:"mode,omitempty"`
	Hash       string    `json:"hash,omitempty"`
	Error      string    `json:"error,omitempty"`
	Containers int       `json:"containers"`
	Unknown    int       `json:"unknown"`
	Blocked    string    `json:"-"` // "chain n,chain n"
	Agent      string    `json:"agent,omitempty"`
	Time       time.Time `json:"time,omitzero"`
}

// BlockedByChain parses the agent's packet counts.
func (n *NetisoNode) BlockedByChain() map[string]int64 {
	out := map[string]int64{}
	for _, p := range strings.Split(n.Blocked, ",") {
		c, v, ok := strings.Cut(strings.TrimSpace(p), " ")
		if !ok {
			continue
		}
		if k, err := strconv.ParseInt(v, 10, 64); err == nil && k > 0 {
			out[c] += k
		}
	}
	return out
}

// ListNetisoNodes returns the agents' reports by node ID.
func (s *Store) ListNetisoNodes() (map[string]*NetisoNode, error) {
	metas, _, err := s.c.Variables().PrefixList(netisoNodePrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := map[string]*NetisoNode{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, &api.QueryOptions{AllowStale: true})
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		id := strings.TrimPrefix(m.Path, netisoNodePrefix)
		it := v.Items
		n := &NetisoNode{Node: id, State: it["state"], Mode: it["mode"], Hash: it["hash"], Error: it["error"],
			Blocked: it["blocked"], Agent: it["agent"]}
		n.Containers, _ = strconv.Atoi(it["containers"])
		n.Unknown, _ = strconv.Atoi(it["unknown"])
		n.Time, _ = time.Parse(time.RFC3339, it["time"])
		out[id] = n
	}
	return out, nil
}

// ForgetNetisoNode drops a removed node's report.
func (s *Store) ForgetNetisoNode(node string) {
	s.c.Variables().Delete(netisoNodePrefix+node, nil)
}
