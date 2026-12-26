package store

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Env history: every change of an app's env is a version (who, when,
// which keys were added, changed or removed, and the values, so a version
// can be restored). It lives under flotila/env-history/<app ID>, which
// only the control plane reads; the API returns key names, never values.
//
// The same variable keeps, in its item "keys", when each current key last
// changed (EnvKeyChange): versions are trimmed, these times are not. Stale
// secret reminders (server/stalesecrets.go) read them.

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
	Rotated  []string  `json:"rotated,omitempty"`  // keys given new generated values (#792)
	// Env: the values after the change. Never returned by the API.
	Env map[string]string `json:"env,omitempty"`
}

// EnvKeyChange is when an env key last changed (was added or got a new
// value). Estimated: no record of the change (an env older than the
// history, or a group older than the tracking): Time is when the env
// (or group) was created, so the key is at least that old.
type EnvKeyChange struct {
	Time      time.Time `json:"t"`
	Estimated bool      `json:"est,omitempty"`
	// Credential: the kind of credential the key's current value looks
	// like (app.CredentialKind), worked out when read; never stored.
	Credential string `json:"-"`
}

// EnvHistory: the app's env versions, newest first.
func (s *Store) EnvHistory(id string) ([]EnvVersion, error) {
	vs, _, _, err := s.envHistory(id)
	slices.Reverse(vs)
	return vs, err
}

// envHistory: oldest first, the recorded key times (nil: none yet), and
// the variable's modify index.
func (s *Store) envHistory(id string) ([]EnvVersion, map[string]EnvKeyChange, uint64, error) {
	v, _, err := s.c.Variables().Peek(envHistoryPrefix+id, nil)
	if err != nil || v == nil {
		return nil, nil, 0, err
	}
	var vs []EnvVersion
	if err := json.Unmarshal([]byte(v.Items["versions"]), &vs); err != nil {
		return nil, nil, 0, err
	}
	var keys map[string]EnvKeyChange
	if k := v.Items["keys"]; k != "" {
		if err := json.Unmarshal([]byte(k), &keys); err != nil {
			return nil, nil, 0, err
		}
	}
	return vs, keys, v.ModifyIndex, nil
}

// nanoTime: a Nomad variable's unix nanoseconds (0: zero time).
func nanoTime(ns int64) time.Time {
	if ns == 0 {
		return time.Time{}
	}
	return time.Unix(0, ns).UTC()
}

// keyChanges says when each of keys last changed: the recorded time, else
// the newest version (oldest first in vs) that added or changed it, else
// fallback, estimated.
func keyChanges(recorded map[string]EnvKeyChange, vs []EnvVersion, keys []string, fallback time.Time) map[string]EnvKeyChange {
	out := map[string]EnvKeyChange{}
	for _, k := range keys {
		if c, ok := recorded[k]; ok {
			out[k] = c
			continue
		}
		c := EnvKeyChange{Time: fallback, Estimated: true}
		for _, v := range vs {
			if slices.Contains(v.Added, k) || slices.Contains(v.Changed, k) {
				c = EnvKeyChange{Time: v.Time}
			}
		}
		out[k] = c
	}
	return out
}

// moveKeyChanges is prev after a change at now: added and changed keys
// are new, removed ones gone.
func moveKeyChanges(prev map[string]EnvKeyChange, added, changed, removed []string, now time.Time) map[string]EnvKeyChange {
	out := maps.Clone(prev)
	if out == nil {
		out = map[string]EnvKeyChange{}
	}
	for _, k := range slices.Concat(added, changed) {
		out[k] = EnvKeyChange{Time: now}
	}
	for _, k := range removed {
		delete(out, k)
	}
	return out
}

// EnvKeyChanges says when each key of the app's current env last changed
// and what kind of credential its value looks like (key names only:
// never values); the services' keys as
// "<service>:<KEY>" (app.FlatEnv).
func (s *Store) EnvKeyChanges(id string) (map[string]EnvKeyChange, error) {
	env, _, err := s.c.Variables().Peek(EnvPath(id), nil)
	if err != nil {
		return nil, err
	}
	svcs, svcCreated, err := s.serviceEnv(id, nil)
	if err != nil {
		return nil, err
	}
	var items map[string]string
	var created int64
	if env != nil {
		items, created = env.Items, env.CreateTime
	}
	if created == 0 || (svcCreated != 0 && svcCreated < created) {
		created = svcCreated
	}
	flat := app.FlatEnv(items, svcs)
	if len(flat) == 0 {
		return map[string]EnvKeyChange{}, nil
	}
	vs, recorded, _, err := s.envHistory(id)
	if err != nil {
		return nil, err
	}
	fallback := nanoTime(created)
	if fallback.IsZero() && len(vs) > 0 {
		fallback = vs[0].Time
	}
	return withCredentials(keyChanges(recorded, vs, slices.Collect(maps.Keys(flat)), fallback), flat), nil
}

// withCredentials notes the kind of credential each key's value looks
// like (#753): the values stay here, only the kind goes on.
func withCredentials(ch map[string]EnvKeyChange, env map[string]string) map[string]EnvKeyChange {
	for k, c := range ch {
		if kind := app.CredentialKind(env[k]); kind != "" {
			c.Credential = kind
			ch[k] = c
		}
	}
	return ch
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

// recordEnv appends a version (check-and-set, retried on a conflict) and
// moves the key times on. created: when the env was created (zero: now),
// the estimate for old keys the history has no change of.
func (s *Store) recordEnv(id string, old, cur map[string]string, by string, restored int, rotated []string, created time.Time) error {
	added, changed, removed := envDiff(old, cur)
	if len(added)+len(changed)+len(removed) == 0 {
		return nil
	}
	for range 5 {
		vs, recorded, index, err := s.envHistory(id)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if recorded == nil { // first time (or a history from before key times)
			if created.IsZero() {
				created = now
				if len(vs) > 0 {
					created = vs[0].Time
				}
			}
			recorded = keyChanges(nil, vs, slices.Collect(maps.Keys(old)), created)
		}
		keys, _ := json.Marshal(moveKeyChanges(recorded, added, changed, removed, now))
		n := 1
		if len(vs) > 0 {
			n = vs[len(vs)-1].Version + 1
		}
		vs = append(vs, EnvVersion{Version: n, Time: now, By: by, Added: added, Changed: changed, Removed: removed,
			Restored: restored, Rotated: rotated, Env: maps.Clone(cur)})
		if len(vs) > envHistoryMax {
			vs = vs[len(vs)-envHistoryMax:]
		}
		b, _ := json.Marshal(vs)
		for len(b)+len(keys) > envHistoryBytes && len(vs) > 1 {
			vs = vs[1:]
			b, _ = json.Marshal(vs)
		}
		_, _, err = s.c.Variables().CheckedUpdate(&api.Variable{Path: envHistoryPrefix + id,
			Items: api.VariableItems{"versions": string(b), "keys": string(keys)}, ModifyIndex: index}, nil)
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
