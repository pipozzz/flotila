package server

import (
	"slices"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
)

// syncBuildSecrets copies the values of the app's source.build_secrets
// from its env (resolved, when it has env groups or references) into the
// build task group's own variable (render.BuildSecretsPath), which the
// build job reads through its workload identity; the app's variable
// nomad/jobs/<app> stays readable by the app's tasks only. Items of build
// secrets no longer named go (the variable too when nothing is left).
func (s *Server) syncBuildSecrets(a *app.App) error {
	path := render.BuildSecretsPath(a.ID)
	cur, err := s.store.GetVar(render.SystemNamespace, path)
	if err != nil {
		return err
	}
	var vals map[string]string
	if a.Source != nil && len(a.Source.BuildSecrets) > 0 {
		env, err := s.buildEnv(a)
		if err != nil {
			return err
		}
		if vals, err = a.Source.BuildSecretValues(env); err != nil {
			return buildSecretsError{err}
		}
	}
	// The deploy key and pinned host keys (deploykeys.go) share the
	// variable: kept.
	var drop []string
	for k := range cur {
		if _, ok := vals[k]; !ok && !slices.Contains(sshItems, k) {
			drop = append(drop, k)
		}
	}
	return s.store.PatchVarItems(render.SystemNamespace, path, vals, drop, false)
}

// buildEnv is the app's env as a deploy would see it (without database
// links), read from the store when the record came without it.
func (s *Server) buildEnv(a *app.App) (map[string]string, error) {
	if a.Resolved != nil {
		return a.Resolved.Env, nil
	}
	c := *a
	if c.Env == nil {
		full, err := s.store.Get(a.ID)
		if err != nil {
			return nil, err
		}
		c.Env, c.EnvGroups = full.Env, full.EnvGroups
	}
	if !c.DerivedEnv() {
		return c.Env, nil
	}
	c.Resolved = nil
	if err := s.resolveEnv(&c); err != nil {
		return nil, err
	}
	return c.Resolved.Env, nil
}

// buildSecretsError: a build secret is not in the app's env (422).
type buildSecretsError struct{ error }

func (e buildSecretsError) Unwrap() error { return e.error }

// checkBuildSecrets refuses a record whose build secrets name keys its
// env (after env groups, when resolved) does not have.
func checkBuildSecrets(a *app.App) error {
	if a.Source == nil || len(a.Source.BuildSecrets) == 0 {
		return nil
	}
	env := a.Env
	if a.Resolved != nil {
		env = a.Resolved.Env
	}
	_, err := a.Source.BuildSecretValues(env)
	return err
}
