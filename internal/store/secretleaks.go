package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Secret leaks (server/masksecrets.go): the env keys whose values an
// app printed and flotila masked, in flotila/secret-leaks/<app>. Key
// names, where and when only: never a value.

const secretLeaksPrefix = "flotila/secret-leaks/"

// SecretLeaksKeep bounds the keys kept per app.
const SecretLeaksKeep = 100

// SecretLeak is one key an app printed (app.SecretLeak).
type SecretLeak = app.SecretLeak

func secretLeaksPath(appID string) string { return secretLeaksPrefix + appID }

// SecretLeaks lists an app's leaked keys, most recently seen first.
func (s *Store) SecretLeaks(appID string) ([]SecretLeak, error) {
	v, _, err := s.c.Variables().Peek(secretLeaksPath(appID), Stale)
	if err != nil || v == nil {
		return nil, err
	}
	var out []SecretLeak
	err = json.Unmarshal([]byte(v.Items["leaks"]), &out)
	return out, err
}

// NoteSecretLeaks records keys seen at now and returns those not yet
// recorded on that day (UTC), which the caller reports (check-and-set:
// any replica may see them).
func (s *Store) NoteSecretLeaks(appID, source string, keys []string, now time.Time) ([]string, error) {
	path := secretLeaksPath(appID)
	day := now.UTC().Format(time.DateOnly)
	for range 10 {
		v, _, err := s.c.Variables().Peek(path, nil)
		if err != nil {
			return nil, err
		}
		var list []SecretLeak
		var idx uint64
		if v != nil {
			idx = v.ModifyIndex
			json.Unmarshal([]byte(v.Items["leaks"]), &list)
		}
		var fresh []string
		for _, k := range keys {
			i := slices.IndexFunc(list, func(l SecretLeak) bool { return l.Key == k })
			if i < 0 {
				list = append(list, SecretLeak{Key: k, Source: source, First: now.UTC(), Last: now.UTC(), Days: 1})
				fresh = append(fresh, k)
				continue
			}
			if list[i].Last.UTC().Format(time.DateOnly) != day {
				list[i].Days++
				fresh = append(fresh, k)
			}
			list[i].Last, list[i].Source = now.UTC(), source
		}
		if len(fresh) == 0 {
			return nil, nil
		}
		slices.SortStableFunc(list, func(a, b SecretLeak) int { return b.Last.Compare(a.Last) })
		if len(list) > SecretLeaksKeep {
			list = list[:SecretLeaksKeep]
		}
		raw, _ := json.Marshal(list)
		err = s.checkedPut(&api.Variable{Path: path, ModifyIndex: idx, Items: api.VariableItems{"leaks": string(raw)}})
		if err == nil {
			return fresh, nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("secret leaks of %s changed too often", appID)
}

// DeleteSecretLeaks removes an app's record (the app was removed, or
// the owner dismissed the findings).
func (s *Store) DeleteSecretLeaks(appID string) error {
	_, err := s.c.Variables().Delete(secretLeaksPath(appID), nil)
	return err
}
