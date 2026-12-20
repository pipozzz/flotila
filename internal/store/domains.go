package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// Custom domain verification (app.DomainSettings, app.DomainClaim): the
// cluster's settings in one variable, each project's claims in its own.
const (
	domainSettingsPath = "flotila/domain-settings"
	domainClaimsPrefix = "flotila/domain-claims/"
)

// GetDomainSettings reads the settings from the leader (a zero value
// when none are stored: verification off).
func (s *Store) GetDomainSettings() (*app.DomainSettings, error) {
	v, _, err := s.c.Variables().Peek(domainSettingsPath, nil)
	if err != nil {
		return nil, err
	}
	var d app.DomainSettings
	if v != nil {
		if err := json.Unmarshal([]byte(v.Items["settings"]), &d); err != nil {
			return nil, fmt.Errorf("decode domain settings: %w", err)
		}
	}
	return &d, nil
}

// PutDomainSettings stores the settings.
func (s *Store) PutDomainSettings(d *app.DomainSettings) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Update(&api.Variable{Path: domainSettingsPath, Items: api.VariableItems{"settings": string(b)}}, nil)
	return err
}

func decodeClaims(v *api.Variable) []app.DomainClaim {
	var out []app.DomainClaim
	if v != nil {
		json.Unmarshal([]byte(v.Items["claims"]), &out)
	}
	return out
}

// DomainClaims reads one project's claims from the leader.
func (s *Store) DomainClaims(project string) ([]app.DomainClaim, error) {
	v, _, err := s.c.Variables().Peek(domainClaimsPrefix+project, nil)
	if err != nil {
		return nil, err
	}
	return decodeClaims(v), nil
}

// AllDomainClaims reads every project's claims from the leader (the
// checks that compare projects must see a claim verified a moment ago).
func (s *Store) AllDomainClaims() (map[string][]app.DomainClaim, error) {
	metas, _, err := s.c.Variables().PrefixList(domainClaimsPrefix, nil)
	if err != nil {
		return nil, err
	}
	out := map[string][]app.DomainClaim{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil {
			return nil, err
		}
		if cs := decodeClaims(v); len(cs) > 0 {
			out[strings.TrimPrefix(m.Path, domainClaimsPrefix)] = cs
		}
	}
	return out, nil
}

// UpdateDomainClaims changes a project's claims with check-and-set (an
// error from fn is returned as is; no claims left removes the variable).
func (s *Store) UpdateDomainClaims(project string, fn func([]app.DomainClaim) ([]app.DomainClaim, error)) error {
	path := domainClaimsPrefix + project
	for range 5 {
		v, _, err := s.c.Variables().Peek(path, nil)
		if err != nil {
			return err
		}
		var idx uint64
		if v != nil {
			idx = v.ModifyIndex
		}
		cs, err := fn(decodeClaims(v))
		if err != nil {
			return err
		}
		if len(cs) == 0 {
			if v == nil {
				return nil
			}
			_, err = s.c.Variables().CheckedDelete(path, idx, nil)
		} else {
			b, _ := json.Marshal(cs)
			rec := &api.Variable{Path: path, Items: api.VariableItems{"claims": string(b)}, ModifyIndex: idx}
			if idx == 0 {
				_, _, err = s.c.Variables().CheckedCreate(rec, nil)
			} else {
				_, _, err = s.c.Variables().CheckedUpdate(rec, nil)
			}
		}
		if err == nil {
			return nil
		}
		if !errors.As(err, new(api.ErrCASConflict)) {
			return err
		}
	}
	return errors.New("domain claims keep changing; try again")
}

// DeleteDomainClaims removes a project's claims (the project is gone).
func (s *Store) DeleteDomainClaims(project string) error {
	_, err := s.c.Variables().Delete(domainClaimsPrefix+project, nil)
	return err
}
