package store

import (
	"encoding/json"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const policiesPath = "flotila/policies"

// GlobalPolicies are the guardrails for every project (app.Policy).
func (s *Store) GlobalPolicies() ([]app.Policy, error) {
	v, _, err := s.c.Variables().Peek(policiesPath, nil)
	if err != nil {
		v, _, err = s.c.Variables().Peek(policiesPath, Stale)
	}
	if err != nil || v == nil {
		return nil, err
	}
	var ps []app.Policy
	return ps, json.Unmarshal([]byte(v.Items["policies"]), &ps)
}

// PutGlobalPolicies replaces them; an empty list removes the record.
func (s *Store) PutGlobalPolicies(ps []app.Policy) error {
	if len(ps) == 0 {
		_, err := s.c.Variables().Delete(policiesPath, nil)
		return err
	}
	b, err := json.Marshal(ps)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: policiesPath, Items: api.VariableItems{"policies": string(b)}}, nil)
	return err
}
