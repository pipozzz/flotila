package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

const crowdsecPath = "flotila/crowdsec"

// CrowdSec is the setting of CrowdSec at the edge. The secrets live in
// their own items: the bouncer key, the machine password and the console
// enrollment key (write-only).
type CrowdSec struct {
	Enabled      bool      `json:"enabled"`
	Community    bool      `json:"community"` // Central API: share signals, get the community blocklist
	EnrollKeySet bool      `json:"enroll_key_set"`
	Allow        []string  `json:"allow"` // addresses and CIDRs never blocked
	Updated      time.Time `json:"updated,omitzero"`
	UpdatedBy    string    `json:"updated_by,omitempty"`

	BouncerKey string `json:"-"`
	Password   string `json:"-"`
	EnrollKey  string `json:"-"`
	Index      uint64 `json:"-"`
}

func (s *Store) GetCrowdSec() (*CrowdSec, error) {
	v, _, err := s.c.Variables().Peek(crowdsecPath, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var c CrowdSec
	if err := json.Unmarshal([]byte(v.Items["crowdsec"]), &c); err != nil {
		return nil, fmt.Errorf("decode crowdsec: %w", err)
	}
	c.BouncerKey, c.Password, c.EnrollKey = v.Items["bouncer_key"], v.Items["password"], v.Items["enroll_key"]
	c.EnrollKeySet = c.EnrollKey != ""
	if c.Allow == nil {
		c.Allow = []string{}
	}
	c.Index = v.ModifyIndex
	return &c, nil
}

// PutCrowdSec writes with check-and-set on Index (0: create).
func (s *Store) PutCrowdSec(c *CrowdSec) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	items := api.VariableItems{"crowdsec": string(b), "bouncer_key": c.BouncerKey, "password": c.Password}
	if c.EnrollKey != "" {
		items["enroll_key"] = c.EnrollKey
	}
	v := &api.Variable{Path: crowdsecPath, Items: items, ModifyIndex: c.Index}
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

// PutJobVar replaces the variable nomad/jobs/<job> in a namespace (a
// platform job's own secrets); no items deletes it.
func (s *Store) PutJobVar(ns, job string, items map[string]string) error {
	path := "nomad/jobs/" + job
	w := &api.WriteOptions{Namespace: ns}
	if len(items) == 0 {
		_, err := s.c.Variables().Delete(path, w)
		return err
	}
	_, _, err := s.c.Variables().Create(&api.Variable{Namespace: ns, Path: path, Items: items}, w)
	return err
}
