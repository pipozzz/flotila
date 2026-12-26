package store

// Sentry DSN keys (server/sentry.go): one key per app that Sentry SDKs
// send events with, kept by its hash so an envelope finds its app with
// one read and the key itself is never stored.
//
//	flotila/sentry-keys/<sha256 of the key>   item "key": SentryKey
//	flotila/error-tracking-sdk                item "recent": []ErrorRecent
//	                                          (groups SDK events made new,
//	                                          for the error_new alert)

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	sentryKeysPrefix = "flotila/sentry-keys/"
	errTrackSDKPath  = "flotila/error-tracking-sdk"
)

// SentryKey is an app's DSN key (shown once, when made).
type SentryKey struct {
	Hash string `json:"-"`
	App  string `json:"app"`
	// ProjectID is the DSN's project ID (numeric: SDKs insist on it).
	ProjectID string    `json:"project_id"`
	Created   time.Time `json:"created"`
	By        string    `json:"by,omitempty"`
	// Hint: the key's first characters, to tell keys apart.
	Hint string `json:"hint"`
}

// SentryKeyHash is the stored form of a key.
func SentryKeyHash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

// SentryKeyByHash reads a key by its hash (nil: none); stale first, then
// from the leader (a key made a moment ago).
func (s *Store) SentryKeyByHash(hash string) (*SentryKey, error) {
	k, err := s.sentryKey(hash, Stale)
	if k == nil && err == nil {
		k, err = s.sentryKey(hash, nil)
	}
	return k, err
}

func (s *Store) sentryKey(hash string, q *api.QueryOptions) (*SentryKey, error) {
	v, _, err := s.c.Variables().Peek(sentryKeysPrefix+hash, q)
	if err != nil || v == nil {
		return nil, err
	}
	var k SentryKey
	if err := json.Unmarshal([]byte(v.Items["key"]), &k); err != nil {
		return nil, err
	}
	k.Hash = hash
	return &k, nil
}

// AppSentryKey is an app's key (nil: none); fresh reads from the leader
// (a rotation), else stale.
func (s *Store) AppSentryKey(app string, fresh bool) (*SentryKey, error) {
	q := Stale
	if fresh {
		q = nil
	}
	metas, _, err := s.c.Variables().PrefixList(sentryKeysPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	var out *SentryKey
	for _, m := range metas {
		k, err := s.sentryKey(m.Path[len(sentryKeysPrefix):], q)
		if err == nil && k != nil && k.App == app && (out == nil || k.Created.After(out.Created)) {
			out = k
		}
	}
	return out, nil
}

// PutSentryKey stores a key.
func (s *Store) PutSentryKey(k *SentryKey) error {
	b, _ := json.Marshal(k)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: sentryKeysPrefix + k.Hash, Items: api.VariableItems{"key": string(b)}}, nil)
	return err
}

// DeleteSentryKeys removes an app's keys (revoked, rotated or the app
// removed); keep is a hash left in place.
func (s *Store) DeleteSentryKeys(app, keep string) {
	metas, _, err := s.c.Variables().PrefixList(sentryKeysPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return
	}
	for _, m := range metas {
		hash := m.Path[len(sentryKeysPrefix):]
		if hash == keep {
			continue
		}
		if k, err := s.sentryKey(hash, nil); err == nil && k != nil && k.App == app {
			_, _ = s.c.Variables().Delete(m.Path, nil)
		}
	}
}

// SDKErrorRecent is the groups SDK events made new (fresh: from the leader).
func (s *Store) SDKErrorRecent(fresh bool) ([]ErrorRecent, error) {
	q := Stale
	if fresh {
		q = nil
	}
	v, _, err := s.c.Variables().Peek(errTrackSDKPath, q)
	if err != nil || v == nil {
		return nil, err
	}
	var out []ErrorRecent
	_ = json.Unmarshal([]byte(v.Items["recent"]), &out)
	return out, nil
}

// AddSDKErrorRecent adds groups that became new, check-and-set (ingest
// on any replica writes it); prune keeps what is still recent.
func (s *Store) AddSDKErrorRecent(add []ErrorRecent, prune func([]ErrorRecent) []ErrorRecent) error {
	for range 8 {
		v, _, err := s.c.Variables().Peek(errTrackSDKPath, nil)
		if err != nil {
			return err
		}
		var cur []ErrorRecent
		var idx uint64
		if v != nil {
			idx = v.ModifyIndex
			_ = json.Unmarshal([]byte(v.Items["recent"]), &cur)
		}
		next := prune(append(cur, add...))
		b, _ := json.Marshal(next)
		nv := &api.Variable{Path: errTrackSDKPath, ModifyIndex: idx, Items: api.VariableItems{"recent": string(b)}}
		if idx == 0 {
			_, _, err = s.c.Variables().CheckedCreate(nv, nil)
		} else {
			_, _, err = s.c.Variables().CheckedUpdate(nv, nil)
		}
		if err == nil {
			return nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return errors.New("error tracking: too many concurrent writes")
}
