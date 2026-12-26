package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const projectPrefix = "flotila/projects/"

// GetProject returns a project with its environments.
func (s *Store) GetProject(name string) (*app.Project, error) {
	// Read from the leader: a project just changed (e.g. an environment
	// added) must be seen by the next request. Stale only without a leader.
	v, _, err := s.c.Variables().Peek(projectPrefix+name, nil)
	if err != nil {
		if v, _, err = s.c.Variables().Peek(projectPrefix+name, Stale); err != nil {
			return nil, err
		}
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var p app.Project
	if err := json.Unmarshal([]byte(v.Items["project"]), &p); err != nil {
		return nil, fmt.Errorf("decode project %s: %w", name, err)
	}
	p.Name = name
	return &p, nil
}

// PutProject writes a project.
func (s *Store) PutProject(p *app.Project) error {
	if p.Expect != 0 {
		// The caller checked the record at that index: what it carries of
		// an archive is what it read.
		return s.writeProject(p)
	}
	// An unchecked write keeps the archive state of the record it replaces
	// (only UpdateProject changes it), check-and-set on that record.
	for range 10 {
		v, _, err := s.c.Variables().Peek(projectPrefix+p.Name, nil)
		if err != nil {
			return err
		}
		if v != nil {
			var cur app.Project
			if err := json.Unmarshal([]byte(v.Items["project"]), &cur); err == nil {
				p.Archived, p.Unarchived = cur.Archived, cur.Unarchived
			}
			p.Expect = v.ModifyIndex
		}
		if err := s.writeProject(p); errors.Is(err, ErrConflict) {
			continue
		} else {
			return err
		}
	}
	return ErrConflict
}

func (s *Store) writeProject(p *app.Project) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := s.writeRecord(&api.Variable{Path: projectPrefix + p.Name, Items: api.VariableItems{"project": string(b)}}, p.Expect); err != nil {
		return err
	}
	p.Expect = 0 // checked once
	return nil
}

// DeleteProject removes a project record (its apps and databases must be gone).
func (s *Store) DeleteProject(name string) error {
	_, err := s.c.Variables().Delete(projectPrefix+name, nil)
	return err
}

// ListProjects returns every project, sorted by name.
func (s *Store) ListProjects() ([]*app.Project, error) {
	metas, _, err := s.c.Variables().PrefixList(projectPrefix, &api.QueryOptions{AllowStale: true})
	if err != nil {
		return nil, err
	}
	out := make([]*app.Project, len(metas))
	errs := make([]error, len(metas))
	each(len(metas), func(i int) { out[i], errs[i] = s.GetProject(strings.TrimPrefix(metas[i].Path, projectPrefix)) })
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		out = nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// EnsureEnvironment creates the project and/or environment if missing.
// Used for records from before projects, which name projects only as labels.
func (s *Store) EnsureEnvironment(project, env string) error {
	p, err := s.GetProject(project)
	if err == ErrNotFound {
		p = &app.Project{Name: project}
	} else if err != nil {
		return err
	}
	for _, e := range p.Environments {
		if e == env {
			return nil
		}
	}
	p.Environments = append(p.Environments, env)
	return s.PutProject(p)
}

// UpdateProject changes a project check-and-set: fn edits the record read
// from the leader (ErrNoChange: nothing to write); a conflict reads again.
func (s *Store) UpdateProject(name string, fn func(*app.Project) error) (*app.Project, error) {
	for range 10 {
		v, _, err := s.c.Variables().Peek(projectPrefix+name, nil)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, ErrNotFound
		}
		var p app.Project
		if err := json.Unmarshal([]byte(v.Items["project"]), &p); err != nil {
			return nil, fmt.Errorf("decode project %s: %w", name, err)
		}
		p.Name = name
		if err := fn(&p); err != nil {
			return &p, err
		}
		p.Expect = v.ModifyIndex
		if err := s.writeProject(&p); errors.Is(err, ErrConflict) {
			continue
		} else if err != nil {
			return nil, err
		}
		return &p, nil
	}
	return nil, ErrConflict
}

// TakeArchiveLease: the replica that advances archives (final backups).
func (s *Store) TakeArchiveLease(owner string, now, until time.Time) (bool, error) {
	return s.takeLease("flotila/project-archive-lease", owner, now, until)
}
