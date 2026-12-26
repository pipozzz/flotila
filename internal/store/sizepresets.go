package store

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const sizePresetsPath = "flotila/size-presets"

// GetSizePresets is the stored size presets (nil when none are stored:
// the defaults apply).
func (s *Store) GetSizePresets() (*app.SizePresets, error) {
	// From the leader (a PUT checks the index read here); stale only
	// without one.
	v, _, err := s.c.Variables().Peek(sizePresetsPath, nil)
	if err != nil {
		if v, _, err = s.c.Variables().Peek(sizePresetsPath, Stale); err != nil {
			return nil, err
		}
	}
	if v == nil {
		return nil, nil
	}
	var p app.SizePresets
	if err := json.Unmarshal([]byte(v.Items["presets"]), &p); err != nil {
		return nil, fmt.Errorf("decode size presets: %w", err)
	}
	if err := p.Validate(); err != nil { // a hand-edited variable
		return nil, fmt.Errorf("size presets: %w", err)
	}
	p.Version = v.ModifyIndex
	return &p, nil
}

// PutSizePresets stores the size presets check-and-set on p.Version (0: none
// stored; ErrChanged when another write came first). nil removes them:
// back to the defaults.
func (s *Store) PutSizePresets(p *app.SizePresets) error {
	if p == nil {
		_, err := s.c.Variables().Delete(sizePresetsPath, nil)
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, _, err = s.c.Variables().CheckedUpdate(&api.Variable{Path: sizePresetsPath, Items: api.VariableItems{"presets": string(b)}, ModifyIndex: p.Version}, nil)
	if errors.As(err, new(api.ErrCASConflict)) {
		return ErrChanged
	}
	return err
}

// DropProjectSizes removes a project's overrides from the size presets
// (when its project is deleted, so a new project of that name starts from
// the cluster's sizes), retrying a check-and-set conflict.
func (s *Store) DropProjectSizes(project string) error {
	for i := 0; i < 5; i++ {
		p, err := s.GetSizePresets()
		if err != nil || p == nil {
			return err
		}
		if _, ok := p.Projects[project]; !ok {
			return nil
		}
		delete(p.Projects, project)
		if err = s.PutSizePresets(p); !errors.Is(err, ErrChanged) {
			return err
		}
	}
	return ErrChanged
}
