package store

// Domain registration expiry (server/domainexpiry.go): what RDAP last said
// about each registrable domain flotila serves, and the cluster's warning
// days.
//
//	flotila/domain-expiry/<domain, dots as _>   item "record": DomainExpiry
//	flotila/domain-expiry-settings              item "settings": DomainExpirySettings
//	flotila/domain-expiry-lease                 the loop's lease

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	domainExpiryPrefix   = "flotila/domain-expiry/"
	domainExpirySettings = "flotila/domain-expiry-settings"
	domainExpiryLease    = "flotila/domain-expiry-lease"
)

// Domain expiry states.
const (
	DomainOK       = "ok"        // the registry answered
	DomainUnknown  = "unknown"   // the TLD has no RDAP server
	DomainNotFound = "not_found" // the registry does not know the name
	DomainError    = "error"     // the lookup failed (tried again later)
)

// DomainExpiry is one registrable domain's last lookup.
type DomainExpiry struct {
	Domain      string    `json:"domain"`
	State       string    `json:"state"`
	Registrar   string    `json:"registrar,omitempty"`
	Registered  time.Time `json:"registered,omitzero"`
	Expires     time.Time `json:"expires,omitzero"`
	Status      []string  `json:"status,omitempty"`
	Nameservers []string  `json:"nameservers,omitempty"`
	Server      string    `json:"rdap_server,omitempty"`
	LookedUp    string    `json:"looked_up,omitempty"` // the name that answered, when longer than Domain
	Error       string    `json:"error,omitempty"`
	Checked     time.Time `json:"checked"`
	// LastOK: when the registry last answered (an error keeps the
	// previous answer's fields).
	LastOK time.Time `json:"last_ok,omitzero"`
}

// DomainExpirySettings are the cluster's warning days (newest first:
// largest first), nil = the defaults.
type DomainExpirySettings struct {
	WarnDays []int `json:"warn_days,omitempty"`
}

func domainExpiryPath(domain string) string {
	return domainExpiryPrefix + strings.ReplaceAll(strings.ToLower(domain), ".", "_")
}

// GetDomainExpiry reads a domain's record (nil when none).
func (s *Store) GetDomainExpiry(domain string) (*DomainExpiry, error) {
	v, _, err := s.c.Variables().Peek(domainExpiryPath(domain), Stale)
	if err != nil || v == nil {
		return nil, err
	}
	d := &DomainExpiry{}
	if err := json.Unmarshal([]byte(v.Items["record"]), d); err != nil {
		return nil, err
	}
	return d, nil
}

// PutDomainExpiry writes a domain's record (the loop's lease holder, or a
// refresh asked for).
func (s *Store) PutDomainExpiry(d *DomainExpiry) error {
	b, _ := json.Marshal(d)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: domainExpiryPath(d.Domain), Items: api.VariableItems{"record": string(b)}}, nil)
	return err
}

// DeleteDomainExpiry removes a domain no longer served.
func (s *Store) DeleteDomainExpiry(domain string) error {
	_, err := s.c.Variables().Delete(domainExpiryPath(domain), nil)
	return err
}

// ListDomainExpiry reads every record, by domain.
func (s *Store) ListDomainExpiry() (map[string]*DomainExpiry, error) {
	metas, _, err := s.c.Variables().PrefixList(domainExpiryPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := map[string]*DomainExpiry{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		d := &DomainExpiry{}
		if json.Unmarshal([]byte(v.Items["record"]), d) == nil && d.Domain != "" {
			out[d.Domain] = d
		}
	}
	return out, nil
}

// GetDomainExpirySettings reads the settings (none: empty).
func (s *Store) GetDomainExpirySettings() (*DomainExpirySettings, error) {
	v, _, err := s.c.Variables().Peek(domainExpirySettings, Stale)
	if err != nil {
		return nil, err
	}
	st := &DomainExpirySettings{}
	if v != nil {
		_ = json.Unmarshal([]byte(v.Items["settings"]), st)
	}
	return st, nil
}

// PutDomainExpirySettings writes the settings.
func (s *Store) PutDomainExpirySettings(st *DomainExpirySettings) error {
	b, _ := json.Marshal(st)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: domainExpirySettings, Items: api.VariableItems{"settings": string(b)}}, nil)
	return err
}

// TakeDomainExpiryLease makes holder the replica that looks domains up.
func (s *Store) TakeDomainExpiryLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(domainExpiryLease, holder, now, until)
}
