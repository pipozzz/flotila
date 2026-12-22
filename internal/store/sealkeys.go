package store

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/seal"
)

// sealKeyPath keeps the cluster's key pairs for sealed env values: item
// "keys", a JSON list newest (the one sealing uses) first; older keys stay
// so values sealed with them still open. Only the control plane reads it.
const sealKeyPath = "flotila/seal-key"

// SealKeys reads the key pairs, newest first (none: nil), from the leader.
func (s *Store) SealKeys() ([]seal.Key, error) {
	keys, _, err := s.sealKeys()
	return keys, err
}

func (s *Store) sealKeys() ([]seal.Key, *api.Variable, error) {
	v, _, err := s.c.Variables().Peek(sealKeyPath, nil)
	if err != nil || v == nil {
		return nil, nil, err
	}
	var keys []seal.Key
	if err := json.Unmarshal([]byte(v.Items["keys"]), &keys); err != nil {
		return nil, nil, err
	}
	return keys, v, nil
}

func (s *Store) putSealKeys(v *api.Variable, keys []seal.Key) error {
	b, _ := json.Marshal(keys)
	if v == nil {
		v = &api.Variable{Path: sealKeyPath}
	}
	v.Items = api.VariableItems{"keys": string(b)}
	return s.checkedPut(v)
}

// EnsureSealKey returns the key pairs, storing a new one when there are
// none (one key even when replicas race).
func (s *Store) EnsureSealKey() ([]seal.Key, error) {
	for range 3 {
		keys, v, err := s.sealKeys()
		if err != nil || len(keys) > 0 {
			return keys, err
		}
		k, err := seal.NewKey()
		if err != nil {
			return nil, err
		}
		if err := s.putSealKeys(v, []seal.Key{k}); err == nil {
			return []seal.Key{k}, nil
		}
	}
	return s.SealKeys()
}

// RotateSealKey puts a new key pair first; the older ones stay.
func (s *Store) RotateSealKey() ([]seal.Key, error) {
	for range 3 {
		keys, v, err := s.sealKeys()
		if err != nil {
			return nil, err
		}
		k, err := seal.NewKey()
		if err != nil {
			return nil, err
		}
		keys = append([]seal.Key{k}, keys...)
		if err := s.putSealKeys(v, keys); err == nil {
			return keys, nil
		}
	}
	return nil, errors.New("seal key: changed concurrently, try again")
}

// ErrCurrentSealKey: the newest key cannot be deleted (rotate first).
var ErrCurrentSealKey = errors.New("this is the current key: rotate first, then delete it")

// DeleteSealKey removes an older key pair: values sealed with it no
// longer open.
func (s *Store) DeleteSealKey(id string) ([]seal.Key, error) {
	for range 3 {
		keys, v, err := s.sealKeys()
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(keys, func(k seal.Key) bool { return k.ID == id })
		switch {
		case i < 0:
			return nil, ErrNotFound
		case i == 0:
			return nil, ErrCurrentSealKey
		}
		keys = slices.Delete(keys, i, i+1)
		if err := s.putSealKeys(v, keys); err == nil {
			return keys, nil
		}
	}
	return nil, errors.New("seal key: changed concurrently, try again")
}
