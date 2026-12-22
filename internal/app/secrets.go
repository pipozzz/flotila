package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// SecretStore is a project's connection to an external secret store; env
// values reference its secrets as ${{secret:<store>:<path>#<key>}}, which
// the control plane fetches before each deploy (like ${{app.KEY}}).
// Credentials are write-only.
type SecretStore struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Kind    string `json:"kind"` // vault | onepassword | infisical
	Address string `json:"address"`
	// Vault: the KV mount ("secret") and version (2, or 1).
	Mount     string `json:"mount,omitempty"`
	KVVersion int    `json:"kv_version,omitempty"`
	// Vault Enterprise / HCP namespace.
	Namespace string `json:"namespace,omitempty"`
	// Infisical: the project (workspace) ID and environment slug.
	InfisicalProject string `json:"infisical_project,omitempty"`
	InfisicalEnv     string `json:"infisical_env,omitempty"`
	// Refresh: how often running apps are checked for changed secrets
	// and redeployed, in minutes; 0 = only on deploys.
	Refresh int `json:"refresh_minutes"`

	// Credentials (never returned): Vault a token or an AppRole
	// (role_id + secret_id), 1Password Connect a token, Infisical a
	// machine identity (client_id + client_secret).
	Token        string `json:"-"`
	RoleID       string `json:"-"`
	SecretID     string `json:"-"`
	ClientID     string `json:"-"`
	ClientSecret string `json:"-"`
}

// Secret store kinds.
const (
	SecretVault       = "vault"
	SecretOnePassword = "onepassword"
	SecretInfisical   = "infisical"
)

// SecretKinds lists the supported kinds.
var SecretKinds = []string{SecretVault, SecretOnePassword, SecretInfisical}

// Validate checks the store (credentials are checked by the caller, who
// knows whether stored ones are kept).
func (s *SecretStore) Validate() error {
	var errs []error
	if err := ValidProject(s.Project); err != nil {
		errs = append(errs, err)
	}
	if err := ValidSegment("secret store", s.Name); err != nil {
		errs = append(errs, err)
	}
	switch s.Kind {
	case SecretVault:
		if s.KVVersion != 1 && s.KVVersion != 2 {
			errs = append(errs, errors.New("kv_version: 1 or 2"))
		}
		if !secretPathRe.MatchString(s.Mount) {
			errs = append(errs, errors.New("mount: the KV engine's path, e.g. secret"))
		}
	case SecretOnePassword:
	case SecretInfisical:
		if s.InfisicalProject == "" || s.InfisicalEnv == "" || !secretPathRe.MatchString(s.InfisicalProject) || !secretPathRe.MatchString(s.InfisicalEnv) {
			errs = append(errs, errors.New("infisical_project and infisical_env: the project ID and environment slug (e.g. prod)"))
		}
	default:
		errs = append(errs, errors.New("kind: vault, onepassword or infisical"))
	}
	if !strings.HasPrefix(s.Address, "https://") && !strings.HasPrefix(s.Address, "http://") || strings.ContainsAny(s.Address, " \t\n?#") {
		errs = append(errs, errors.New("address: the store's URL, e.g. https://vault.example.com:8200"))
	}
	if s.Refresh < 0 || s.Refresh > 7*24*60 || (s.Refresh > 0 && s.Refresh < 5) {
		errs = append(errs, errors.New("refresh_minutes: 0 (only on deploys) or 5 to 10080"))
	}
	return errors.Join(errs...)
}

var secretPathRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)

// secretRefRe: ${{secret:<store>:<path>#<key>}}. The path may hold
// spaces (1Password vault and item titles); the key is a field name.
var secretRefRe = regexp.MustCompile(`\$\{\{\s*secret:([a-z][a-z0-9-]*):([^#{}]+)#([^{}]+?)\s*\}\}`)

// SecretRef is one ${{secret:store:path#key}}.
type SecretRef struct{ Store, Path, Key string }

func (r SecretRef) String() string { return "secret:" + r.Store + ":" + r.Path + "#" + r.Key }

// SecretRefs lists the secret references in a value.
func SecretRefs(v string) []SecretRef {
	var out []SecretRef
	for _, m := range secretRefRe.FindAllStringSubmatch(v, -1) {
		out = append(out, SecretRef{m[1], strings.TrimSpace(m[2]), strings.TrimSpace(m[3])})
	}
	return out
}

// ReplaceSecretRefs substitutes every secret reference with what f returns.
func ReplaceSecretRefs(v string, f func(SecretRef) (string, error)) (string, error) {
	var err error
	out := secretRefRe.ReplaceAllStringFunc(v, func(s string) string {
		m := secretRefRe.FindStringSubmatch(s)
		r, e := f(SecretRef{m[1], strings.TrimSpace(m[2]), strings.TrimSpace(m[3])})
		if e != nil && err == nil {
			err = fmt.Errorf("${{%s}}: %w", SecretRef{m[1], m[2], m[3]}, e)
		}
		return r
	})
	return out, err
}

// HasSecretRefs is true when any env value references an external secret.
func (a *App) HasSecretRefs() bool {
	for _, v := range a.Env {
		if secretRefRe.MatchString(v) {
			return true
		}
	}
	for _, sv := range a.Services {
		for _, v := range sv.Env {
			if secretRefRe.MatchString(v) {
				return true
			}
		}
	}
	return false
}
