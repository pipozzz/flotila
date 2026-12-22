package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/edgedns"
)

// Managed DNS records of app domains (server/manageddns.go), one variable
// per project, flotila/dns-records/<project>: the opt-in (item
// "settings", written by the API) and the records flotila created and
// their state per name (item "records", written by the loop under its
// lease). The record list is what makes a record flotila's: nothing else
// is ever changed or deleted.
const (
	managedDNSPrefix = "flotila/dns-records/"
	managedDNSLease  = "flotila/dns-records-lease"
)

// ManagedDNS is one project's managed DNS.
type ManagedDNS struct {
	Project   string    `json:"-"`
	Manage    bool      `json:"manage"`
	Updated   time.Time `json:"updated,omitzero"`
	UpdatedBy string    `json:"updated_by,omitempty"`

	// Checked: the loop's last pass over the project; Error: why it could
	// not work (edge DNS missing, ...).
	Checked time.Time                 `json:"checked,omitzero"`
	Error   string                    `json:"error,omitempty"`
	Records map[string]*ManagedRecord `json:"records,omitempty"` // by name
}

// ManagedRecord is the state of one name.
type ManagedRecord struct {
	Name string   `json:"name"`
	Apps []string `json:"apps,omitempty"` // app IDs that serve it
	// Provider (edge DNS's when the records were made) and the zone there
	// (looked up once).
	Provider string `json:"provider,omitempty"`
	ZoneID   string `json:"zone_id,omitempty"`
	Zone     string `json:"zone,omitempty"`
	// Status: ok, pending, waiting (no edge address), conflict (A records
	// flotila did not create), no_zone, error, removing.
	Status string `json:"status"`
	// Owned are the records flotila created and still sees (the only
	// ones it changes or deletes); Addresses their addresses.
	Owned     []edgedns.Record `json:"owned,omitempty"`
	Addresses []string         `json:"addresses,omitempty"`
	Foreign   []string         `json:"foreign,omitempty"` // addresses of the others (conflict)
	Error     string           `json:"error,omitempty"`
	Failures  int              `json:"failures,omitempty"` // in a row
	Checked   time.Time        `json:"checked,omitzero"`
	Changed   time.Time        `json:"changed,omitzero"`
	Next      time.Time        `json:"next,omitzero"`     // not checked before (backoff)
	Unwanted  time.Time        `json:"unwanted,omitzero"` // first pass that no longer wanted it
}

type managedDNSRecords struct {
	Checked time.Time                 `json:"checked,omitzero"`
	Error   string                    `json:"error,omitempty"`
	Records map[string]*ManagedRecord `json:"records,omitempty"`
}

func decodeManagedDNS(project string, v *api.Variable) (*ManagedDNS, error) {
	m := &ManagedDNS{Project: project}
	if v == nil {
		return m, nil
	}
	if s := v.Items["settings"]; s != "" {
		if err := json.Unmarshal([]byte(s), m); err != nil {
			return nil, fmt.Errorf("decode managed DNS of %s: %w", project, err)
		}
	}
	var r managedDNSRecords
	if s := v.Items["records"]; s != "" {
		if err := json.Unmarshal([]byte(s), &r); err != nil {
			return nil, fmt.Errorf("decode managed DNS records of %s: %w", project, err)
		}
	}
	m.Project, m.Checked, m.Error, m.Records = project, r.Checked, r.Error, r.Records
	if m.Records == nil {
		m.Records = map[string]*ManagedRecord{}
	}
	return m, nil
}

// GetManagedDNS reads a project's managed DNS from the leader (none: a
// zero value).
func (s *Store) GetManagedDNS(project string) (*ManagedDNS, error) {
	v, _, err := s.c.Variables().Peek(managedDNSPrefix+project, nil)
	if err != nil {
		return nil, err
	}
	return decodeManagedDNS(project, v)
}

// ListManagedDNS reads every project's managed DNS from the leader (the
// loop must see the records it wrote last).
func (s *Store) ListManagedDNS() ([]*ManagedDNS, error) {
	metas, _, err := s.c.Variables().PrefixList(managedDNSPrefix, nil)
	if err != nil {
		return nil, err
	}
	var out []*ManagedDNS
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		d, err := decodeManagedDNS(strings.TrimPrefix(m.Path, managedDNSPrefix), v)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

// UpdateManagedDNS changes a project's managed DNS with check-and-set
// (fn sees the stored state on each try; its error is returned as is).
// Off with no records left removes the variable.
func (s *Store) UpdateManagedDNS(project string, fn func(*ManagedDNS) error) error {
	path := managedDNSPrefix + project
	for range 5 {
		v, _, err := s.c.Variables().Peek(path, nil)
		if err != nil {
			return err
		}
		m, err := decodeManagedDNS(project, v)
		if err != nil {
			return err
		}
		if err := fn(m); err != nil {
			return err
		}
		var idx uint64
		if v != nil {
			idx = v.ModifyIndex
		}
		if !m.Manage && len(m.Records) == 0 {
			if v == nil {
				return nil
			}
			_, err = s.c.Variables().CheckedDelete(path, idx, nil)
		} else {
			settings, _ := json.Marshal(struct {
				Manage    bool      `json:"manage"`
				Updated   time.Time `json:"updated,omitzero"`
				UpdatedBy string    `json:"updated_by,omitempty"`
			}{m.Manage, m.Updated, m.UpdatedBy})
			records, _ := json.Marshal(managedDNSRecords{Checked: m.Checked, Error: m.Error, Records: m.Records})
			rec := &api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"settings": string(settings), "records": string(records)}}
			if idx == 0 {
				_, _, err = s.c.Variables().CheckedCreate(rec, nil)
			} else {
				_, _, err = s.c.Variables().CheckedUpdate(rec, nil)
			}
		}
		if err == nil {
			return nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return errors.New("managed DNS keeps changing; try again")
}

// TakeManagedDNSLease: one replica at a time changes records.
func (s *Store) TakeManagedDNSLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(managedDNSLease, owner, now, until)
}
