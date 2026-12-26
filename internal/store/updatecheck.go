package store

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/changelog"
)

// The update check (#795): whether admins turned it off
// (flotila/update-check) and what the last check found
// (flotila/update-check-state, written by the lease holder of
// flotila/update-check-lease).

const (
	updateCheckPath  = "flotila/update-check"
	updateStatePath  = "flotila/update-check-state"
	updateCheckLease = "flotila/update-check-lease"

	// UpdateNoticesMax: versions announced (update events) kept.
	UpdateNoticesMax = 20
)

// UpdateSettings: the check is on unless an admin turned it off.
type UpdateSettings struct {
	Disabled bool      `json:"disabled,omitempty"`
	By       string    `json:"by,omitempty"`
	At       time.Time `json:"at,omitzero"`
}

// UpdateState is what the last check found.
type UpdateState struct {
	Checked time.Time `json:"checked,omitzero"`
	// OK: when a check last succeeded (Releases are from then).
	OK    time.Time `json:"ok,omitzero"`
	Error string    `json:"error,omitempty"`
	// Releases: the newest published releases, newest first.
	Releases []changelog.Published `json:"releases"`
	// Notices: versions announced as flotila_update_available, newest first.
	Notices []UpdateNotice `json:"notices,omitempty"`
}

// UpdateNotice: a newer version was announced, once.
type UpdateNotice struct {
	Version string    `json:"version"`
	Running string    `json:"running"`
	Time    time.Time `json:"time"`
}

// GetUpdateSettings reads the settings (none: on).
func (s *Store) GetUpdateSettings() (*UpdateSettings, error) {
	out := &UpdateSettings{}
	v, _, err := s.c.Variables().Peek(updateCheckPath, Stale)
	if err != nil {
		return nil, err
	}
	if v != nil {
		_ = json.Unmarshal([]byte(v.Items["settings"]), out)
	}
	return out, nil
}

// PutUpdateSettings writes the settings.
func (s *Store) PutUpdateSettings(st *UpdateSettings) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: updateCheckPath, Items: api.VariableItems{"settings": string(b)}}, nil)
	return err
}

// UpdateStateMaxBytes caps the stored state (Breaking texts of the oldest
// releases are dropped first).
const UpdateStateMaxBytes = 48 << 10

// GetUpdateState reads what the last check found (none: empty); fresh:
// from the leader (the lease holder, right after taking it).
func (s *Store) GetUpdateState(fresh ...bool) (*UpdateState, error) {
	out := &UpdateState{}
	q := Stale
	if len(fresh) > 0 && fresh[0] {
		q = nil
	}
	v, _, err := s.c.Variables().Peek(updateStatePath, q)
	if err != nil {
		return nil, err
	}
	if v != nil {
		_ = json.Unmarshal([]byte(v.Items["state"]), out)
	}
	if out.Releases == nil {
		out.Releases = []changelog.Published{}
	}
	return out, nil
}

// PutUpdateState writes the check's result (the lease holder only).
func (s *Store) PutUpdateState(st *UpdateState) error {
	if len(st.Notices) > UpdateNoticesMax {
		st.Notices = st.Notices[:UpdateNoticesMax]
	}
	enc := func() ([]byte, error) {
		var buf bytes.Buffer
		e := json.NewEncoder(&buf)
		e.SetEscapeHTML(false)
		err := e.Encode(st)
		return bytes.TrimSpace(buf.Bytes()), err
	}
	b, err := enc()
	for i := len(st.Releases) - 1; err == nil && len(b) > UpdateStateMaxBytes && i >= 0; i-- {
		st.Releases[i].Breaking = ""
		b, err = enc()
	}
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: updateStatePath, Items: api.VariableItems{"state": string(b)}}, nil)
	return err
}

// TakeUpdateCheckLease: one replica checks at a time.
func (s *Store) TakeUpdateCheckLease(holder string, now, until time.Time) (bool, error) {
	return s.takeLease(updateCheckLease, holder, now, until)
}

// ReleaseUpdateCheckLease ends the holder's lease at once (a check now on
// another replica need not wait for it to expire).
func (s *Store) ReleaseUpdateCheckLease(holder string, now time.Time) {
	_, _ = s.takeLease(updateCheckLease, holder, now, now)
}
