package store

import (
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// Approvals: changes to protected environments that wait for an admin
// (server/approvals.go), one variable each.
const approvalPrefix = "flotila/approvals/"

// Approval states.
const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved" // and applied
	ApprovalFailed   = "failed"   // approved, but applying it failed
	ApprovalRejected = "rejected"
	ApprovalExpired  = "expired"
)

// Approval is a change a deployer asked for in a protected environment:
// the request, replayed as it was when approved.
type Approval struct {
	ID          string            `json:"id"`
	Project     string            `json:"project"`
	Environment string            `json:"environment"`
	Kind        string            `json:"kind"`   // app | addon | rollout | release | build | env_group
	Target      string            `json:"target"` // app/database ID, env group, rollout selector
	Action      string            `json:"action"` // create | update | delete | rollout | release | deploy
	Summary     string            `json:"summary,omitempty"`
	Fields      []string          `json:"fields,omitempty"` // what changes (env values never)
	Method      string            `json:"method"`
	Path        string            `json:"path"` // with the query
	PathValues  map[string]string `json:"path_values,omitempty"`
	Body        string            `json:"body,omitempty"`
	RequestedBy string            `json:"requested_by"`
	Via         string            `json:"via,omitempty"`
	Requested   time.Time         `json:"requested"`
	Status      string            `json:"status"`
	DecidedBy   string            `json:"decided_by,omitempty"`
	Decided     time.Time         `json:"decided,omitzero"`
	Comment     string            `json:"comment,omitempty"`
	Error       string            `json:"error,omitempty"` // applying it failed
	// Approvals: who approved so far, in order (one entry per user). The
	// change is applied by the approval that reaches Required; its
	// approver is DecidedBy.
	Approvals []ApprovalVote `json:"approvals,omitempty"`
	// Required: approvals the change needs, as the environment asked when
	// the last approval was given (0 in old records: 1).
	Required int `json:"required,omitempty"`
	// Base fingerprints the target when the change was asked for (empty:
	// not tracked), so approving notices a change made meanwhile.
	Base string `json:"base,omitempty"`
}

// ApprovalVote is one user's approval of a waiting change.
type ApprovalVote struct {
	User    string    `json:"user"`
	At      time.Time `json:"at"`
	Comment string    `json:"comment,omitempty"`
}

// ApprovedBy: the user approved the change already.
func (a *Approval) ApprovedBy(user string) bool {
	return slices.ContainsFunc(a.Approvals, func(v ApprovalVote) bool { return v.User == user })
}

// ApproverNames: the users who approved, in order.
func (a *Approval) ApproverNames() []string {
	out := make([]string, len(a.Approvals))
	for i, v := range a.Approvals {
		out[i] = v.User
	}
	return out
}

func (s *Store) PutApproval(a *Approval) error {
	b, _ := json.Marshal(a)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: approvalPrefix + a.ID, Items: api.VariableItems{"approval": string(b)}}, nil)
	return err
}

func (s *Store) GetApproval(id string) (*Approval, uint64, error) {
	v, _, err := s.c.Variables().Peek(approvalPrefix+id, nil)
	if err != nil {
		return nil, 0, err
	}
	if v == nil {
		return nil, 0, ErrNotFound
	}
	var a Approval
	err = json.Unmarshal([]byte(v.Items["approval"]), &a)
	a.Kind = app.AddonKind(a.Kind)
	return &a, v.ModifyIndex, err
}

// ErrChanged: the record changed since it was read (someone else decided).
var ErrChanged = errors.New("changed meanwhile")

// UpdateApproval writes a only if the record is still at index.
func (s *Store) UpdateApproval(a *Approval, index uint64) error {
	b, _ := json.Marshal(a)
	_, _, err := s.c.Variables().CheckedUpdate(&api.Variable{Path: approvalPrefix + a.ID, Items: api.VariableItems{"approval": string(b)}, ModifyIndex: index}, nil)
	var conflict api.ErrCASConflict
	if errors.As(err, &conflict) {
		return ErrChanged
	}
	return err
}

func (s *Store) DeleteApproval(id string) error {
	_, err := s.c.Variables().Delete(approvalPrefix+id, nil)
	if err == nil {
		s.DeleteComments(CommentPath("approval", id)) // its comment thread (comments.go)
	}
	return err
}

// ListApprovals: newest first.
func (s *Store) ListApprovals() ([]*Approval, error) {
	metas, _, err := s.c.Variables().PrefixList(approvalPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*Approval
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		var a Approval
		if json.Unmarshal([]byte(v.Items["approval"]), &a) == nil {
			a.Kind = app.AddonKind(a.Kind)
			out = append(out, &a)
		}
	}
	slices.SortFunc(out, func(a, b *Approval) int { return b.Requested.Compare(a.Requested) })
	return out, nil
}
