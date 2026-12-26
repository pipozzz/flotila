package server

import (
	"fmt"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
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
	src := app.AppEnvSources(a)
	for _, gn := range a.EnvGroups {
		for _, env := range []string{a.Environment, ""} {
			g, err := s.store.GetEnvGroup(a.Project, env, gn)
			if err != nil || g == nil {
				continue // a missing group is refused elsewhere
			}
			for k, v := range g.Env {
				src.Add(k, v, "env group "+gn)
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
