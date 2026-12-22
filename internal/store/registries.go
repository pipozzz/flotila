package store

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const registryPrefix = "flotila/registries/"

// Registry holds pull credentials for one image registry host. Password is
// write-only in the API.
type Registry struct {
	Host     string `json:"host"` // ghcr.io, registry.example.com:5000
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
}

// registryKey maps a host to a variable path segment (no dots or colons in
// paths; hostnames have no underscores or tildes, so it is reversible).
func registryKey(host string) string {
	return strings.NewReplacer(".", "_", ":", "~").Replace(host)
}

func (s *Store) GetRegistry(host string) (*Registry, error) {
	v, err := s.peekFresh(registryPrefix + registryKey(host))
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var r Registry
	return &r, json.Unmarshal([]byte(v.Items["registry"]), &r)
}

func (s *Store) PutRegistry(r *Registry) error {
	b, _ := json.Marshal(r)
	_, _, err := s.c.Variables().Create(&api.Variable{Path: registryPrefix + registryKey(r.Host), Items: api.VariableItems{"registry": string(b)}}, nil)
	return err
}

func (s *Store) DeleteRegistry(host string) error {
	_, err := s.c.Variables().Delete(registryPrefix+registryKey(host), nil)
	return err
}

// ListRegistries returns every registry with its password (callers strip it).
func (s *Store) ListRegistries() ([]*Registry, error) {
	metas, _, err := s.c.Variables().PrefixList(registryPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := []*Registry{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, Stale)
		if err != nil || v == nil {
			continue
		}
		var r Registry
		if json.Unmarshal([]byte(v.Items["registry"]), &r) == nil {
			out = append(out, &r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out, nil
}

const registrySetupLease = "flotila/registry/setup-lease"

// TakeRegistrySetupLease: one replica at a time sets up the managed build
// registry (logins, install).
func (s *Store) TakeRegistrySetupLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease(registrySetupLease, owner, now, until)
}
