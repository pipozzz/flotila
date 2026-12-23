package store

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
)

// RegistryProject: a project's two logins in the managed build registry
// (server/registry_projects.go). Builds of the project push with the push
// login, its apps pull with the pull login; zot's access control limits
// both to the project's repositories. Only the control plane reads this
// variable: build and app tasks get copies in their own paths. The hashes
// are kept so the registry's htpasswd is rebuilt without new salts (which
// would rewrite the file on every pass).
type RegistryProject struct {
	Project      string    `json:"project"`
	PushUser     string    `json:"push_user"`
	PushPassword string    `json:"push_password"`
	PushHash     string    `json:"push_hash"`
	PullUser     string    `json:"pull_user"`
	PullPassword string    `json:"pull_password"`
	PullHash     string    `json:"pull_hash"`
	Created      time.Time `json:"created"`
	Rotated      time.Time `json:"rotated,omitempty"`
	RotatedBy    string    `json:"rotated_by,omitempty"`

	index uint64
}

const registryProjectPrefix = "flotila/registry/projects/"

// GetRegistryProject reads a project's logins from the leader (ErrNotFound:
// none yet).
func (s *Store) GetRegistryProject(project string) (*RegistryProject, error) {
	v, _, err := s.c.Variables().Peek(registryProjectPrefix+project, nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	var r RegistryProject
	if err := json.Unmarshal([]byte(v.Items["users"]), &r); err != nil {
		return nil, err
	}
	r.Project, r.index = project, v.ModifyIndex
	return &r, nil
}

// PutRegistryProject writes the record check-and-set: a new one only if
// there is none, a read one only if unchanged since (ErrConflict).
func (s *Store) PutRegistryProject(r *RegistryProject) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	v := &api.Variable{Path: registryProjectPrefix + r.Project, Items: api.VariableItems{"users": string(b)}, ModifyIndex: r.index}
	if err := s.checkedPut(v); err != nil {
		return casErr(err)
	}
	return nil
}

func (s *Store) DeleteRegistryProject(project string) error {
	_, err := s.c.Variables().Delete(registryProjectPrefix+project, nil)
	return err
}

// ListRegistryProjects reads every project's logins from the leader,
// sorted by project.
func (s *Store) ListRegistryProjects() ([]*RegistryProject, error) {
	metas, _, err := s.c.Variables().PrefixList(registryProjectPrefix, nil)
	if err != nil {
		return nil, err
	}
	out := []*RegistryProject{}
	for _, m := range metas {
		r, err := s.GetRegistryProject(strings.TrimPrefix(m.Path, registryProjectPrefix))
		if errors.Is(err, ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out, nil
}
