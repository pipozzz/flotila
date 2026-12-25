package server

import (
	"slices"

	"github.com/pipozzz/flotila/internal/app"
)

// Credentials in env values (#753, app/credentials.go): a save of an
// app's env, an env group or a .env preview checks the values of keys
// the project's secret patterns do not name against known credential
// formats and answers warnings with the key and the kind, never the
// value. Masking (masksecrets.go), stale secret reminders
// (stalesecrets.go) and the security checklist (security.go) treat such
// keys as secrets; an app's secret_keys / not_secret_keys override.

// secretNames is the policy whose patterns name secret keys for the
// detection and masking: the default patterns plus the project's.
func (s *Server) secretNames(project string) *app.SecretAge {
	sa := &app.SecretAge{}
	if project == "" {
		return sa
	}
	if p, err := s.store.GetProject(project); err == nil && p.Secrets != nil {
		sa.Patterns = append(slices.Clone(app.DefaultSecretPatterns), p.Secrets.Patterns...)
	}
	return sa
}

// appCredentialWarnings: the save warnings for an app's env (its own and
// its services').
func (s *Server) appCredentialWarnings(a *app.App) []string {
	env := app.FlatEnv(a.Env, a.ServiceEnv())
	if len(env) == 0 {
		return nil
	}
	return app.CredentialWarnings(a.UnnamedCredentials(s.secretNames(a.Project), env), app.AppCredentialOverride)
}

// groupCredentialWarnings: the save warnings for an env group.
func (s *Server) groupCredentialWarnings(g *app.EnvGroup) []string {
	if len(g.Env) == 0 {
		return nil
	}
	var none *app.App
	return app.CredentialWarnings(none.UnnamedCredentials(s.secretNames(g.Project), g.Env), app.GroupCredentialOverride)
}
