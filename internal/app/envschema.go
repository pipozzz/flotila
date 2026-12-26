package app

import (
	"errors"
	"fmt"
	"maps"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Env schema per app (#872): an app's env_schema says which env keys it
// needs and what their values look like. A save checks it against the
// keys the app will have (its own env, its services' env, its env groups,
// its database links): problems are warnings naming the key and the
// problem, never the value, and a save that leaves a required key
// missing that was not missing before is refused (server/envschema.go).
// A value that references something (${{db.URL}}, ${{secret:…}}, a
// sealed value), comes from a link or is a secret (the project's
// patterns, secret_keys, a credential) is checked for presence only, so
// a schema cannot be used to guess a value.

// EnvSchemaKey describes one env key.
type EnvSchemaKey struct {
	Required bool `json:"required,omitempty"`
	// Type: string (default), int, bool, url, email, enum, regexp.
	Type string `json:"type,omitempty"`
	// Enum: the allowed values of type enum.
	Enum []string `json:"enum,omitempty"`
	// Pattern: an RE2 expression the whole value matches, type regexp.
	Pattern     string `json:"pattern,omitempty"`
	Description string `json:"description,omitempty"`
}

// Limits of an env schema.
const (
	MaxEnvSchemaKeys = 200
	maxSchemaText    = 500
	maxSchemaEnum    = 50
)

// EnvSchemaTypes are the value types a key may have.
var EnvSchemaTypes = []string{"string", "int", "bool", "url", "email", "enum", "regexp"}

func (a *App) normalizeEnvSchema() {
	for _, k := range a.EnvSchema {
		if k == nil {
			continue
		}
		k.Type = strings.ToLower(strings.TrimSpace(k.Type))
		if k.Type == "string" {
			k.Type = ""
		}
		k.Description = strings.TrimSpace(k.Description)
	}
}

func (a *App) validEnvSchema() error {
	if len(a.EnvSchema) > MaxEnvSchemaKeys {
		return fmt.Errorf("env_schema: at most %d keys", MaxEnvSchemaKeys)
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(a.EnvSchema)) {
		k := a.EnvSchema[name]
		bad := func(f string, args ...any) {
			errs = append(errs, fmt.Errorf("env_schema: %s: "+f, append([]any{name}, args...)...))
		}
		if !ValidEnvName(name) {
			errs = append(errs, fmt.Errorf("env_schema: %q is not an env name", name))
			continue
		}
		if k == nil {
			bad("an object")
			continue
		}
		if k.Type != "" && !slices.Contains(EnvSchemaTypes, k.Type) {
			bad("type %q: one of %s", k.Type, strings.Join(EnvSchemaTypes, ", "))
		}
		if len(k.Description) > maxSchemaText {
			bad("description: at most %d characters", maxSchemaText)
		}
		switch {
		case k.Type == "enum" && len(k.Enum) == 0:
			bad("type enum needs enum values")
		case k.Type != "enum" && len(k.Enum) > 0:
			bad("enum is for type enum")
		case len(k.Enum) > maxSchemaEnum:
			bad("enum: at most %d values", maxSchemaEnum)
		}
		for i, v := range k.Enum {
			if v == "" || len(v) > maxSchemaText || strings.Contains(v, ",") {
				bad("enum: values of 1-%d characters without commas", maxSchemaText)
				break
			}
			if slices.Contains(k.Enum[:i], v) {
				bad("enum: %q twice", v)
				break
			}
		}
		switch {
		case k.Type == "regexp" && k.Pattern == "":
			bad("type regexp needs a pattern")
		case k.Type != "regexp" && k.Pattern != "":
			bad("pattern is for type regexp")
		case len(k.Pattern) > maxSchemaText:
			bad("pattern: at most %d characters", maxSchemaText)
		case k.Pattern != "":
			if _, err := regexp.Compile(k.Pattern); err != nil {
				bad("pattern: %v", err)
			}
		}
	}
	return errors.Join(errs...)
}

// EnvSchemaProblem is a key the schema finds wrong: the key, never its
// value.
type EnvSchemaProblem struct {
	Key string `json:"key"`
	// Problem: "missing" (a required key no source gives) or "invalid".
	Problem string `json:"problem"`
	// Detail says what is wrong with an invalid value ("not an integer"),
	// and where it is set when not the app's env ("service worker").
	Detail      string `json:"detail,omitempty"`
	Description string `json:"description,omitempty"`
}

// String is the warning text.
func (p EnvSchemaProblem) String() string {
	if p.Problem == "missing" {
		return "env_schema: " + p.Key + " is required but not set"
	}
	return "env_schema: " + p.Key + ": " + p.Detail
}

// EnvSources are the env keys an app will have and the values known to
// the control plane: Values[key] the values set for it (the app's env,
// each service's own, its env groups), Present the keys that come with
// no known value (database links).
type EnvSources struct {
	Values  map[string][]EnvValue
	Present map[string]bool
}

// EnvValue is one value of a key and where it is set ("" = the app's
// env, "service <name>", "env group <name>").
type EnvValue struct {
	Value string
	From  string
}

// Add records a value of a key.
func (s *EnvSources) Add(key, value, from string) {
	if s.Values == nil {
		s.Values = map[string][]EnvValue{}
	}
	s.Values[key] = append(s.Values[key], EnvValue{value, from})
}

// Has records a key without a known value.
func (s *EnvSources) Has(key string) {
	if s.Present == nil {
		s.Present = map[string]bool{}
	}
	s.Present[key] = true
}

// AppEnvSources: the app's own env and its services' env (groups and
// links are added by the caller, which can read them). secret says
// whether a value is a secret: a secret is checked for presence only,
// so the schema's type, enum or pattern never tell anything about its
// value (nil: none is).
func AppEnvSources(a *App, secret func(service, key, value string) bool) *EnvSources {
	src := &EnvSources{}
	add := func(service, key, value, from string) {
		if value != "" && secret != nil && secret(service, key, value) {
			src.Has(key)
			return
		}
		src.Add(key, value, from)
	}
	for k, v := range a.Env {
		add("", k, v, "")
	}
	for _, sv := range a.Services {
		for k, v := range sv.Env {
			add(sv.Name, k, v, "service "+sv.Name)
		}
	}
	return src
}

// CheckEnvSchema lists what the schema finds wrong in src, by key.
func CheckEnvSchema(schema map[string]*EnvSchemaKey, src *EnvSources) []EnvSchemaProblem {
	var out []EnvSchemaProblem
	for _, name := range slices.Sorted(maps.Keys(schema)) {
		k := schema[name]
		if k == nil {
			continue
		}
		vals := src.Values[name]
		if len(vals) == 0 && !src.Present[name] {
			if k.Required {
				out = append(out, EnvSchemaProblem{Key: name, Problem: "missing", Description: k.Description})
			}
			continue
		}
		for _, v := range vals {
			if msg := k.Check(v.Value); msg != "" {
				if v.From != "" {
					msg += " (in " + v.From + ")"
				}
				out = append(out, EnvSchemaProblem{Key: name, Problem: "invalid", Detail: msg, Description: k.Description})
			}
		}
	}
	return out
}

// referenceValue: a value the control plane cannot check, only see.
func referenceValue(v string) bool {
	return strings.Contains(v, "${{") || strings.HasPrefix(v, "sealed:")
}

var schemaBools = []string{"true", "false", "1", "0", "yes", "no", "on", "off"}

// Check says what is wrong with a value ("" when nothing): a short
// phrase that never contains the value.
func (k *EnvSchemaKey) Check(v string) string {
	if referenceValue(v) {
		return ""
	}
	if v == "" {
		// Set but empty: a warning, not missing (a clone without values
		// or an environment copy has empty values to fill in).
		if k.Required {
			return "is required but empty"
		}
		return ""
	}
	switch k.Type {
	case "int":
		if _, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err != nil {
			return "not an integer"
		}
	case "bool":
		if !slices.Contains(schemaBools, strings.ToLower(strings.TrimSpace(v))) {
			return "not a boolean (true/false, 1/0, yes/no, on/off)"
		}
	case "url":
		u, err := url.Parse(strings.TrimSpace(v))
		if err != nil || u.Scheme == "" || (u.Host == "" && u.Opaque == "") {
			return "not a URL with a scheme and a host"
		}
	case "email":
		if a, err := mail.ParseAddress(v); err != nil || a.Name != "" || a.Address != v {
			return "not an email address"
		}
	case "enum":
		if !slices.Contains(k.Enum, v) {
			return "not one of " + strings.Join(k.Enum, ", ")
		}
	case "regexp":
		re, err := regexp.Compile(`^(?:` + k.Pattern + `)$`)
		if err != nil {
			return ""
		}
		if !re.MatchString(v) {
			return "does not match the pattern"
		}
	}
	return ""
}

// MissingRequired: the keys of problems that are missing.
func MissingRequired(ps []EnvSchemaProblem) []string {
	var out []string
	for _, p := range ps {
		if p.Problem == "missing" {
			out = append(out, p.Key)
		}
	}
	return out
}
