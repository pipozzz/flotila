package store

import (
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"
)

const sessionPrefix = "flotila/sessions/"

// MaxSessions caps the records per user: the oldest go first.
const MaxSessions = 50

// SessionRec is a browser session's record in flotila/sessions/<user>
// (item "sessions"). The cookie names it by ID; a revoked session is one
// whose record is gone.
type SessionRec struct {
	ID       string    `json:"id"`
	Gen      int       `json:"gen"`
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"last_seen"`
	Expires  time.Time `json:"expires"`
	IP       string    `json:"ip,omitempty"`
	Agent    string    `json:"user_agent,omitempty"`
	// Method: password, passkey, sso:<provider>.
	Method string `json:"method,omitempty"`
	// ReauthAt: when the user last proved who they are in this session
	// (the sign-in, or a step-up confirmation: server/reauth.go). Zero in
	// records from before it: the creation time counts.
	ReauthAt time.Time `json:"reauth_at,omitzero"`
}

// Reauthed is when the session's user last confirmed who they are.
func (r SessionRec) Reauthed() time.Time {
	if r.ReauthAt.After(r.Created) {
		return r.ReauthAt
	}
	return r.Created
}

// SessionsLeader reads a user's records from the leader (a confirmation
// a moment ago through another replica).
func (s *Store) SessionsLeader(user string) ([]SessionRec, error) {
	recs, _, err := s.sessions(user, nil)
	return recs, err
}

// Sessions returns a user's session records, read from any server; when id
// is not among them, once more from the leader (a session created a moment
// ago through another replica).
func (s *Store) Sessions(user, id string) ([]SessionRec, error) {
	recs, _, err := s.sessions(user, Stale)
	if err != nil || id == "" || hasSession(recs, id) {
		return recs, err
	}
	recs, _, err = s.sessions(user, nil)
	return recs, err
}

func hasSession(recs []SessionRec, id string) bool {
	for _, r := range recs {
		if r.ID == id {
			return true
		}
	}
	return false
}

func (s *Store) sessions(user string, q *api.QueryOptions) ([]SessionRec, uint64, error) {
	var opts *api.QueryOptions
	if q != nil {
		c := *q
		opts = &c
	}
	v, _, err := s.c.Variables().Peek(sessionPrefix+user, opts)
	if err != nil || v == nil {
		return nil, 0, err
	}
	var recs []SessionRec
	if err := json.Unmarshal([]byte(v.Items["sessions"]), &recs); err != nil {
		return nil, 0, err
	}
	return recs, v.ModifyIndex, nil
}

// UpdateSessions changes a user's records with check-and-set, retrying on
// a concurrent write. fn gets the live (unexpired) records; expired ones
// and those beyond MaxSessions (oldest first) are dropped.
func (s *Store) UpdateSessions(user string, fn func([]SessionRec) []SessionRec) error {
	for range 5 {
		recs, idx, err := s.sessions(user, nil)
		if err != nil {
			return err
		}
		now := time.Now()
		live := recs[:0]
		for _, r := range recs {
			if now.Before(r.Expires) {
				live = append(live, r)
			}
		}
		out := fn(live)
		sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
		if len(out) > MaxSessions {
			out = out[:MaxSessions]
		}
		if len(out) == 0 {
			if idx == 0 {
				return nil
			}
			_, err = s.c.Variables().CheckedDelete(sessionPrefix+user, idx, nil)
		} else {
			b, _ := json.Marshal(out)
			err = s.checkedPut(&api.Variable{Path: sessionPrefix + user, ModifyIndex: idx, Items: api.VariableItems{"sessions": string(b)}})
		}
		if err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return errors.New("sessions: too many concurrent writes")
}

// DeleteSessions removes every record of a user.
func (s *Store) DeleteSessions(user string) error {
	_, err := s.c.Variables().Delete(sessionPrefix+user, nil)
	return err
}
