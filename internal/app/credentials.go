package app

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Credentials in env values (#753): an env value whose key the project's
// secret patterns (SecretAge) do not name is checked against known
// credential formats (the same patterns LooksSecret uses for config
// files: cloud and forge tokens, payment and chat keys, private keys,
// JWTs, URLs with a password). A detected key is a secret like one the
// patterns name: its value is masked in output and it gets stale secret
// reminders; the save answers a warning naming the key and the kind,
// never the value. An app's secret_keys / not_secret_keys override both.

// MaxSecretKeys bounds secret_keys and not_secret_keys.
const MaxSecretKeys = 200

// CredentialKind says what kind of credential an env value looks like
// ("" when none): a value that only references one (${{db.URL}}, a sealed
// value not yet opened) is none.
func CredentialKind(v string) string {
	v = strings.TrimSpace(v)
	if len(v) < 8 || strings.Contains(v, "${{") || strings.HasPrefix(v, "sealed:") {
		return ""
	}
	if len(v) > 64<<10 {
		v = v[:64<<10]
	}
	return LooksSecret(v)
}

// CredentialFinding is a key whose value looks like a credential: the
// key and the kind, never the value.
type CredentialFinding struct {
	Key  string `json:"key"`  // "KEY" or "<service>:KEY"
	Kind string `json:"kind"` // e.g. "a GitHub token"
}

func (a *App) normalizeSecretKeys() {
	clean := func(ks []string) []string {
		var out []string
		for _, k := range ks {
			if k = strings.TrimSpace(k); k != "" && !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
		return out
	}
	a.SecretKeys, a.NotSecretKeys = clean(a.SecretKeys), clean(a.NotSecretKeys)
}

func (a *App) validSecretKeys() error {
	var errs []error
	for field, ks := range map[string][]string{"secret_keys": a.SecretKeys, "not_secret_keys": a.NotSecretKeys} {
		if len(ks) > MaxSecretKeys {
			errs = append(errs, fmt.Errorf("%s: at most %d", field, MaxSecretKeys))
		}
		for _, k := range ks {
			svc, key := SplitServiceEnvKey(k)
			if !ValidEnvName(key) || (strings.Contains(k, ServiceEnvSep) && ValidSegment("service", svc) != nil) {
				errs = append(errs, fmt.Errorf("%s: %q: an env key, or <service>:KEY", field, k))
			}
		}
	}
	for _, k := range a.SecretKeys {
		if slices.Contains(a.NotSecretKeys, k) {
			errs = append(errs, fmt.Errorf("secret_keys and not_secret_keys both name %q", k))
		}
	}
	return errors.Join(errs...)
}

// SecretOverride says whether the app names an env key in secret_keys
// (secret true) or not_secret_keys (false); ok is false when in neither.
// service is "" for the app's env; a service's own key is matched as
// "<service>:KEY" first, then as "KEY".
func (a *App) SecretOverride(service, key string) (secret, ok bool) {
	if a == nil {
		return false, false
	}
	names := []string{key}
	if service != "" {
		names = []string{service + ServiceEnvSep + key, key}
	}
	for _, n := range names {
		if slices.Contains(a.SecretKeys, n) {
			return true, true
		}
		if slices.Contains(a.NotSecretKeys, n) {
			return false, true
		}
	}
	return false, false
}

// IsSecretEnv says whether an env key is a secret: the app's override,
// else the project's patterns, else a credential in the value (cred: its
// CredentialKind, "" when none or not known).
func (a *App) IsSecretEnv(pol *SecretAge, service, key, cred string) bool {
	if secret, ok := a.SecretOverride(service, key); ok {
		return secret
	}
	return pol.Matches(key) || cred != ""
}

// UnnamedCredentials lists the keys of env (flat: "<service>:KEY" for a
// service's own, as FlatEnv) whose values look like credentials while
// neither the patterns nor the app's overrides name them: what a save
// warns about and the security checklist reports. Sorted by key.
func (a *App) UnnamedCredentials(pol *SecretAge, env map[string]string) []CredentialFinding {
	var out []CredentialFinding
	for _, k := range slices.Sorted(maps.Keys(env)) {
		svc, key := SplitServiceEnvKey(k)
		if _, ok := a.SecretOverride(svc, key); ok || pol.Matches(key) {
			continue
		}
		if kind := CredentialKind(env[k]); kind != "" {
			out = append(out, CredentialFinding{Key: k, Kind: kind})
		}
	}
	return out
}

// CredentialWarnings turns findings into save warnings (keys and kinds
// only); override says how to confirm or dismiss one.
func CredentialWarnings(fs []CredentialFinding, override string) []string {
	var out []string
	for _, f := range fs {
		out = append(out, fmt.Sprintf("env: the value of %s looks like %s: it is treated as a secret (masked in output, stale secret reminders); %s",
			f.Key, f.Kind, override))
	}
	return out
}

// Overrides named by the warnings.
const (
	AppCredentialOverride   = "name it in secret_keys to confirm, or in not_secret_keys if it is not one"
	GroupCredentialOverride = "name it in the project's secret patterns to confirm, or in not_secret_keys of the apps using the group if it is not one"
)
