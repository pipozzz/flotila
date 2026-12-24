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
// ${{api.URL}}, ${{db.DATABASE_URL}}, or to a named service of an app:
// ${{api.worker.HOSTPORT}}.
var envRefRe = regexp.MustCompile(`\$\{\{\s*([a-z][a-z0-9-]*)(?:\.([a-z][a-z0-9-]*))?\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)

// EnvRef is one ${{name.KEY}} (or ${{name.service.KEY}}) in a value.
type EnvRef struct{ Name, Service, Key string }

func envRefOf(m []string) EnvRef { return EnvRef{Name: m[1], Service: m[2], Key: m[3]} }

// String is the reference as written, without spaces.
func (r EnvRef) String() string {
	if r.Service != "" {
		return "${{" + r.Name + "." + r.Service + "." + r.Key + "}}"
	}
	return "${{" + r.Name + "." + r.Key + "}}"
}

// EnvRefs lists the references in a value.
func EnvRefs(v string) []EnvRef {
	var out []EnvRef
	for _, m := range envRefRe.FindAllStringSubmatch(v, -1) {
		out = append(out, envRefOf(m))
	}
	return out
}

// WholeEnvRef returns the reference when it is the entire value.
func WholeEnvRef(v string) (EnvRef, bool) {
	m := envRefRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil || m[0] != strings.TrimSpace(v) {
		return EnvRef{}, false
	}
	return envRefOf(m), true
}

// ReplaceEnvRefs substitutes every reference with what f returns.
func ReplaceEnvRefs(v string, f func(EnvRef) (string, error)) (string, error) {
	var err error
	out := envRefRe.ReplaceAllStringFunc(v, func(s string) string {
		m := envRefRe.FindStringSubmatch(s)
		r, e := f(envRefOf(m))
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
	for _, sv := range a.Services {
		for _, v := range sv.Env {
			if envRefRe.MatchString(v) {
				return true
			}
		}
	}
	return false
}

// DerivedEnv is true when the env the app runs with is not just its own:
// it takes env groups or references values. The control plane then
// resolves it (Resolved) before each deploy.
// Service env (svcenv.go) is derived too: each service gets its own
// resolved copy.
func (a *App) DerivedEnv() bool {
	return len(a.EnvGroups) > 0 || a.HasEnvRefs() || a.HasSecretRefs() || a.HasServiceEnv()
}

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
	// Services: the env of each service with an env of its own (the
	// app's env with the service's over it, resolved), with the database
	// references of that env in place of Links.
	Services map[string]*ServiceResolvedEnv
	// Addrs are the env values with references to apps' service
	// addresses (${{api.HOSTPORT}}), by env name: rendered on the node,
	// where the address is known. Not in Env.
	Addrs map[string]*AddrEnv
	// Digest changes whenever the resolved env does: it is in the job's
	// meta, so a changed group or reference makes a new job version.
	Digest string
}

// ServiceResolvedEnv is one service's resolved env (ResolvedEnv.Services).
type ServiceResolvedEnv struct {
	Env   map[string]string
	Links []DBLink
	Addrs map[string]*AddrEnv `json:",omitempty"`
}

// ForService is the env and reference links service svc runs with.
func (r *ResolvedEnv) ForService(svc string) (map[string]string, []DBLink) {
	if s, ok := r.Services[svc]; ok {
		return s.Env, s.Links
	}
	return r.Env, r.Links
}

// AddrsFor are the address references service svc runs with.
func (r *ResolvedEnv) AddrsFor(svc string) map[string]*AddrEnv {
	if s, ok := r.Services[svc]; ok {
		return s.Addrs
	}
	return r.Addrs
}

// SetDigest computes Digest from Env, Links, Addrs and Services.
func (r *ResolvedEnv) SetDigest() {
	b, _ := json.Marshal(struct {
		Env      map[string]string
		Links    []DBLink
		Services map[string]*ServiceResolvedEnv `json:",omitempty"`
		Addrs    map[string]*AddrEnv            `json:",omitempty"`
	}{r.Env, r.Links, r.Services, r.Addrs})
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

// ServiceLinks are the links of service svc: the app's database links
// plus those its env (with the service's own) references.
func (a *App) ServiceLinks(svc string) []DBLink {
	if a.Resolved == nil {
		return a.Databases
	}
	_, refs := a.Resolved.ForService(svc)
	if len(refs) == 0 {
		return a.Databases
	}
	return append(slices.Clip(a.Databases), refs...)
}

// ServiceAddrs are the address references of service svc (nil without).
func (a *App) ServiceAddrs(svc string) map[string]*AddrEnv {
	if a.Resolved == nil {
		return nil
	}
	return a.Resolved.AddrsFor(svc)
}

// AppAddrs are the address references of the app's own env (what cron
// entries, the release command and runs get).
func (a *App) AppAddrs() map[string]*AddrEnv {
	if a.Resolved == nil {
		return nil
	}
	return a.Resolved.Addrs
}

// AllLinks are the links of the app and of every service (each database
// once per env name): what uses a database.
func (a *App) AllLinks() []DBLink {
	out := a.Links()
	if a.Resolved == nil {
		return out
	}
	for _, svc := range slices.Sorted(maps.Keys(a.Resolved.Services)) {
		out = append(slices.Clip(out), a.Resolved.Services[svc].Links...)
	}
	return out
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

// KindRefParts are the reference keys only some kinds have (KindParts).
var KindRefParts = map[string]map[string]string{
	"clickhouse": {"NATIVE_URL": "native_url", "NATIVE_HOSTPORT": "native_hostport"},
}

// DBRefPart is the part a reference key names for a database of the kind
// (ok false: no such key; the kind's link variable is the URL).
func DBRefPart(kind, key string) (string, bool) {
	if p, ok := DBRefParts[key]; ok {
		return p, true
	}
	if p, ok := KindRefParts[kind][key]; ok {
		return p, true
	}
	return "", key != "" && key == Kinds[kind].EnvVar
}

// DBRefKeys are the keys a reference to a database of the kind may use,
// sorted, then the kind's link variable.
func DBRefKeys(kind string) []string {
	keys := slices.Sorted(maps.Keys(DBRefParts))
	keys = append(keys, slices.Sorted(maps.Keys(KindRefParts[kind]))...)
	slices.Sort(keys)
	if ev := Kinds[kind].EnvVar; ev != "" && !slices.Contains(keys, ev) {
		keys = append(keys, ev)
	}
	return keys
}

// AddrRefKeys are the keys of a reference to an app's service address,
// each with the part it renders: ${{api.HOSTPORT}} (the first service
// with a port), ${{api.worker.INTERNAL_URL}} (a named one). An env key of
// the app by the same name wins for ${{api.KEY}}; with a service named,
// these are the only keys.
var AddrRefKeys = map[string]string{"HOST": "host", "PORT": "port", "HOSTPORT": "hostport", "INTERNAL_URL": "url"}

// AddrRef is one reference to a service's address: rendered on the node
// from the Consul catalog, the first healthy instance.
type AddrRef struct {
	Service string `json:"service"` // the Consul service (App.ConsulName)
	Part    string `json:"part"`    // a value of AddrRefKeys
	// App and Svc: the app (name in the environment) and service the
	// reference resolved to, for the deploy's start order (WaitApps).
	App string `json:"-"`
	Svc string `json:"-"`
}

// AddrEnv is a value with address references: the text around them
// (Segments, one more than Refs) goes into the service's link variable,
// since it may hold secrets; only the references are in the job.
type AddrEnv struct {
	Segments []string  `json:"segments"`
	Refs     []AddrRef `json:"refs"`
}

// MaxAddrRefs is how many address references one value may take.
const MaxAddrRefs = 4
