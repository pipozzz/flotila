package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const secretStorePrefix = "flotila/secretstores/"

// The credentials of a store, each in its own item (json:"-" in the spec).
var secretStoreCreds = []string{"token", "role_id", "secret_id", "client_id", "client_secret"}

func secretCredPtrs(st *app.SecretStore) []*string {
	return []*string{&st.Token, &st.RoleID, &st.SecretID, &st.ClientID, &st.ClientSecret}
}

// GetSecretStore reads a project's store with its credentials.
func (s *Store) GetSecretStore(project, name string) (*app.SecretStore, error) {
	v, _, err := s.c.Variables().Peek(secretStorePrefix+project+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return decodeSecretStore(v.Items)
}

func decodeSecretStore(items api.VariableItems) (*app.SecretStore, error) {
	var st app.SecretStore
	if err := json.Unmarshal([]byte(items["spec"]), &st); err != nil {
		return nil, fmt.Errorf("decode secret store: %w", err)
	}
	for i, p := range secretCredPtrs(&st) {
		*p = items[secretStoreCreds[i]]
	}
	return &st, nil
}

// PutSecretStore writes a store with its credentials.
func (s *Store) PutSecretStore(st *app.SecretStore) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	items := api.VariableItems{"spec": string(b)}
	for i, p := range secretCredPtrs(st) {
		if *p != "" {
			items[secretStoreCreds[i]] = *p
		}
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: secretStorePrefix + st.Project + "/" + st.Name, Items: items}, nil)
	return err
}

func (s *Store) DeleteSecretStore(project, name string) error {
	_, err := s.c.Variables().Delete(secretStorePrefix+project+"/"+name, nil)
	return err
}

// ListSecretStores lists a project's stores (all of them with project ""),
// with their credentials.
func (s *Store) ListSecretStores(project string) ([]*app.SecretStore, error) {
	prefix := secretStorePrefix
	if project != "" {
		prefix += project + "/"
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, nil)
	if err != nil {
		return nil, err
	}
	out := []*app.SecretStore{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		st, err := decodeSecretStore(v.Items)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Project+"/"+out[i].Name < out[j].Project+"/"+out[j].Name
	})
	return out, nil
}

// TakeSecretsLease: one replica at a time refreshes the env of apps that
// reference external secrets.
func (s *Store) TakeSecretsLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/secretrefresh/lease", owner, now, until)
}

// TakeCanaryLease: one replica at a time auto-promotes and auto-aborts
// canary deployments.
func (s *Store) TakeCanaryLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/canary/lease", owner, now, until)
}
