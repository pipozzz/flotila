package store

// User invitations: single-use links an admin hands to someone who then
// picks their own username and password (or signs in with SSO).
//
//	flotila/invites/<sha256 of the token>   an invite (item "invite")
//
// Keyed by the token's hash like deploy hooks and badges: the link finds
// its record with one read and the token itself is never stored.
// Accepting deletes the record with a check-and-set on the index read, so
// two acceptances of one link cannot both win.

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
)

const invitesPrefix = "flotila/invites/"

// InvitesMax is how many invites may wait at once.
const InvitesMax = 200

// Invite is what an accepted link turns into: an account with this role,
// project limit, bindings and team memberships.
type Invite struct {
	Hash     string         `json:"-"` // sha256 of the token (the variable's name)
	ID       string         `json:"id"`
	Role     auth.Role      `json:"role"`
	Projects []string       `json:"projects,omitempty"`
	Bindings []auth.Binding `json:"bindings,omitempty"`
	Teams    []string       `json:"teams,omitempty"`
	// Email: where the link was sent (optional; not checked on accept).
	Email string `json:"email,omitempty"`
	// Require2FA: a password acceptance must set up TOTP as well.
	Require2FA bool `json:"require_2fa,omitempty"`
	// First: bootstrap.sh's link for the first admin account; worthless
	// once anyone has an account.
	First   bool      `json:"first,omitempty"`
	By      string    `json:"by"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`

	index uint64 // the variable's ModifyIndex when read
}

// Expired: the invite cannot be accepted any more.
func (i *Invite) Expired(now time.Time) bool { return !now.Before(i.Expires) }

// Invites lists every invite, oldest first.
func (s *Store) Invites() ([]*Invite, error) {
	metas, _, err := s.c.Variables().PrefixList(invitesPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*Invite{}
	for _, m := range metas {
		if inv, err := s.invite(m.Path[len(invitesPrefix):], Stale); err == nil && inv != nil {
			out = append(out, inv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out, nil
}

func (s *Store) invite(hash string, q *api.QueryOptions) (*Invite, error) {
	v, _, err := s.c.Variables().Peek(invitesPrefix+hash, q)
	if err != nil || v == nil {
		return nil, err
	}
	var inv Invite
	if err := json.Unmarshal([]byte(v.Items["invite"]), &inv); err != nil {
		return nil, err
	}
	inv.Hash, inv.index = hash, v.ModifyIndex
	return &inv, nil
}

// InviteByToken finds the invite of a token (nil: none), read from the
// leader: the link may have been made a moment ago through another replica,
// and its index guards the acceptance.
func (s *Store) InviteByToken(token string) (*Invite, error) {
	return s.invite(HookHash(token), nil)
}

// PutInvite writes an invite (a new one, or one put back).
func (s *Store) PutInvite(inv *Invite) error {
	j, _ := json.Marshal(inv)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: invitesPrefix + inv.Hash, Items: api.VariableItems{"invite": string(j)}}, nil)
	return err
}

// UseInvite deletes the invite only if nobody changed or deleted it since
// it was read: exactly one acceptance wins.
func (s *Store) UseInvite(inv *Invite) error {
	if inv.index == 0 {
		return ErrNotFound
	}
	_, err := s.c.Variables().CheckedDelete(invitesPrefix+inv.Hash, inv.index, nil)
	return err
}

// DeleteInvite removes an invite (revoked or expired).
func (s *Store) DeleteInvite(inv *Invite) error {
	_, err := s.c.Variables().Delete(invitesPrefix+inv.Hash, nil)
	return err
}

// CreateUser writes a new account only if the name is still free.
func (s *Store) CreateUser(u *auth.User) error {
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	return s.checkedPut(&api.Variable{Path: userPrefix + u.Name, Items: api.VariableItems{"user": string(b)}})
}
