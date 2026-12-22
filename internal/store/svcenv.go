package store

import (
	"encoding/json"
	"fmt"
	"maps"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Per-service env (app/svcenv.go): one variable per app,
// app.ServiceEnvPath, an item per service with its env as JSON.

// serviceEnv reads the services' env of an app (nil: none) and when the
// variable was created (unix nanoseconds, 0: none).
func (s *Store) serviceEnv(id string, q *api.QueryOptions) (map[string]map[string]string, int64, error) {
	v, _, err := s.c.Variables().Peek(app.ServiceEnvPath(id), q)
	if err != nil || v == nil {
		return nil, 0, err
	}
	out := map[string]map[string]string{}
	for svc, raw := range v.Items {
		var m map[string]string
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, 0, fmt.Errorf("decode service env %s/%s: %w", id, svc, err)
		}
		out[svc] = m
	}
	return out, v.CreateTime, nil
}

// loadServiceEnv fills the services' Env.
func (s *Store) loadServiceEnv(a *app.App, q *api.QueryOptions) error {
	m, _, err := s.serviceEnv(a.ID, q)
	if err != nil || m == nil {
		return err
	}
	for i := range a.Services {
		if env, ok := m[a.Services[i].Name]; ok {
			a.Services[i].Env = env
		}
	}
	return nil
}

// putServiceEnv writes the services' env (or removes the variable when
// none has any) and returns what was stored before.
func (s *Store) putServiceEnv(id string, env map[string]map[string]string) (map[string]map[string]string, error) {
	old, _, err := s.serviceEnv(id, nil)
	if err != nil {
		return nil, err
	}
	if maps.EqualFunc(old, env, func(a, b map[string]string) bool { return maps.Equal(a, b) }) {
		return old, nil
	}
	items := map[string]string{}
	for svc, m := range env {
		b, _ := json.Marshal(m)
		items[svc] = string(b)
	}
	return old, s.PutVar("default", app.ServiceEnvPath(id), items)
}
