package store

// Dormant accounts and unused tokens (server/dormancy.go): the cluster's
// policy and what the loop last did.
//
//	flotila/dormancy-policy   item "policy": the policy (JSON, admin)
//	flotila/dormancy-state    item "state": DormancyState
//	flotila/dormancy-lease    the loop's lease

import (
	"encoding/json"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	dormancyPolicyPath = "flotila/dormancy-policy"
	dormancyStatePath  = "flotila/dormancy-state"
	dormancyLease      = "flotila/dormancy-lease"

	// DormancyActionsMax: the actions kept in the state (newest first).
	DormancyActionsMax = 100
	// DormancyActionsKeep: and for how long.
	DormancyActionsKeep = 90 * 24 * time.Hour
)

// DormancyMark is an account or token the owner was warned about: Last
// is its last activity when warned, Due when it is acted on if nothing
// happens meanwhile.
type DormancyMark struct {
	Kind      string    `json:"kind"` // user | token
	User      string    `json:"user"`
	Token     string    `json:"token,omitempty"` // the token's ID
	TokenName string    `json:"token_name,omitempty"`
	Last      time.Time `json:"last"`
	Warned    time.Time `json:"warned"`
	Due       time.Time `json:"due"`
}

// DormancyAction is an account the loop disabled or a token it revoked.
type DormancyAction struct {
	Time      time.Time `json:"time"`
	Kind      string    `json:"kind"` // user | token
	User      string    `json:"user"`
	Token     string    `json:"token,omitempty"`
	TokenName string    `json:"token_name,omitempty"`
	IdleDays  int       `json:"idle_days"`
}

// DormancyState is the loop's record.
type DormancyState struct {
	Checked time.Time `json:"checked,omitzero"`
	// Marks by key: user/<name> or token/<user>/<id>.
	Marks map[string]*DormancyMark `json:"marks,omitempty"`
	// Disabled: accounts the loop disabled and when; one seen enabled
	// again moves to Restored.
	Disabled map[string]time.Time `json:"disabled,omitempty"`
	// Restored: when the loop first saw an account it had disabled
	// enabled again; counts as activity, so the account gets a full
	// period before it is warned again.
	Restored map[string]time.Time `json:"restored,omitempty"`
	Actions  []DormancyAction     `json:"actions,omitempty"`
}

// AddAction records an action (newest first, bounded).
func (st *DormancyState) AddAction(a DormancyAction, now time.Time) {
	st.Actions = append([]DormancyAction{a}, st.Actions...)
	cut := now.Add(-DormancyActionsKeep)
	out := st.Actions[:0]
	for _, x := range st.Actions {
		if !x.Time.Before(cut) && len(out) < DormancyActionsMax {
			out = append(out, x)
		}
	}
	st.Actions = out
}

// DormancyPolicy reads the policy's JSON ("" when none is stored).
func (s *Store) DormancyPolicy() (string, error) {
	v, _, err := s.c.Variables().Peek(dormancyPolicyPath, Stale)
	if err != nil || v == nil {
		return "", err
	}
	return v.Items["policy"], nil
}

// PutDormancyPolicy writes the policy's JSON.
func (s *Store) PutDormancyPolicy(b []byte) error {
	_, _, err := s.c.Variables().Create(&api.Variable{Path: dormancyPolicyPath, Items: api.VariableItems{"policy": string(b)}}, nil)
	return err
}

// GetDormancyState reads the loop's record (none: an empty one).
func (s *Store) GetDormancyState() (*DormancyState, error) {
	v, _, err := s.c.Variables().Peek(dormancyStatePath, Stale)
	if err != nil {
		return nil, err
	}
	st := &DormancyState{}
	if v != nil {
		_ = json.Unmarshal([]byte(v.Items["state"]), st)
	}
	return st, nil
}

// PutDormancyState writes the loop's record (the lease holder only).
func (s *Store) PutDormancyState(st *DormancyState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: dormancyStatePath, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}

func (s *Store) TakeDormancyLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(dormancyLease, holder, now, until)
}

// LastSignIns: each user's last successful sign-in that the sign-in
// histories know (LastOK, else the newest successful entry).
func (s *Store) LastSignIns(users []string) map[string]time.Time {
	out := map[string]time.Time{}
	for _, u := range users {
		h, err := s.SignIns(u)
		if err != nil {
			continue
		}
		if t := h.LastSuccess(); !t.IsZero() {
			out[u] = t
		}
	}
	return out
}
