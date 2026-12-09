package store

import (
	"strings"

	"github.com/hashicorp/nomad/api"
)

const templatePrefix = "flotila/templates/"

// Custom templates are stored as their YAML source.

func (s *Store) GetTemplate(name string) ([]byte, error) {
	v, err := s.peekFresh(templatePrefix + name)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return []byte(v.Items["yaml"]), nil
}

func (s *Store) PutTemplate(name string, src []byte) error {
	_, _, err := s.c.Variables().Create(&api.Variable{Path: templatePrefix + name, Items: api.VariableItems{"yaml": string(src)}}, nil)
	return err
}

func (s *Store) DeleteTemplate(name string) error {
	_, err := s.c.Variables().Delete(templatePrefix+name, nil)
	return err
}

func (s *Store) ListTemplates() ([]string, error) {
	// From the leader: a template saved a moment ago must be listed.
	metas, _, err := s.c.Variables().PrefixList(templatePrefix, nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range metas {
		out = append(out, strings.TrimPrefix(m.Path, templatePrefix))
	}
	return out, nil
}
