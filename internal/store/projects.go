package store

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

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
	var out []*app.Project
	for _, m := range metas {
		p, err := s.GetProject(strings.TrimPrefix(m.Path, projectPrefix))
		if err != nil {
			return nil, err
		}
		out = append(out, p)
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
