package store

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const logDrainPrefix = "flotila/log-drains/"

// GetLogDrain reads a project's drain with its credentials (from the
// leader: a drain written a moment ago is seen).
func (s *Store) GetLogDrain(project, name string) (*app.LogDrain, error) {
	v, _, err := s.c.Variables().Peek(logDrainPrefix+project+"/"+name, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return decodeLogDrain(v.Items)
}

func decodeLogDrain(items api.VariableItems) (*app.LogDrain, error) {
	var d app.LogDrain
	if err := json.Unmarshal([]byte(items["spec"]), &d); err != nil {
		return nil, fmt.Errorf("decode log drain: %w", err)
	}
	d.Token, d.Password = items["token"], items["password"]
	return &d, nil
}

// PutLogDrain writes a drain with its credentials, each in its own item.
func (s *Store) PutLogDrain(d *app.LogDrain) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	items := api.VariableItems{"spec": string(b)}
	if d.Token != "" {
		items["token"] = d.Token
	}
	if d.Password != "" {
		items["password"] = d.Password
	}
	_, _, err = s.c.Variables().Create(&api.Variable{Path: logDrainPrefix + d.Project + "/" + d.Name, Items: items}, nil)
	return err
}

func (s *Store) DeleteLogDrain(project, name string) error {
	_, err := s.c.Variables().Delete(logDrainPrefix+project+"/"+name, nil)
	return err
}

// ListLogDrains lists a project's drains (every project's with ""), with
// their credentials.
func (s *Store) ListLogDrains(project string) ([]*app.LogDrain, error) {
	prefix := logDrainPrefix
	if project != "" {
		prefix += project + "/"
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, nil)
	if err != nil {
		return nil, err
	}
	out := []*app.LogDrain{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		d, err := decodeLogDrain(v.Items)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID() < out[j].ID() })
	return out, nil
}
