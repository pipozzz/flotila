package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Suspicious activity (server/anomalies.go): the detectors' policy, their
// small state (a cursor over the event log and short windows of recent
// matches) and the findings they raised, each in one variable.
const (
	anomalyPolicyPath   = "flotila/anomaly-policy"
	anomalyStatePath    = "flotila/anomalies/state"
	anomalyFindingsPath = "flotila/anomalies/findings"
	anomalyLeasePath    = "flotila/anomalies/lease"

	// AnomalyFindingsMax findings are kept, newest first.
	AnomalyFindingsMax = 200
	// AnomalyFindingEvents: the events behind a finding kept with it.
	AnomalyFindingEvents = 20
	// AnomalyKeysMax: windows kept at once (the oldest go first).
	AnomalyKeysMax = 400
)

// AnomalyHit is a matching event in a window: its number, time (Unix) and
// the value the detector counts (an address, a minute) when it counts
// distinct values.
type AnomalyHit struct {
	Seq   uint64 `json:"s"`
	Time  int64  `json:"t"`
	Value string `json:"v,omitempty"`
}

// AnomalyState is where the detectors are in the event log.
type AnomalyState struct {
	Cursor uint64 `json:"cursor"`
	// Windows: recent hits by "<detector>|<subject>".
	Windows map[string][]AnomalyHit `json:"windows,omitempty"`
	// Quiet: the last finding by "<detector>|<subject>" (one per window).
	Quiet map[string]time.Time `json:"quiet,omitempty"`
	// Fresh: accounts created recently, by name (role escalation).
	Fresh map[string]time.Time `json:"fresh,omitempty"`
	// Run: when the detectors last looked at the log.
	Run time.Time `json:"run,omitzero"`
}

// AnomalyFinding is something a detector found.
type AnomalyFinding struct {
	ID       string    `json:"id"`
	Detector string    `json:"detector"`
	Subject  string    `json:"subject"` // the credential or user
	Time     time.Time `json:"time"`
	Detail   string    `json:"detail"`
	// Events: the numbers of the events behind it (at most
	// AnomalyFindingEvents, the newest).
	Events  []uint64  `json:"events"`
	Acked   time.Time `json:"acked,omitzero"`
	AckedBy string    `json:"acked_by,omitempty"`
	// What it names, for the responses: the user, an API token's ID (of
	// User) and addresses or networks (sign-ins, a token's new address,
	// a rate-limited address).
	User      string   `json:"user,omitempty"`
	Token     string   `json:"token,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
	// Actions: the responses taken, oldest first (AnomalyActionsMax).
	Actions []AnomalyAction `json:"actions,omitempty"`
}

// AnomalyActionsMax responses are kept per finding.
const AnomalyActionsMax = 20

// AnomalyAction is a response to a finding: who (an admin, or
// "anomalies" for an automatic one) did what to which target, and its
// undo when it has one.
type AnomalyAction struct {
	N      int       `json:"n"`
	Action string    `json:"action"`
	Target string    `json:"target"`
	By     string    `json:"by"`
	At     time.Time `json:"at"`
	Auto   bool      `json:"auto,omitempty"`
	// Until: an address block's end; Block: its ID in the block list.
	Until time.Time `json:"until,omitzero"`
	Block string    `json:"block,omitempty"`
	// Skipped: an automatic response not taken, and why (the last
	// enabled admin, nothing to act on, an error).
	Skipped  string    `json:"skipped,omitempty"`
	Undone   time.Time `json:"undone,omitzero"`
	UndoneBy string    `json:"undone_by,omitempty"`
}

// AnomalyPolicy reads the detectors' policy (defaults when none is stored).
func (s *Store) AnomalyPolicy() (*app.AnomalyPolicy, uint64, error) {
	v, _, err := s.c.Variables().Peek(anomalyPolicyPath, nil)
	if err != nil {
		return nil, 0, err
	}
	p := app.DefaultAnomalyPolicy()
	if v == nil {
		return &p, 0, nil
	}
	p = app.AnomalyPolicy{}
	if err := json.Unmarshal([]byte(v.Items["policy"]), &p); err != nil {
		return nil, 0, fmt.Errorf("anomaly policy: %w", err)
	}
	p.Normalize()
	return &p, v.ModifyIndex, nil
}

// PutAnomalyPolicy writes the policy.
func (s *Store) PutAnomalyPolicy(p *app.AnomalyPolicy) error {
	b, _ := json.Marshal(p)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: anomalyPolicyPath, Items: api.VariableItems{"policy": string(b)}}, nil)
	return err
}

// AnomalyState reads the detectors' state and its index (0: none yet).
func (s *Store) AnomalyState() (*AnomalyState, uint64, error) {
	v, _, err := s.c.Variables().Peek(anomalyStatePath, nil)
	if err != nil {
		return nil, 0, err
	}
	st := &AnomalyState{}
	if v == nil {
		return st, 0, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), st); err != nil {
		return nil, 0, fmt.Errorf("anomaly state: %w", err)
	}
	return st, v.ModifyIndex, nil
}

// PutAnomalyState writes the state if nobody did since idx; the windows
// over AnomalyKeysMax lose their oldest first.
func (s *Store) PutAnomalyState(st *AnomalyState, idx uint64) error {
	if len(st.Windows) > AnomalyKeysMax {
		type kv struct {
			k string
			t int64
		}
		var all []kv
		for k, hs := range st.Windows {
			last := int64(0)
			if len(hs) > 0 {
				last = hs[len(hs)-1].Time
			}
			all = append(all, kv{k, last})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].t < all[j].t })
		for _, e := range all[:len(all)-AnomalyKeysMax] {
			delete(st.Windows, e.k)
		}
	}
	b, _ := json.Marshal(st)
	return casErr(s.checkedPut(&api.Variable{Path: anomalyStatePath, ModifyIndex: idx, Items: api.VariableItems{"state": string(b)}}))
}

// AnomalyFindings lists the findings, newest first, and the index.
func (s *Store) AnomalyFindings() ([]AnomalyFinding, uint64, error) {
	v, _, err := s.c.Variables().Peek(anomalyFindingsPath, nil)
	if err != nil {
		return nil, 0, err
	}
	out := []AnomalyFinding{}
	if v == nil {
		return out, 0, nil
	}
	if err := json.Unmarshal([]byte(v.Items["findings"]), &out); err != nil {
		return nil, 0, fmt.Errorf("anomaly findings: %w", err)
	}
	return out, v.ModifyIndex, nil
}

// UpdateAnomalyFindings changes the findings check-and-set (a few tries);
// fn returns false to write nothing. The newest AnomalyFindingsMax stay.
func (s *Store) UpdateAnomalyFindings(fn func([]AnomalyFinding) ([]AnomalyFinding, bool)) error {
	for range 5 {
		cur, idx, err := s.AnomalyFindings()
		if err != nil {
			return err
		}
		next, ok := fn(cur)
		if !ok {
			return nil
		}
		sort.SliceStable(next, func(i, j int) bool { return next[i].Time.After(next[j].Time) })
		if len(next) > AnomalyFindingsMax {
			next = next[:AnomalyFindingsMax]
		}
		b, _ := json.Marshal(next)
		err = casErr(s.checkedPut(&api.Variable{Path: anomalyFindingsPath, ModifyIndex: idx, Items: api.VariableItems{"findings": string(b)}}))
		if err != ErrConflict {
			return err
		}
	}
	return ErrConflict
}

// TakeAnomalyLease makes owner the replica that runs the detectors.
func (s *Store) TakeAnomalyLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(anomalyLeasePath, owner, now, until)
}

// EventsBySeq reads the events of these numbers still in the log, each
// segment once.
func (s *Store) EventsBySeq(seqs []uint64) (map[uint64]Event, error) {
	out := map[uint64]Event{}
	want := map[uint64]bool{}
	segs := map[uint64]bool{}
	for _, q := range seqs {
		if q > 0 {
			want[q], segs[eventSeg(q)] = true, true
		}
	}
	for seg := range segs {
		evs, _, ok, err := s.eventSegment(seg, Stale)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for _, e := range evs {
			if want[e.Seq] {
				out[e.Seq] = e
			}
		}
	}
	return out, nil
}
