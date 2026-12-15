package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/edgedns"
)

const edgeDNSPath = "flotila/edge/dns"

// EdgeDNS keeps A records (Names) pointing at the healthy edge nodes'
// public addresses, through a DNS provider's API. One per cluster.
type EdgeDNS struct {
	Provider  string    `json:"provider"`         // cloudflare, route53, hetzner, digitalocean
	KeyID     string    `json:"key_id,omitempty"` // Route 53: the access key ID (not secret)
	Token     string    `json:"token,omitempty"`  // write-only, in its own item (Route 53: the secret access key)
	TokenSet  bool      `json:"token_set"`
	Names     []string  `json:"names"` // e.g. edge.example.com, example.com
	TTL       int       `json:"ttl"`   // seconds
	Enabled   bool      `json:"enabled"`
	Updated   time.Time `json:"updated,omitzero"`
	UpdatedBy string    `json:"updated_by,omitempty"`

	Status EdgeDNSStatus `json:"status"`

	// Lease: the replica syncing it and until when.
	Owner      string    `json:"owner,omitempty"`
	LeaseUntil time.Time `json:"lease_until,omitzero"`
	Index      uint64    `json:"-"`
}

// EdgeDNSStatus is the last sync.
type EdgeDNSStatus struct {
	Checked time.Time           `json:"checked,omitzero"`
	Changed time.Time           `json:"changed,omitzero"` // records last changed
	Error   string              `json:"error,omitempty"`
	Kept    bool                `json:"kept,omitempty"` // no healthy edge node: records left as they were
	Nodes   []edgedns.Node      `json:"nodes"`
	Records map[string][]string `json:"records"` // name -> addresses in DNS
}

func (s *Store) GetEdgeDNS() (*EdgeDNS, error) {
	v, _, err := s.c.Variables().Peek(edgeDNSPath, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var d EdgeDNS
	if err := json.Unmarshal([]byte(v.Items["dns"]), &d); err != nil {
		return nil, fmt.Errorf("decode edge DNS: %w", err)
	}
	d.Token = v.Items["token"]
	d.TokenSet = d.Token != ""
	d.Index = v.ModifyIndex
	return &d, nil
}

// PutEdgeDNS writes with check-and-set on Index (0: create).
func (s *Store) PutEdgeDNS(d *EdgeDNS) error {
	rec := *d
	rec.Token = ""
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: edgeDNSPath, Items: api.VariableItems{"dns": string(b), "token": d.Token}, ModifyIndex: d.Index}
	var out *api.Variable
	if d.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		d.Index = out.ModifyIndex
	}
	return err
}

func (s *Store) DeleteEdgeDNS() error {
	_, err := s.c.Variables().Delete(edgeDNSPath, nil)
	return err
}
