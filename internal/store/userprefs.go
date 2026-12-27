package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// Per-user preferences of the UI (flotila/user-prefs/<user>, item
// "prefs"): what a user keeps across browsers. One record per user, written
// check-and-set, small: the pinned items and the saved views of the app
// lists (#752), the appearance (#758: theme, contrast, motion) and the
// desktop notifications opt-in (#800). Recently opened items stay
// in the browser (localStorage): they change on every page and are not
// worth a Raft write each.

const (
	userPrefsPrefix = "flotila/user-prefs/"

	// UserPinsMax pins per user (those hidden from the user now included).
	UserPinsMax = 50
	// UserViewsMax saved list views per user.
	UserViewsMax = 20
	// UserDismissedMax dismissed announcements remembered per user.
	UserDismissedMax = 100
	// UserPrefsMaxBytes caps the stored record.
	UserPrefsMaxBytes = 16 << 10
)

// ErrPrefsConflict: the record changed since the version the writer read.
var ErrPrefsConflict = errors.New("preferences changed since they were read")

// ErrPrefsInvalid wraps what is wrong with preferences to be stored.
var ErrPrefsInvalid = errors.New("invalid preferences")

// UserPrefs is one user's preferences.
type UserPrefs struct {
	Pins       []Pin       `json:"pins"`
	Views      []ListView  `json:"views"`
	Appearance *Appearance `json:"appearance,omitempty"`
	// Dismissed: IDs of announcements the user closed (#794), newest
	// last, at most UserDismissedMax.
	Dismissed []string `json:"dismissed,omitempty"`
	// SeenVersion: the newest release whose What's new the user has seen
	// (#795); the dialog opens once after an upgrade past it.
	SeenVersion string `json:"seen_version,omitempty"`
	// Desktop: browser notifications of what the user started (#800).
	Desktop *DesktopNotify `json:"desktop,omitempty"`
}

// DesktopNotify: the user's opt-in to the browser's notifications for
// what they started (#800). The permission itself is per browser; this
// says whether flotila asks for it and shows them in every browser the
// user signs in to. Off lists the kinds turned off (DesktopKinds).
type DesktopNotify struct {
	Enabled bool     `json:"enabled"`
	Off     []string `json:"off,omitempty"`
}

// DesktopKinds are what desktop notifications can be about: builds,
// deploys and runs the user started, approvals asked of them.
var DesktopKinds = []string{"build", "deploy", "run", "approval"}

// IsZero: not enabled and nothing turned off.
func (d *DesktopNotify) IsZero() bool { return d == nil || (!d.Enabled && len(d.Off) == 0) }

// Appearance is how the UI looks for the user (#758). An empty value
// follows the browser: theme prefers-color-scheme, contrast
// prefers-contrast: more, motion prefers-reduced-motion.
type Appearance struct {
	Theme    string `json:"theme,omitempty"`    // "" | light | dark
	Contrast string `json:"contrast,omitempty"` // "" | high | normal
	Motion   string `json:"motion,omitempty"`   // "" | reduce
}

// IsZero: nothing set, the browser decides everything.
func (a *Appearance) IsZero() bool { return a == nil || *a == Appearance{} }

// ListView is a saved view of the app lists (#752): the columns shown,
// the sort, the grouping, the scope (this environment or the whole
// project) and a filter text. It belongs to no project: the user opens it
// on any environment's list. ID is a short slug the UI makes from the name.
type ListView struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Columns []string  `json:"columns"`
	Sort    string    `json:"sort,omitempty"` // a column; "" = name
	Desc    bool      `json:"desc,omitempty"`
	Group   string    `json:"group,omitempty"` // "" | status | environment | label:<key>
	Scope   string    `json:"scope,omitempty"` // "" (the environment) | project
	Filter  string    `json:"filter,omitempty"`
	At      time.Time `json:"at,omitzero"` // last saved
}

// Pin is one pinned item. Type: app | addon | project | environment |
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
	for i := range p.Pins {
		p.Pins[i].Type = app.AddonKind(p.Pins[i].Type)
	}
	if p.Pins == nil {
		p.Pins = []Pin{}
	}
	if p.Views == nil {
		p.Views = []ListView{}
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
		if len(p.Views) > UserViewsMax {
			return nil, 0, fmt.Errorf("%w: at most %d saved views", ErrPrefsInvalid, UserViewsMax)
		}
		if p.Appearance.IsZero() {
			p.Appearance = nil
		}
		if p.Desktop.IsZero() {
			p.Desktop = nil
		}
		if n := len(p.Dismissed); n > UserDismissedMax {
			p.Dismissed = p.Dismissed[n-UserDismissedMax:]
		}
		if len(p.Pins) == 0 && len(p.Views) == 0 && p.Appearance == nil && len(p.Dismissed) == 0 && p.SeenVersion == "" && p.Desktop == nil {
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
