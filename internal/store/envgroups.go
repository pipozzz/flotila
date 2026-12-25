package store

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

const envGroupPrefix = "flotila/envgroups/"

// projectWide is the path segment of groups for every environment ("_" is
// no valid environment name).
const projectWide = "_"

func envGroupPath(project, env, name string) string {
	if env == "" {
		env = projectWide
	}
	return envGroupPrefix + project + "/" + env + "/" + name
}

// GetEnvGroup reads a group with its values (env "" = the project-wide one).
func (s *Store) GetEnvGroup(project, env, name string) (*app.EnvGroup, error) {
	v, _, err := s.c.Variables().Peek(envGroupPath(project, env, name), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	return decodeEnvGroup(v.Items)
}

func decodeEnvGroup(items api.VariableItems) (*app.EnvGroup, error) {
	var g app.EnvGroup
	if err := json.Unmarshal([]byte(items["spec"]), &g); err != nil {
		return nil, fmt.Errorf("decode env group: %w", err)
	}
	g.Env = map[string]string{}
	if e := items["env"]; e != "" {
		if err := json.Unmarshal([]byte(e), &g.Env); err != nil {
			return nil, fmt.Errorf("decode env group %s: %w", g.Name, err)
		}
	}
	return &g, nil
}

// PutEnvGroup writes a group with its values, and in the item "keys" when
// each key last changed (EnvKeyChange; groups written before it get the
// group's creation as an estimate).
func (s *Store) PutEnvGroup(g *app.EnvGroup) error {
	spec := *g
	spec.Env = nil
	b, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	env, err := json.Marshal(g.Env)
	if err != nil {
		return err
	}
	path := envGroupPath(g.Project, g.Environment, g.Name)
	old, _, err := s.c.Variables().Peek(path, nil)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	var oldEnv map[string]string
	var recorded map[string]EnvKeyChange
	if old != nil {
		if og, err := decodeEnvGroup(old.Items); err == nil {
			oldEnv = og.Env
		}
		recorded = groupKeyChanges(old, slices.Collect(maps.Keys(oldEnv)))
	}
	added, changed, removed := envDiff(oldEnv, g.Env)
	keys, _ := json.Marshal(moveKeyChanges(recorded, added, changed, removed, now))
	_, _, err = s.c.Variables().Create(&api.Variable{
		Path:  path,
		Items: api.VariableItems{"spec": string(b), "env": string(env), "keys": string(keys)},
	}, nil)
	return err
}

// groupKeyChanges: when each of a group variable's keys last changed.
func groupKeyChanges(v *api.Variable, keys []string) map[string]EnvKeyChange {
	var recorded map[string]EnvKeyChange
	if k := v.Items["keys"]; k != "" {
		_ = json.Unmarshal([]byte(k), &recorded)
	}
	fallback := nanoTime(v.CreateTime)
	if fallback.IsZero() {
		fallback = time.Now().UTC()
	}
	return keyChanges(recorded, nil, keys, fallback)
}

// EnvGroupKeyChanges: when each key of a group last changed (names only).
func (s *Store) EnvGroupKeyChanges(project, env, name string) (map[string]EnvKeyChange, error) {
	v, _, err := s.c.Variables().Peek(envGroupPath(project, env, name), nil)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, ErrNotFound
	}
	g, err := decodeEnvGroup(v.Items)
	if err != nil {
		return nil, err
	}
	return withCredentials(groupKeyChanges(v, slices.Collect(maps.Keys(g.Env))), g.Env), nil
}

func (s *Store) DeleteEnvGroup(project, env, name string) error {
	_, err := s.c.Variables().Delete(envGroupPath(project, env, name), nil)
	return err
}

// ListEnvGroups lists a project's groups (all of them with project ""),
// with their values, project-wide ones first.
func (s *Store) ListEnvGroups(project string) ([]*app.EnvGroup, error) {
	prefix := envGroupPrefix
	if project != "" {
		prefix += project + "/"
	}
	metas, _, err := s.c.Variables().PrefixList(prefix, nil)
	if err != nil {
		return nil, err
	}
	out := []*app.EnvGroup{}
	for _, m := range metas {
		v, _, err := s.c.Variables().Peek(m.Path, nil)
		if err != nil {
			return nil, err
		}
		if v == nil {
			continue
		}
		g, err := decodeEnvGroup(v.Items)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		if (a.Environment == "") != (b.Environment == "") {
			return a.Environment == ""
		}
		return strings.Compare(a.Environment+"/"+a.Name, b.Environment+"/"+b.Name) < 0
	})
	return out, nil
}
