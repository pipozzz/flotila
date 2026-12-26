package templates

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// secretMark is what a secret param is filled with when a template is
// expanded again for an update: a secret is never generated twice, so
// every setting holding one keeps the app's current value.
const secretMark = "__flotila_secret_"

// HasSecret reports whether a value of an expansion for an update holds
// a secret param.
func HasSecret(s string) bool { return strings.Contains(s, secretMark) }

// RecordParams are the params to keep for later updates: the non-secret
// values given that differ from the param's default, so a default the
// template changes in a newer version is followed. Secret params are
// returned by name only.
func (t *Template) RecordParams(values map[string]string) (params map[string]string, secrets []string) {
	params = map[string]string{}
	for _, p := range t.Params {
		if p.Secret {
			secrets = append(secrets, p.Name)
			continue
		}
		if v := values[p.Name]; v != "" && v != p.Default {
			params[p.Name] = v
		}
	}
	return params, secrets
}

// ExpandForUpdate expands the template again for an instance with the
// recorded params: params the template no longer has are left out, secret
// params get a placeholder (HasSecret) instead of a generated value.
func (t *Template) ExpandForUpdate(instance string, params map[string]string) (dbs, apps map[string]map[string]any, err error) {
	vals := map[string]string{}
	for _, p := range t.Params {
		switch {
		case p.Secret:
			vals[p.Name] = secretMark + p.Name + "__"
		case params[p.Name] != "":
			vals[p.Name] = params[p.Name]
		}
	}
	dbs, apps, _, err = t.Expand(instance, vals)
	return dbs, apps, err
}

// SpecHash is a short hash of an expanded app and the template's
// databases (map keys sorted by encoding/json).
func SpecHash(app map[string]any, dbs map[string]map[string]any) string {
	b, _ := json.Marshal(map[string]any{"app": app, "databases": dbs})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}
