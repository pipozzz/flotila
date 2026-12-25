package store

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/auth"
)

// Just-in-time access requests (app.AccessPolicy), all in one variable,
// flotila/access, one item per request: every request's identity reads
// the active ones, like the teams.
const accessPath = "flotila/access"

// Request states. An approved request is active until Until; a pending
// one lapses after AccessPendingFor.
const (
	AccessPending   = "pending"
	AccessApproved  = "approved"
	AccessRejected  = "rejected"
	AccessRevoked   = "revoked"
	AccessCancelled = "cancelled"
)

// AccessPendingFor: a request nobody answered lapses.
const AccessPendingFor = 24 * time.Hour

// accessKeep: finished requests are kept this long (the history).
const accessKeep = 30 * 24 * time.Hour

// AccessSession is the kind of a request for sessions (exec, file copy,
// proxy, console writes) in one app or database of a protected
// environment (app.TerminalPolicy.RequireApproval); "" is a role.
const AccessSession = "session"

// AccessRequest is one user's request for a role in a project, or (Kind
// AccessSession) for sessions in one app or database.
type AccessRequest struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind,omitempty"`
	User    string    `json:"user"`
	Project string    `json:"project"`
	Role    auth.Role `json:"role,omitempty"`
	Hours   int       `json:"hours,omitempty"`
	// Sessions: the app or database (its ID), its environment, and how
	// long the grant lasts once approved.
	Target      string    `json:"target,omitempty"`
	Environment string    `json:"environment,omitempty"`
	Minutes     int       `json:"minutes,omitempty"`
	Reason      string    `json:"reason"`
	BreakGlass  bool      `json:"break_glass,omitempty"`
	Status      string    `json:"status"`
	Created     time.Time `json:"created"`
	DecidedBy   string    `json:"decided_by,omitempty"`
	Decided     time.Time `json:"decided,omitzero"`
	Note        string    `json:"note,omitempty"` // the approver's
	Until       time.Time `json:"until,omitzero"` // approved: the elevation ends
	RevokedBy   string    `json:"revoked_by,omitempty"`
	Revoked     time.Time `json:"revoked,omitzero"`
}

// Session: a request for sessions, not a role.
func (r *AccessRequest) Session() bool { return r.Kind == AccessSession }

// Duration is how long the request lasts once approved.
func (r *AccessRequest) Duration() time.Duration {
	if r.Session() {
		return time.Duration(r.Minutes) * time.Minute
	}
	return time.Duration(r.Hours) * time.Hour
}

// Active: the elevation is in force.
func (r *AccessRequest) Active(now time.Time) bool {
	return r.Status == AccessApproved && now.Before(r.Until)
}

// Open: pending and not lapsed.
func (r *AccessRequest) Open(now time.Time) bool {
	return r.Status == AccessPending && now.Before(r.Created.Add(AccessPendingFor))
}

// State is the status as shown: approved past Until is "expired", a
// lapsed pending one too.
func (r *AccessRequest) State(now time.Time) string {
	if (r.Status == AccessApproved && !r.Active(now)) || (r.Status == AccessPending && !r.Open(now)) {
		return "expired"
	}
	return r.Status
}

func (r *AccessRequest) last() time.Time {
	t := r.Created
	for _, x := range []time.Time{r.Decided, r.Until, r.Revoked} {
		if x.After(t) {
			t = x
		}
	}
	return t
}

// ListAccess reads every request (stale: any server).
func (s *Store) ListAccess() ([]*AccessRequest, error) {
	v, _, err := s.c.Variables().Peek(accessPath, Stale)
	if err != nil || v == nil {
		return nil, err
	}
	return decodeAccess(v), nil
}

func decodeAccess(v *api.Variable) []*AccessRequest {
	var out []*AccessRequest
	for _, raw := range v.Items {
		var r AccessRequest
		if json.Unmarshal([]byte(raw), &r) == nil && r.ID != "" {
			out = append(out, &r)
		}
	}
	return out
}

// UpdateAccess changes the requests with check-and-set (fn gets them by ID
// from the leader; an error from fn is returned as is). Finished requests
// older than 30 days are dropped.
func (s *Store) UpdateAccess(fn func(map[string]*AccessRequest) error) error {
	for range 5 {
		v, _, err := s.c.Variables().Peek(accessPath, nil)
		if err != nil {
			return err
		}
		all := map[string]*AccessRequest{}
		var idx uint64
		if v != nil {
			idx = v.ModifyIndex
			for _, r := range decodeAccess(v) {
				all[r.ID] = r
			}
		}
		if err := fn(all); err != nil {
			return err
		}
		now := time.Now()
		items := api.VariableItems{}
		for id, r := range all {
			if !r.Active(now) && !r.Open(now) && now.Sub(r.last()) > accessKeep {
				continue
			}
			b, _ := json.Marshal(r)
			items[id] = string(b)
		}
		if len(items) == 0 {
			items["-"] = "{}" // a variable needs an item
		}
		rec := &api.Variable{Path: accessPath, Items: items, ModifyIndex: idx}
		if idx == 0 {
			_, _, err = s.c.Variables().CheckedCreate(rec, nil)
		} else {
			_, _, err = s.c.Variables().CheckedUpdate(rec, nil)
		}
		if err == nil {
			return nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return errors.New("access requests keep changing; try again")
}
