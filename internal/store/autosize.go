package store

// Self-adjusting sizes (server/autosize.go): the last change per service.
//
//	flotila/auto-size/<app id>   item "state": AutoSizeState
//	flotila/auto-size-lease      the loop's lease

import (
	"encoding/json"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

const (
	autoSizePrefix = "flotila/auto-size/"
	autoSizeLease  = "flotila/auto-size-lease"
)

// AutoSizeState is an app's record, by service name.
type AutoSizeState struct {
	Services map[string]*AutoSizeMark `json:"services"`
}

// AutoSizeMark is one service's: its last change, when its usage was last
// looked at, and why the last change asked for was not made.
type AutoSizeMark struct {
	Last    *app.SizeChange `json:"last,omitempty"`
	Checked time.Time       `json:"checked,omitzero"`
	Error   string          `json:"error,omitempty"`
	Retry   time.Time       `json:"retry,omitzero"`
}

// GetAutoSize reads an app's record (none: an empty one).
func (s *Store) GetAutoSize(id string) (*AutoSizeState, error) {
	v, _, err := s.c.Variables().Peek(autoSizePrefix+id, Stale)
	if err != nil {
		return nil, err
	}
	st := &AutoSizeState{}
	if v != nil {
		_ = json.Unmarshal([]byte(v.Items["state"]), st)
	}
	if st.Services == nil {
		st.Services = map[string]*AutoSizeMark{}
	}
	return st, nil
}

// PutAutoSize writes an app's record (the loop's lease holder only).
func (s *Store) PutAutoSize(id string, st *AutoSizeState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: autoSizePrefix + id, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}

// DeleteAutoSize removes an app's record (with the app).
func (s *Store) DeleteAutoSize(id string) {
	_, _ = s.c.Variables().Delete(autoSizePrefix+id, nil)
}

// TakeAutoSizeLease takes the loop's lease.
func (s *Store) TakeAutoSizeLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(autoSizeLease, holder, now, until)
}
