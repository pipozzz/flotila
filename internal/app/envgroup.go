package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// EnvGroup is a set of env variables shared by apps of a project: one
// secret (an API key, a mail server) kept in one place. A group belongs to
// one environment of the project, or (Environment "") to all of them; an
// app lists the groups it takes in EnvGroups, and the environment's own
// group wins over a project-wide one of the same name. Values are
// write-only, like an app's env.
type EnvGroup struct {
	Project     string            `json:"project"`
	Environment string            `json:"environment,omitempty"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
}

// MaxEnvGroups is how many groups one app may take.
const MaxEnvGroups = 10

// Validate checks names and env keys.
func (g *EnvGroup) Validate() error {
	var errs []error
	if err := ValidProject(g.Project); err != nil {
		errs = append(errs, err)
	}
	if g.Environment != "" {
		if err := ValidSegment("environment", g.Environment); err != nil {
			errs = append(errs, err)
		}
	}
	if err := ValidSegment("env group", g.Name); err != nil {
		errs = append(errs, err)
	}
	if len(g.Description) > 200 {
		errs = append(errs, errors.New("description: at most 200 characters"))
	}
	for _, k := range slices.Sorted(maps.Keys(g.Env)) {
		if !ValidEnvName(k) {
			errs = append(errs, fmt.Errorf("invalid env name %q", k))
		}
	}
	return errors.Join(errs...)
}

// envRefRe is a reference to another app's or a database's value:
// ${{api.URL}}, ${{db.DATABASE_URL}}.
var envRefRe = regexp.MustCompile(`\$\{\{\s*([a-z][a-z0-9-]*)\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)

// EnvRef is one ${{name.KEY}} in a value.
type EnvRef struct{ Name, Key string }

// EnvRefs lists the references in a value.
func EnvRefs(v string) []EnvRef {
	var out []EnvRef
	for _, m := range envRefRe.FindAllStringSubmatch(v, -1) {
		out = append(out, EnvRef{Name: m[1], Key: m[2]})
	}
	return out
}

// WholeEnvRef returns the reference when it is the entire value.
func WholeEnvRef(v string) (EnvRef, bool) {
	m := envRefRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil || m[0] != strings.TrimSpace(v) {
		return EnvRef{}, false
	}
	return EnvRef{Name: m[1], Key: m[2]}, true
}

// ReplaceEnvRefs substitutes every reference with what f returns.
func ReplaceEnvRefs(v string, f func(EnvRef) (string, error)) (string, error) {
	var err error
	out := envRefRe.ReplaceAllStringFunc(v, func(s string) string {
		m := envRefRe.FindStringSubmatch(s)
		r, e := f(EnvRef{Name: m[1], Key: m[2]})
		if e != nil && err == nil {
			err = e
		}
		return r
	})
	return out, err
}

// HasEnvRefs is true when any env value references another app or a
// database.
func (a *App) HasEnvRefs() bool {
	for _, v := range a.Env {
		if envRefRe.MatchString(v) {
			return true
		}
	}
	return false
}

// DerivedEnv is true when the env the app runs with is not just its own:
// it takes env groups or references values. The control plane then
// resolves it (Resolved) before each deploy.
func (a *App) DerivedEnv() bool { return len(a.EnvGroups) > 0 || a.HasEnvRefs() || a.HasSecretRefs() }

// ResolvedEnv is an app's env with its groups merged in and its
// references replaced, as of one deploy. Set by the control plane, never
// stored in the app record.
type ResolvedEnv struct {
	Env map[string]string
	// Links are database references (${{db.URL}}): rendered like database
	// links, since a database's address is only known on the node.
	Links []DBLink
	// Passwords of the databases in Links, by database ID.
	Passwords map[string]string
	// Digest changes whenever the resolved env does: it is in the job's
	// meta, so a changed group or reference makes a new job version.
	Digest string
}

// SetDigest computes Digest from Env and Links.
func (r *ResolvedEnv) SetDigest() {
	b, _ := json.Marshal(struct {
		Env   map[string]string
		Links []DBLink
	}{r.Env, r.Links})
	sum := sha256.Sum256(b)
	r.Digest = hex.EncodeToString(sum[:8])
}

// RunEnv is the env the app's tasks get: the resolved one when the app has
// derived env (and it was resolved), else its own.
func (a *App) RunEnv() map[string]string {
	if a.Resolved != nil {
		return a.Resolved.Env
	}
	return a.Env
}

// Links are the app's database links plus those its env references.
func (a *App) Links() []DBLink {
	if a.Resolved == nil || len(a.Resolved.Links) == 0 {
		return a.Databases
	}
	return append(slices.Clip(a.Databases), a.Resolved.Links...)
}

// AppRefKeys are the values every app offers to references besides its
// env: URL (https:// and the web service's first domain) and DOMAIN.
var AppRefKeys = []string{"URL", "DOMAIN"}

// RefValue is the built-in value key of the app (see AppRefKeys).
func (a *App) RefValue(key string) (string, bool) {
	var domain string
	for _, sv := range a.Services {
		if len(sv.Domains) > 0 && sv.TCPPort == 0 {
			domain = sv.Domains[0]
			break
		}
	}
	switch key {
	case "DOMAIN":
		return domain, domain != ""
	case "URL":
		return "https://" + domain, domain != ""
	}
	return "", false
}

// DBRefParts maps the keys a database reference may use to the part of a
// link: URL (also the kind's link variable, e.g. DATABASE_URL) is the
// connection URL ("" here), the others the parts of DBLink.EnvParts.
var DBRefParts = map[string]string{
	"URL": "", "HOST": "host", "PORT": "port", "HOSTPORT": "hostport",
	"USER": "user", "PASSWORD": "password", "DATABASE": "database",
}
