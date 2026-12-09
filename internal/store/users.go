package store

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/auth"
)

const (
	userPrefix  = "flotila/users/"
	tokenPrefix = "flotila/tokens/"
	systemPath  = "flotila/system"
)

// GetUser returns the user record (ErrNotFound if none).
func (s *Store) GetUser(name string) (*auth.User, error) {
	v, _, err := s.c.Variables().Peek(userPrefix+name, Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var u auth.User
	if err := json.Unmarshal([]byte(v.Items["user"]), &u); err != nil {
		return nil, fmt.Errorf("decode user %s: %w", name, err)
	}
	return &u, nil
}

func (s *Store) PutUser(u *auth.User) error {
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: userPrefix + u.Name, Items: api.VariableItems{"user": string(b)}}, nil)
	return err
}

// DeleteUser removes the user and all of their API tokens.
func (s *Store) DeleteUser(name string) error {
	toks, err := s.ListTokens(name)
	if err != nil {
		return err
	}
	for _, t := range toks {
		if err := s.DeleteToken(name, t.ID); err != nil {
			return err
		}
	}
	_, err = s.c.Variables().Delete(userPrefix+name, nil)
	return err
}

func (s *Store) ListUsers() ([]*auth.User, error) {
	metas, _, err := s.c.Variables().PrefixList(userPrefix, Stale)
	if err != nil {
		return nil, err
	}
	out := []*auth.User{}
	for _, m := range metas {
		if u, err := s.GetUser(strings.TrimPrefix(m.Path, userPrefix)); err == nil {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// HasUsers reports whether any user exists (auth is then mandatory).
func (s *Store) HasUsers() (bool, error) {
	metas, _, err := s.c.Variables().PrefixList(userPrefix, Stale)
	return len(metas) > 0, err
}

func tokenPath(user, id string) string { return tokenPrefix + user + "/" + id }

func (s *Store) PutToken(user string, t auth.Token) error {
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: tokenPath(user, t.ID), Items: api.VariableItems{"token": string(b)}}, nil)
	return err
}

func (s *Store) GetToken(user, id string) (*auth.Token, error) {
	v, _, err := s.c.Variables().Peek(tokenPath(user, id), Stale)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var t auth.Token
	if err := json.Unmarshal([]byte(v.Items["token"]), &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) DeleteToken(user, id string) error {
	_, err := s.c.Variables().Delete(tokenPath(user, id), nil)
	return err
}

func (s *Store) ListTokens(user string) ([]auth.Token, error) {
	metas, _, err := s.c.Variables().PrefixList(tokenPrefix+user+"/", Stale)
	if err != nil {
		return nil, err
	}
	out := []auth.Token{}
	for _, m := range metas {
		if t, err := s.GetToken(user, strings.TrimPrefix(m.Path, tokenPrefix+user+"/")); err == nil {
			out = append(out, *t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

// SessionKey returns the cluster-wide cookie signing key, creating it on
// first use. Check-and-set, so two replicas starting together agree on one.
func (s *Store) SessionKey() ([]byte, error) {
	for range 3 {
		v, _, err := s.c.Variables().Peek(systemPath, nil)
		if err != nil {
			return nil, err
		}
		if v != nil && v.Items["session_key"] != "" {
			return hex.DecodeString(v.Items["session_key"])
		}
		nv := &api.Variable{Path: systemPath, Items: api.VariableItems{"session_key": auth.NewKey()}}
		if v != nil {
			nv.ModifyIndex = v.ModifyIndex
			for k, val := range v.Items {
				nv.Items[k] = val
			}
			nv.Items["session_key"] = auth.NewKey()
		}
		if _, _, err := s.c.Variables().CheckedCreate(nv, nil); err == nil {
			return hex.DecodeString(nv.Items["session_key"])
		}
		// lost the race (or transient error): read again
	}
	return nil, fmt.Errorf("could not create session key")
}
