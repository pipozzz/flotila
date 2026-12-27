package server

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Env schema per app (#872, app/envschema.go): every save checks the
// app's env_schema against the keys it will have; problems are warnings
// (key and problem, never a value) and a save that leaves a required key
// missing that was not missing before is refused with 422. GET
// /api/apps/{id} answers env_schema_problems for the app page.

// envSources: the keys an app will have, with the values the control
// plane knows (own env, services' env, env groups) and the keys of its
// database links.
func (s *Server) envSources(a *app.App) *app.EnvSources {
	pol := s.secretNames(a.Project)
	secret := func(service, key, value string) bool {
		return a.IsSecretEnv(pol, service, key, app.CredentialKind(value))
	}
	src := app.AppEnvSources(a, secret)
	for _, gn := range a.EnvGroups {
		for _, env := range []string{a.Environment, ""} {
			g, err := s.store.GetEnvGroup(a.Project, env, gn)
			if errors.Is(err, store.ErrNotFound) {
				continue
			} else if err != nil {
				break // unreadable: no values from it (a missing group is refused elsewhere)
			}
			for k, v := range g.Env {
				switch {
				case hasKey(a.Env, k):
					src.Has(k) // the app's own value wins
				case v != "" && secret("", k, v):
					src.Has(k)
				default:
					src.Add(k, v, "env group "+gn)
				}
			}
			break
		}
	}
	for _, l := range a.Databases {
		for _, k := range linkKeys(l) {
			src.Has(k)
		}
		for _, c := range l.Companions() {
			src.Has(c[0])
		}
	}
	return src
}

// envSchemaProblems: what the app's schema finds wrong (nil without one).
func (s *Server) envSchemaProblems(a *app.App) []app.EnvSchemaProblem {
	if a == nil || len(a.EnvSchema) == 0 {
		return nil
	}
	return app.CheckEnvSchema(a.EnvSchema, s.envSources(a))
}

// checkEnvSchema: the save's warnings, or an error when it leaves a
// required key missing that the stored app (with its own schema) did
// not miss.
func (s *Server) checkEnvSchema(a, old *app.App) ([]string, error) {
	ps := s.envSchemaProblems(a)
	if len(ps) == 0 {
		return nil, nil
	}
	var was []string
	if old != nil {
		was = app.MissingRequired(s.envSchemaProblems(old))
	}
	var newly []string
	for _, k := range app.MissingRequired(ps) {
		if !slices.Contains(was, k) {
			newly = append(newly, k)
		}
	}
	if len(newly) > 0 {
		return nil, fmt.Errorf("env_schema: required env keys not set: %s (set them, or drop required from env_schema)", strings.Join(newly, ", "))
	}
	var warn []string
	for _, p := range ps {
		warn = append(warn, p.String())
	}
	return warn, nil
}

// schemaChanged: the env schema differs ({} and none are the same).
func schemaChanged(a, b map[string]*app.EnvSchemaKey) bool {
	if len(a) == 0 && len(b) == 0 {
		return false
	}
	return !reflect.DeepEqual(a, b)
}
