package store

import (
	"encoding/json"
	"fmt"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
)

// appsDomainPath holds the cluster's apps domain (app.AppsDomain).
const appsDomainPath = "flotila/apps-domain"

// GetAppsDomain reads the setting from the leader (a zero value when none
// is stored: off).
func (s *Store) GetAppsDomain() (*app.AppsDomain, error) {
	v, _, err := s.c.Variables().Peek(appsDomainPath, nil)
	if err != nil {
		return nil, err
	}
	var d app.AppsDomain
	if v != nil {
		if st := v.Items["settings"]; st != "" {
			if err := json.Unmarshal([]byte(st), &d); err != nil {
				return nil, fmt.Errorf("decode apps domain: %w", err)
			}
		}
		// The item "domain" wins (bootstrap.sh writes just that one).
		if dom := app.NormalizeAppsDomain(v.Items["domain"]); dom != "" {
			d.Domain = dom
		}
	}
	return &d, nil
}

// PutAppsDomain stores the setting ("" removes it).
func (s *Store) PutAppsDomain(d *app.AppsDomain) error {
	if d.Domain == "" {
		_, err := s.c.Variables().Delete(appsDomainPath, nil)
		return err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().Update(&api.Variable{Path: appsDomainPath, Items: api.VariableItems{"settings": string(b), "domain": d.Domain}}, nil)
	return err
}
