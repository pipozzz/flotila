package store

import (
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
)

const signInPrefix = "flotila/signins/"

// Bounds of a user's sign-in history: entries and devices older than
// SignInKeep go, at most MaxSignIns entries of which at most
// MaxSignInFailures failures (so a burst of wrong passwords cannot push
// the successful sign-ins out), and MaxSignInDevices devices. That keeps
// the variable at about 25 KiB in the worst case.
const (
	SignInKeep        = 90 * 24 * time.Hour
	MaxSignIns        = 100
	MaxSignInFailures = 50
	MaxSignInDevices  = 40
)

// SignIn is one sign-in attempt of a user.
type SignIn struct {
	Time time.Time `json:"time"`
	IP   string    `json:"ip,omitempty"`
	// Agent: the user agent summarized ("Firefox on Linux").
	Agent string `json:"agent,omitempty"`
	// Method: password, password+totp, passkey, password+passkey,
	// sso:<provider>.
	Method string `json:"method"`
	// Result: ok, failed (wrong password, code or passkey) or refused
	// (a disabled account).
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	// Groups: SSO groups that matched a group mapping (at most 10);
	// Synced: what the sync changed ("+team ops", "-deployer in shop").
	Groups []string `json:"groups,omitempty"`
	Synced []string `json:"synced,omitempty"`
	// NewDevice: a successful sign-in from a device (agent and network)
	// not seen in SignInKeep.
	NewDevice bool `json:"new_device,omitempty"`
}

// SignInDevice is a device a user signed in from: the agent summary and
// the /24 (IPv4) or /48 (IPv6) network, and when it was last seen.
type SignInDevice struct {
	Key  string    `json:"key"`
	Seen time.Time `json:"seen"`
}

// SignInHistory is flotila/signins/<user> (item "signins"), newest first.
// Since: the first recorded sign-in; before it nothing is known, so the
// first device is not "new".
type SignInHistory struct {
	Since   time.Time      `json:"since"`
	Entries []SignIn       `json:"entries"`
	Devices []SignInDevice `json:"devices,omitempty"`
	// LastOK: the last successful sign-in, kept after its entry is
	// dropped (the dormant accounts policy counts from it).
	LastOK time.Time `json:"last_ok,omitzero"`
}

// LastSuccess is the last successful sign-in known (zero: none).
func (h *SignInHistory) LastSuccess() time.Time {
	t := h.LastOK
	for _, x := range h.Entries {
		if x.Result == "ok" && x.Time.After(t) {
			t = x.Time
		}
	}
	return t
}

// Add records e (device: its device key, "" = none) at now, drops what is
// out of bounds and reports whether a successful sign-in came from a new
// device.
func (h *SignInHistory) Add(e SignIn, device string, now time.Time) bool {
	cut := now.Add(-SignInKeep)
	h.Entries = slices.DeleteFunc(h.Entries, func(x SignIn) bool { return x.Time.Before(cut) })
	h.Devices = slices.DeleteFunc(h.Devices, func(x SignInDevice) bool { return x.Seen.Before(cut) })
	if e.Result == "ok" && device != "" {
		i := slices.IndexFunc(h.Devices, func(x SignInDevice) bool { return x.Key == device })
		if i < 0 {
			e.NewDevice = !h.Since.IsZero()
			h.Devices = append(h.Devices, SignInDevice{Key: device, Seen: now})
		} else {
			h.Devices[i].Seen = now
		}
		slices.SortFunc(h.Devices, func(a, b SignInDevice) int { return b.Seen.Compare(a.Seen) })
		if len(h.Devices) > MaxSignInDevices {
			h.Devices = h.Devices[:MaxSignInDevices]
		}
	}
	if h.Since.IsZero() {
		h.Since = now
	}
	e.Time = now
	if e.Result == "ok" {
		h.LastOK = now
	}
	h.Entries = append([]SignIn{e}, h.Entries...)
	fails := 0
	h.Entries = slices.DeleteFunc(h.Entries, func(x SignIn) bool {
		if x.Result == "ok" {
			return false
		}
		fails++
		return fails > MaxSignInFailures
	})
	if len(h.Entries) > MaxSignIns {
		h.Entries = h.Entries[:MaxSignIns]
	}
	return e.NewDevice
}

// FailuresSince counts the failed attempts after since and after the
// last successful sign-in.
func (h *SignInHistory) FailuresSince(since time.Time) int {
	n := 0
	for _, x := range h.Entries { // newest first
		if x.Result == "ok" || !x.Time.After(since) {
			break
		}
		n++
	}
	return n
}

// SignIns returns a user's history (none: an empty one), read from any
// server.
func (s *Store) SignIns(user string) (*SignInHistory, error) {
	h, _, err := s.signIns(user, Stale)
	return h, err
}

func (s *Store) signIns(user string, q *api.QueryOptions) (*SignInHistory, uint64, error) {
	var opts *api.QueryOptions
	if q != nil {
		c := *q
		opts = &c
	}
	v, _, err := s.c.Variables().Peek(signInPrefix+user, opts)
	h := &SignInHistory{}
	if err != nil || v == nil {
		return h, 0, err
	}
	if err := json.Unmarshal([]byte(v.Items["signins"]), h); err != nil {
		return &SignInHistory{}, 0, err
	}
	return h, v.ModifyIndex, nil
}

// UpdateSignIns changes a user's history with check-and-set, retrying on
// a concurrent write, and returns what it wrote.
func (s *Store) UpdateSignIns(user string, fn func(*SignInHistory)) (*SignInHistory, error) {
	for range 5 {
		h, idx, err := s.signIns(user, nil)
		if err != nil {
			return nil, err
		}
		fn(h)
		b, _ := json.Marshal(h)
		err = s.checkedPut(&api.Variable{Path: signInPrefix + user, ModifyIndex: idx, Items: api.VariableItems{"signins": string(b)}})
		if err == nil || !errors.As(err, new(api.ErrCASConflict)) {
			return h, err
		}
	}
	return nil, errors.New("sign-ins: too many concurrent writes")
}

// DeleteSignIns removes a user's history.
func (s *Store) DeleteSignIns(user string) error {
	_, err := s.c.Variables().Delete(signInPrefix+user, nil)
	return err
}
