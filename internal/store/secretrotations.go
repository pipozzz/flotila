package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Scheduled secret rotation, flotila/secret-rotations/<project>: what the
// rotation loop (server/secretrotations.go) did for each app's env key the
// project's secrets.auto_rotate rules cover. Never a value.
const secretRotationPrefix = "flotila/secret-rotations/"

// SecretRotationState is a project's rotation state.
type SecretRotationState struct {
	Project string `json:"project"`
	// Items by RotationKey(app ID, flat key).
	Items map[string]*SecretRotation `json:"items,omitempty"`
	// Checked: the loop's last pass.
	Checked time.Time `json:"checked,omitzero"`
	Index   uint64    `json:"-"`
}

// SecretRotation is the loop's record of one key of one app.
type SecretRotation struct {
	App string `json:"app"` // the app's ID
	Key string `json:"key"` // flat: "<service>:KEY" for a service's own
	// Last: the loop last rotated it (or the rotation it asked for was
	// approved and applied, or declined: then it waits a period).
	Last time.Time `json:"last,omitzero"`
	// Status: rotated, pending_approval, held (a freeze, a lockdown, an
	// archived project), failed (retried at Retry) or "".
	Status   string    `json:"status,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Approval string    `json:"approval,omitempty"`
	Since    time.Time `json:"since,omitzero"` // the status began
	Retry    time.Time `json:"retry,omitzero"` // failed: the next attempt
	// FailedSince: the first failure of the current run of failures
	// (secret_rotation_failed is raised once per run).
	FailedSince time.Time `json:"failed_since,omitzero"`
}

// RotationKey is an item's key.
func RotationKey(appID, key string) string { return appID + "/" + key }

func secretRotationPath(project string) string { return secretRotationPrefix + project }

// GetSecretRotations reads a project's state (an empty one when none).
func (s *Store) GetSecretRotations(project string) (*SecretRotationState, error) {
	v, _, err := s.c.Variables().Peek(secretRotationPath(project), nil)
	if err != nil {
		return nil, err
	}
	out := &SecretRotationState{Project: project}
	if v == nil {
		return out, nil
	}
	if err := json.Unmarshal([]byte(v.Items["state"]), out); err != nil {
		return nil, fmt.Errorf("decode secret rotations %s: %w", project, err)
	}
	out.Index = v.ModifyIndex
	return out, nil
}

// PutSecretRotations writes it if nobody changed it since it was read
// (Index; 0: it must not exist yet).
func (s *Store) PutSecretRotations(st *SecretRotationState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	rec := &api.Variable{Path: secretRotationPath(st.Project), Items: api.VariableItems{"state": string(b)}, ModifyIndex: st.Index}
	var out *api.Variable
	if st.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(rec, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(rec, nil)
	}
	var conflict api.ErrCASConflict
	if errors.As(err, &conflict) {
		return ErrChanged
	}
	if err == nil {
		st.Index = out.ModifyIndex
	}
	return err
}

// SecretRotationStates lists every project's state (stale reads).
func (s *Store) SecretRotationStates() ([]*SecretRotationState, error) {
	metas, _, err := s.c.Variables().PrefixList(secretRotationPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out []*SecretRotationState
	for _, m := range metas {
		p := strings.TrimPrefix(m.Path, secretRotationPrefix)
		if strings.Contains(p, "/") {
			continue
		}
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		st := &SecretRotationState{Project: p}
		if json.Unmarshal([]byte(v.Items["state"]), st) == nil {
			out = append(out, st)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out, nil
}

// DeleteSecretRotations removes a project's state (the project is gone).
func (s *Store) DeleteSecretRotations(project string) error {
	_, err := s.c.Variables().Delete(secretRotationPath(project), nil)
	return err
}

// TakeSecretRotationsLease: the replica that runs scheduled rotations.
func (s *Store) TakeSecretRotationsLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/secret-rotations-lease", owner, now, until)
}
