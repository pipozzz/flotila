package store

import (
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
)

// The two-person rule for dangerous admin actions (server/adminapproval.go):
// the setting in flotila/admin-approval and the requests that wait for a
// second admin, one variable each in flotila/admin-approvals/<id>.
const (
	adminApprovalPath   = "flotila/admin-approval"
	adminApprovalPrefix = "flotila/admin-approvals/"
)

// AdminApprovalSettings: the rule is on for these actions (the admin
// accounts always while it is on).
type AdminApprovalSettings struct {
	Enabled   bool      `json:"enabled"`
	Actions   []string  `json:"actions"`
	UpdatedBy string    `json:"updated_by,omitempty"`
	Updated   time.Time `json:"updated,omitzero"`
}

// AdminApprovalSettings reads the setting from the leader (none: off).
func (s *Store) AdminApprovalSettings() (*AdminApprovalSettings, uint64, error) {
	v, _, err := s.c.Variables().Peek(adminApprovalPath, nil)
	if err != nil {
		return nil, 0, err
	}
	st := &AdminApprovalSettings{Actions: []string{}}
	if v == nil {
		return st, 0, nil
	}
	if err := json.Unmarshal([]byte(v.Items["settings"]), st); err != nil {
		return nil, 0, err
	}
	if st.Actions == nil {
		st.Actions = []string{}
	}
	return st, v.ModifyIndex, nil
}

// PutAdminApprovalSettings writes the setting check-and-set on index (0:
// it did not exist).
func (s *Store) PutAdminApprovalSettings(st *AdminApprovalSettings, index uint64) error {
	b, _ := json.Marshal(st)
	_, _, err := s.c.Variables().CheckedUpdate(&api.Variable{Path: adminApprovalPath, Items: api.VariableItems{"settings": string(b)}, ModifyIndex: index}, nil)
	var conflict api.ErrCASConflict
	if errors.As(err, &conflict) {
		return ErrChanged
	}
	return err
}

// AdminApproval is a dangerous admin request that waits for a second
// admin: replayed through the API as that admin when approved.
type AdminApproval struct {
	ID string `json:"id"`
	// Action: the class of the setting it falls under (admins, users,
	// projects, purge, ...).
	Action  string `json:"action"`
	Route   string `json:"route"` // the ServeMux pattern
	Summary string `json:"summary"`
	Method  string `json:"method"`
	Path    string `json:"path"` // with the query
	// Body: the request's body sealed to the cluster's key (internal/seal),
	// never in plain text; dropped once the request is decided.
	Body        string    `json:"body,omitempty"`
	RequestedBy string    `json:"requested_by"`
	Via         string    `json:"via,omitempty"`
	Requested   time.Time `json:"requested"`
	Expires     time.Time `json:"expires"`
	Status      string    `json:"status"` // the Approval* states
	DecidedBy   string    `json:"decided_by,omitempty"`
	Decided     time.Time `json:"decided,omitzero"`
	Comment     string    `json:"comment,omitempty"`
	// Code: the replayed request's status; Error its message when it failed.
	Code  int    `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
}

func (s *Store) PutAdminApproval(a *AdminApproval) error {
	b, _ := json.Marshal(a)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: adminApprovalPrefix + a.ID, Items: api.VariableItems{"approval": string(b)}}, nil)
	return err
}

// GetAdminApproval reads one from the leader with its modify index.
func (s *Store) GetAdminApproval(id string) (*AdminApproval, uint64, error) {
	v, _, err := s.c.Variables().Peek(adminApprovalPrefix+id, nil)
	if err != nil {
		return nil, 0, err
	}
	if v == nil {
		return nil, 0, ErrNotFound
	}
	var a AdminApproval
	return &a, v.ModifyIndex, json.Unmarshal([]byte(v.Items["approval"]), &a)
}

// UpdateAdminApproval writes a only if the record is still at index.
func (s *Store) UpdateAdminApproval(a *AdminApproval, index uint64) error {
	b, _ := json.Marshal(a)
	_, _, err := s.c.Variables().CheckedUpdate(&api.Variable{Path: adminApprovalPrefix + a.ID, Items: api.VariableItems{"approval": string(b)}, ModifyIndex: index}, nil)
	var conflict api.ErrCASConflict
	if errors.As(err, &conflict) {
		return ErrChanged
	}
	return err
}

func (s *Store) DeleteAdminApproval(id string) error {
	_, err := s.c.Variables().Delete(adminApprovalPrefix+id, nil)
	return err
}

// ListAdminApprovals: newest first.
func (s *Store) ListAdminApprovals() ([]*AdminApproval, error) {
	metas, _, err := s.c.Variables().PrefixList(adminApprovalPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*AdminApproval
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		var a AdminApproval
		if json.Unmarshal([]byte(v.Items["approval"]), &a) == nil {
			out = append(out, &a)
		}
	}
	slices.SortFunc(out, func(a, b *AdminApproval) int { return b.Requested.Compare(a.Requested) })
	return out, nil
}
