package store

import (
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
)

// The in-app inbox stores no items: it is a view over the event log,
// approvals, incidents and access requests. What a user stores is how far
// they have read (flotila/inbox/<user>): the last event number read, the
// time of their last "mark all read" (for items that are not events) and
// the IDs of items read one by one since, capped.

const (
	inboxPrefix = "flotila/inbox/"

	// InboxReadMax item IDs read one by one are kept (the oldest dropped).
	InboxReadMax = 200
)

// InboxState is how far a user has read their inbox.
type InboxState struct {
	LastRead uint64    `json:"last_read,omitempty"` // events up to this number are read
	ReadAt   time.Time `json:"read_at,omitzero"`    // other items up to this time are read
	Read     []string  `json:"read,omitempty"`      // item IDs read one by one, oldest first
}

// IsRead: the item (an event number, 0 for other items, its ID and time)
// counts as read.
func (st *InboxState) IsRead(seq uint64, id string, t time.Time) bool {
	if seq > 0 && seq <= st.LastRead {
		return true
	}
	if seq == 0 && !st.ReadAt.IsZero() && !t.After(st.ReadAt) {
		return true
	}
	return slices.Contains(st.Read, id)
}

// InboxStateOf returns a user's inbox state (none yet: empty) and its
// modify index.
func (s *Store) InboxStateOf(user string) (*InboxState, uint64, error) {
	st := &InboxState{}
	idx, err := s.getItem(inboxPrefix+user, "state", st, nil)
	if errors.Is(err, ErrNotFound) {
		return st, 0, nil
	}
	return st, idx, err
}

// UpdateInbox changes a user's inbox state check-and-set.
func (s *Store) UpdateInbox(user string, fn func(*InboxState)) (*InboxState, error) {
	for range 5 {
		st, idx, err := s.InboxStateOf(user)
		if err != nil {
			return nil, err
		}
		fn(st)
		if n := len(st.Read) - InboxReadMax; n > 0 {
			st.Read = st.Read[n:]
		}
		b, _ := json.Marshal(st)
		err = s.checkedPut(&api.Variable{Path: inboxPrefix + user, ModifyIndex: idx, Items: api.VariableItems{"state": string(b)}})
		if err == nil {
			return st, nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return nil, err
		}
	}
	return nil, errors.New("inbox: too many concurrent writes")
}

// DeleteInbox removes a user's inbox state.
func (s *Store) DeleteInbox(user string) error {
	_, err := s.c.Variables().Delete(inboxPrefix+user, nil)
	return err
}
