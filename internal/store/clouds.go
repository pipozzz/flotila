package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

const cloudPrefix = "flotila/clouds/"

// CloudAccount is an API token of a cloud provider (a Hetzner Cloud
// project or a DigitalOcean team). Autoscaling groups name the account they make servers in.
type CloudAccount struct {
	Name      string    `json:"name"`
	Provider  string    `json:"provider"`        // hetzner | digitalocean
	Token     string    `json:"token,omitempty"` // write-only, in its own item
	TokenSet  bool      `json:"token_set"`
	Created   time.Time `json:"created,omitzero"`
	CreatedBy string    `json:"created_by,omitempty"`
	Updated   time.Time `json:"updated,omitzero"`
	Index     uint64    `json:"-"`
}

func (s *Store) GetCloud(name string) (*CloudAccount, error) {
	v, _, err := s.c.Variables().Peek(cloudPrefix+name, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var c CloudAccount
	if err := json.Unmarshal([]byte(v.Items["cloud"]), &c); err != nil {
		return nil, fmt.Errorf("decode cloud account %s: %w", name, err)
	}
	if c.Provider == "" {
		c.Provider = "hetzner"
	}
	c.Token = v.Items["token"]
	c.TokenSet = c.Token != ""
	c.Index = v.ModifyIndex
	return &c, nil
}

// PutCloud writes with check-and-set on Index (0: create).
func (s *Store) PutCloud(c *CloudAccount) error {
	rec := *c
	rec.Token = ""
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: cloudPrefix + c.Name, Items: api.VariableItems{"cloud": string(b), "token": c.Token}, ModifyIndex: c.Index}
	var out *api.Variable
	if c.Index == 0 {
		out, _, err = s.c.Variables().CheckedCreate(v, nil)
	} else {
		out, _, err = s.c.Variables().CheckedUpdate(v, nil)
	}
	if err == nil {
		c.Index = out.ModifyIndex
	}
	return err
}

func (s *Store) DeleteCloud(name string) error {
	_, err := s.c.Variables().Delete(cloudPrefix+name, nil)
	return err
}

func (s *Store) ListClouds() ([]*CloudAccount, error) {
	metas, _, err := s.c.Variables().PrefixList(cloudPrefix, nil)
	if err != nil {
		return nil, err
	}
	out := []*CloudAccount{}
	for _, m := range metas {
		c, err := s.GetCloud(strings.TrimPrefix(m.Path, cloudPrefix))
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
