package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Per-user preferences of the UI (flotila/user-prefs/<user>, item
// "prefs"): what a user keeps across browsers. One record per user, written
// check-and-set, small: today the pinned items; saved list views and the
// theme are meant to join it as further fields. Recently opened items stay
// in the browser (localStorage): they change on every page and are not
// worth a Raft write each.

const (
	userPrefsPrefix = "flotila/user-prefs/"

	// UserPinsMax pins per user (those hidden from the user now included).
	UserPinsMax = 50
	// UserPrefsMaxBytes caps the stored record.
	UserPrefsMaxBytes = 16 << 10
)

// ErrPrefsConflict: the record changed since the version the writer read.
var ErrPrefsConflict = errors.New("preferences changed since they were read")

// ErrPrefsInvalid wraps what is wrong with preferences to be stored.
var ErrPrefsInvalid = errors.New("invalid preferences")

// UserPrefs is one user's preferences.
type UserPrefs struct {
	Pins []Pin `json:"pins"`
}

// Pin is one pinned item. Type: app | database | project | environment |
// dashboard | log_search. ID: the app's or database's ID, the project's
// name, "<project>/<environment>", "<project>/<dashboard id>" or the saved
// search's ID. Project is filled by the server when it is pinned (empty
// only for the user's own saved searches) and decides who sees it.
type Pin struct {
	Type    string    `json:"type"`
	ID      string    `json:"id"`
	Project string    `json:"project,omitempty"`
	Title   string    `json:"title,omitempty"` // what the UI shows when it cannot name it itself
	At      time.Time `json:"at,omitzero"`     // when it was pinned
}

// UserPrefsOf returns a user's preferences (none: empty) and the record's
// modify index (0: none stored). Read from the leader: the UI writes and
// reads back at once, possibly through another replica.
func (s *Store) UserPrefsOf(user string) (*UserPrefs, uint64, error) {
	p := &UserPrefs{}
	idx, err := s.getItem(userPrefsPrefix+user, "prefs", p, nil)
	if errors.Is(err, ErrNotFound) {
		idx, err = 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if p.Pins == nil {
		p.Pins = []Pin{}
	}
	return p, idx, nil
}

// UpdateUserPrefs changes a user's preferences check-and-set and returns
// them with the new modify index. expect > 0: the record must still be at
// that index (else ErrPrefsConflict); 0: fn is retried on a concurrent
// write. Nothing left removes the record (index 0).
func (s *Store) UpdateUserPrefs(user string, expect uint64, fn func(*UserPrefs) error) (*UserPrefs, uint64, error) {
	path := userPrefsPrefix + user
	for range 5 {
		p, idx, err := s.UserPrefsOf(user)
		if err != nil {
			return nil, 0, err
		}
		if expect > 0 && idx != expect {
			return nil, 0, ErrPrefsConflict
		}
		if err := fn(p); err != nil {
			return nil, 0, err
		}
		if len(p.Pins) > UserPinsMax {
			return nil, 0, fmt.Errorf("%w: at most %d pins", ErrPrefsInvalid, UserPinsMax)
		}
		if len(p.Pins) == 0 {
			if idx == 0 {
				return p, 0, nil
			}
			_, err := s.c.Variables().CheckedDelete(path, idx, nil)
			if err == nil {
				return p, 0, nil
			}
			if !errors.As(err, new(api.ErrCASConflict)) {
				return nil, 0, err
			}
		} else {
			b, _ := json.Marshal(p)
			if len(b) > UserPrefsMaxBytes {
				return nil, 0, fmt.Errorf("%w: at most %d KiB", ErrPrefsInvalid, UserPrefsMaxBytes>>10)
			}
			v := &api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"prefs": string(b)}}
			var out *api.Variable
			if idx == 0 {
				out, _, err = s.c.Variables().CheckedCreate(v, nil)
			} else {
				out, _, err = s.c.Variables().CheckedUpdate(v, nil)
			}
			if err == nil {
				return p, out.ModifyIndex, nil
			}
			if !errors.As(err, new(api.ErrCASConflict)) {
				return nil, 0, err
			}
		}
		if expect > 0 {
			return nil, 0, ErrPrefsConflict
		}
	}
	return nil, 0, errors.New("preferences: too many concurrent writes")
}

// DeleteUserPrefs removes a user's preferences.
func (s *Store) DeleteUserPrefs(user string) error {
	_, err := s.c.Variables().Delete(userPrefsPrefix+user, nil)
	return err
}
