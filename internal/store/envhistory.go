package store

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Env history: every change of an app's env is a version (who, when,
// which keys were added, changed or removed, and the values, so a version
// can be restored). It lives under flotila/env-history/<app ID>, which
// only the control plane reads; the API returns key names, never values.

const envHistoryPrefix = "flotila/env-history/"

const (
	envHistoryMax   = 30       // versions kept
	envHistoryBytes = 48 << 10 // and at most this much JSON (Nomad variables are small)
)

type EnvVersion struct {
	Version  int       `json:"version"`
	Time     time.Time `json:"time"`
	By       string    `json:"by,omitempty"`
	Added    []string  `json:"added,omitempty"`
	Changed  []string  `json:"changed,omitempty"`
	Removed  []string  `json:"removed,omitempty"`
	Restored int       `json:"restored,omitempty"` // restored from this version
	// Env: the values after the change. Never returned by the API.
	Env map[string]string `json:"env,omitempty"`
}

// EnvHistory: the app's env versions, newest first.
func (s *Store) EnvHistory(id string) ([]EnvVersion, error) {
	vs, _, err := s.envHistory(id)
	slices.Reverse(vs)
	return vs, err
}

// envHistory: oldest first, with the variable's modify index.
func (s *Store) envHistory(id string) ([]EnvVersion, uint64, error) {
	v, _, err := s.c.Variables().Peek(envHistoryPrefix+id, nil)
	if err != nil || v == nil {
		return nil, 0, err
	}
	var vs []EnvVersion
	return vs, v.ModifyIndex, json.Unmarshal([]byte(v.Items["versions"]), &vs)
}

// envDiff: the keys added, changed and removed from old to cur.
func envDiff(old, cur map[string]string) (added, changed, removed []string) {
	for k, v := range cur {
		if ov, ok := old[k]; !ok {
			added = append(added, k)
		} else if ov != v {
			changed = append(changed, k)
		}
	}
	for k := range old {
		if _, ok := cur[k]; !ok {
			removed = append(removed, k)
		}
	}
	slices.Sort(added)
	slices.Sort(changed)
	slices.Sort(removed)
	return
}

// recordEnv appends a version (check-and-set, retried on a conflict).
func (s *Store) recordEnv(id string, old, cur map[string]string, by string, restored int) error {
	added, changed, removed := envDiff(old, cur)
	if len(added)+len(changed)+len(removed) == 0 {
		return nil
	}
	for range 5 {
		vs, index, err := s.envHistory(id)
		if err != nil {
			return err
		}
		n := 1
		if len(vs) > 0 {
			n = vs[len(vs)-1].Version + 1
		}
		vs = append(vs, EnvVersion{Version: n, Time: time.Now().UTC(), By: by, Added: added, Changed: changed, Removed: removed,
			Restored: restored, Env: maps.Clone(cur)})
		if len(vs) > envHistoryMax {
			vs = vs[len(vs)-envHistoryMax:]
		}
		b, _ := json.Marshal(vs)
		for len(b) > envHistoryBytes && len(vs) > 1 {
			vs = vs[1:]
			b, _ = json.Marshal(vs)
		}
		_, _, err = s.c.Variables().CheckedUpdate(&api.Variable{Path: envHistoryPrefix + id, Items: api.VariableItems{"versions": string(b)}, ModifyIndex: index}, nil)
		var conflict api.ErrCASConflict
		if !errors.As(err, &conflict) {
			return err
		}
	}
	return ErrChanged
}

// DeleteEnvHistory: with the app.
func (s *Store) DeleteEnvHistory(id string) error {
	_, err := s.c.Variables().Delete(envHistoryPrefix+id, nil)
	return err
}
