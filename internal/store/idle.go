package store

// Idle apps (server/idle.go): what the idle loop last found per project,
// and when each idle app's app_idle event went out.
//
//	flotila/idle-apps/<project>   item "state": IdleState
//	flotila/idle-lease            the loop's lease

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	idlePrefix = "flotila/idle-apps/"
	idleLease  = "flotila/idle-lease"
)

// IdleState is a project's last idle check.
type IdleState struct {
	Checked  time.Time `json:"checked"`
	Days     int       `json:"days"`
	Currency string    `json:"currency,omitempty"`
	// Apps: the apps found idle, by ID.
	Apps map[string]*IdleMark `json:"apps,omitempty"`
}

// IdleMark is one idle app: Since when the loop first found it idle,
// Notified when its last app_idle went out (again each window it stays
// idle).
type IdleMark struct {
	Since       time.Time `json:"since"`
	Notified    time.Time `json:"notified,omitzero"`
	Reasons     []string  `json:"reasons,omitempty"`
	Cost        *float64  `json:"cost,omitempty"` // monthly, at the cluster's prices
	Suggestions []string  `json:"suggestions,omitempty"`
}

// GetIdleState reads a project's record (none: an empty one).
func (s *Store) GetIdleState(project string) (*IdleState, error) {
	v, _, err := s.c.Variables().Peek(idlePrefix+project, Stale)
	if err != nil {
		return nil, err
	}
	st := &IdleState{}
	if v != nil {
		_ = json.Unmarshal([]byte(v.Items["state"]), st)
	}
	return st, nil
}

// PutIdleState writes a project's record (the loop's lease holder only).
func (s *Store) PutIdleState(project string, st *IdleState) error {
	b, _ := json.Marshal(st)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: idlePrefix + project, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}

// ListIdleStates reads every project's record.
func (s *Store) ListIdleStates() (map[string]*IdleState, error) {
	metas, _, err := s.c.Variables().PrefixList(idlePrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := map[string]*IdleState{}
	for _, m := range metas {
		project := strings.TrimPrefix(m.Path, idlePrefix)
		if st, err := s.GetIdleState(project); err == nil {
			out[project] = st
		}
	}
	return out, nil
}

func (s *Store) DeleteIdleState(project string) {
	_, _ = s.c.Variables().Delete(idlePrefix+project, nil)
}

func (s *Store) TakeIdleLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(idleLease, holder, now, until)
}

// LastDeploys: when each app whose ID starts with prefix was last
// deployed, from its deploy records' creation times (one list, no reads).
func (s *Store) LastDeploys(prefix string) (map[string]time.Time, error) {
	metas, _, err := s.c.Variables().PrefixList(deployPrefix+prefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	for _, m := range metas {
		id, _, ok := strings.Cut(strings.TrimPrefix(m.Path, deployPrefix), "/")
		if !ok {
			continue
		}
		if t := time.Unix(0, m.CreateTime).UTC(); t.After(out[id]) {
			out[id] = t
		}
	}
	return out, nil
}
