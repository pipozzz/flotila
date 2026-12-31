// Package templates describes apps (with their databases) that can be
// deployed in one step: a fragment of a flotila.yaml environment with
// ${param} placeholders.
package templates

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/yamlx"
)

//go:embed builtin/*.yaml
var builtinFS embed.FS

type Template struct {
	Name        string                    `json:"name"`
	Title       string                    `json:"title"`
	Description string                    `json:"description,omitempty"`
	Notes       string                    `json:"notes,omitempty"` // shown after deploy; may use ${params}
	Params      []Param                   `json:"params,omitempty"`
	Databases   map[string]map[string]any `json:"addons,omitempty"`
	Apps        map[string]map[string]any `json:"apps"`
	// Version of the template itself (registries require one), not of
	// the app it deploys.
	Version string `json:"version,omitempty"`
	Builtin bool   `json:"builtin"`
	// Set by the server, never read from a source: where the template
	// comes from ("builtin", "custom" or a registry's name), the ID to
	// deploy it by ("name" or "registry:name") and, on a built-in one, the
	// registry whose template of the same name replaces it.
	Source     string `json:"source,omitempty"`
	Ref        string `json:"ref,omitempty"`
	ShadowedBy string `json:"shadowed_by,omitempty"`
	// Upstream: what the registry says about the template's project.
	Upstream *Upstream `json:"upstream,omitempty"`
	// MemoryMB: what it reserves with default params (ReservedMB).
	MemoryMB int `json:"memory_mb,omitempty"`
}

type Param struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Default     string `json:"default,omitempty"`
	Required    bool   `json:"required,omitempty"`
	// Secret: generated (32 random bytes, hex) when empty; never returned.
	Secret bool `json:"secret,omitempty"`
	// Length of a generated secret in hex characters (default 64), for
	// apps that need a key of an exact length (Laravel's 32-character APP_KEY).
	Length int `json:"length,omitempty"`
	// Options: the only values the param takes (a select in the UI), e.g.
	// "false"/"true" for a switch that `when` reads.
	Options []string `json:"options,omitempty"`
}

// truthy is how `when` reads a filled value.
func truthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "yes", "on", "1":
		return true
	}
	return false
}

var (
	placeRe = regexp.MustCompile(`\$\{([a-z_][a-z0-9_]*)\}`)
	paramRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	// versionRe: semver and the like (1.2.0, 2024-05-01, v3+build).
	versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,39}$`)
	// A label value cannot hold "+".
	labelBadRe = regexp.MustCompile(`[^A-Za-z0-9._-]`)
)

// Parse reads and checks a template (YAML 1.2 or JSON).
func Parse(b []byte) (*Template, error) {
	js, err := yamlx.ToJSON(b)
	if err != nil {
		return nil, err
	}
	var v struct{ Version any }
	if json.Unmarshal(js, &v) == nil && v.Version != nil {
		if _, ok := v.Version.(string); !ok {
			return nil, fmt.Errorf("version: a string (quote it: version: \"%v\")", v.Version)
		}
	}
	var t Template
	if err := json.Unmarshal(js, &t); err != nil {
		return nil, err
	}
	t.Builtin, t.Source, t.Ref, t.ShadowedBy, t.Upstream, t.MemoryMB = false, "", "", "", nil, 0
	if t.Version != "" && !versionRe.MatchString(t.Version) {
		return nil, fmt.Errorf("version %q: letters, digits and . _ - +, at most 40 characters", t.Version)
	}
	if err := app.ValidSegment("template", t.Name); err != nil {
		return nil, err
	}
	if t.Title == "" {
		t.Title = t.Name
	}
	if len(t.Apps) == 0 {
		return nil, errors.New("apps: at least one")
	}
	known := map[string]bool{"name": true}
	for _, p := range t.Params {
		if !paramRe.MatchString(p.Name) || p.Name == "name" {
			return nil, fmt.Errorf("param %q: lowercase letters, digits and _ (\"name\" is the instance name)", p.Name)
		}
		if p.Length != 0 && (!p.Secret || p.Length < 16 || p.Length > 128) {
			return nil, fmt.Errorf("param %q: length is for secret params, 16-128 characters", p.Name)
		}
		if known[p.Name] {
			return nil, fmt.Errorf("param %q twice", p.Name)
		}
		if len(p.Options) > 0 && (p.Secret || (p.Default != "" && !slices.Contains(p.Options, p.Default)) || slices.Contains(p.Options, "")) {
			return nil, fmt.Errorf("param %q: options are non-empty values of a non-secret param, the default one of them", p.Name)
		}
		known[p.Name] = true
	}
	var unknown []string
	walk(map[string]any{"d": t.Databases, "a": t.Apps, "n": t.Notes}, func(s string) string {
		for _, m := range placeRe.FindAllStringSubmatch(s, -1) {
			if !known[m[1]] && !slices.Contains(unknown, m[1]) {
				unknown = append(unknown, m[1])
			}
		}
		return s
	})
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("placeholders without a param: %v", unknown)
	}
	// Placeholders filled with a sample must give a valid fragment.
	sample := map[string]string{}
	for _, p := range t.Params {
		sample[p.Name] = "x"
		if len(p.Options) > 0 {
			sample[p.Name] = p.Options[0]
		}
	}
	if _, _, _, err := t.Expand("sample", sample); err != nil {
		return nil, err
	}
	return &t, nil
}

// Builtin returns the templates shipped with flotila.
func Builtin() []*Template {
	var out []*Template
	files, _ := fs.Glob(builtinFS, "builtin/*.yaml")
	for _, f := range files {
		b, _ := builtinFS.ReadFile(f)
		t, err := Parse(b)
		if err != nil {
			panic(fmt.Sprintf("builtin template %s: %v", f, err)) // caught by tests
		}
		t.Builtin, t.Source, t.Ref = true, "builtin", t.Name
		out = append(out, t)
	}
	return out
}

// Expand fills the placeholders for an instance named name. values holds
// the params given; missing ones take their default, secret ones are
// generated. Every app gets the label template=<template name> unless set,
// and template-version=<version> when the template has one.
func (t *Template) Expand(name string, values map[string]string) (dbs, apps map[string]map[string]any, notes string, err error) {
	if err := app.ValidSegment("name", name); err != nil {
		return nil, nil, "", err
	}
	vals := map[string]string{"name": name}
	for k := range values {
		if !slices.ContainsFunc(t.Params, func(p Param) bool { return p.Name == k }) {
			return nil, nil, "", fmt.Errorf("unknown param %q", k)
		}
	}
	for _, p := range t.Params {
		v := values[p.Name]
		switch {
		case v != "":
		case p.Default != "":
			v = p.Default
		case len(p.Options) > 0:
			v = p.Options[0]
		case p.Secret:
			n := p.Length
			if n == 0 {
				n = 64
			}
			b := make([]byte, (n+1)/2)
			rand.Read(b)
			v = hex.EncodeToString(b)[:n]
		case p.Required:
			return nil, nil, "", fmt.Errorf("param %s is required", p.Name)
		}
		if len(p.Options) > 0 && v != "" && !slices.Contains(p.Options, v) {
			return nil, nil, "", fmt.Errorf("param %s: one of %s", p.Name, strings.Join(p.Options, ", "))
		}
		vals[p.Name] = v
	}
	fill := func(s string) string {
		return placeRe.ReplaceAllStringFunc(s, func(m string) string { return vals[m[2:len(m)-1]] })
	}
	var raw struct {
		D map[string]map[string]any `json:"d"`
		A map[string]map[string]any `json:"a"`
	}
	b, _ := json.Marshal(map[string]any{"d": t.Databases, "a": t.Apps})
	var doc any
	json.Unmarshal(b, &doc)
	doc = walk(doc, fill)
	b, _ = json.Marshal(doc)
	json.Unmarshal(b, &raw)
	// `when` keeps an app or a database only for a truthy filled value; an
	// env value {when, value, else} becomes value, else or nothing.
	for n, a := range raw.A {
		if !keepWhen(a) {
			delete(raw.A, n)
			continue
		}
		condEnv(a["env"])
		svcs, _ := a["services"].([]any)
		for _, sv := range svcs {
			if m, ok := sv.(map[string]any); ok {
				condEnv(m["env"])
			}
		}
	}
	for n, d := range raw.D {
		if !keepWhen(d) {
			delete(raw.D, n)
		}
	}
	if len(raw.A) == 0 {
		return nil, nil, "", errors.New("no app left after the when conditions")
	}
	for n, a := range raw.A {
		if err := app.ValidSegment("app", n); err != nil {
			return nil, nil, "", err
		}
		labels, _ := a["labels"].(map[string]any)
		if labels == nil {
			labels = map[string]any{}
		}
		if _, ok := labels["template"]; !ok {
			labels["template"] = t.Name
		}
		if _, ok := labels["template-version"]; !ok && t.Version != "" {
			labels["template-version"] = labelBadRe.ReplaceAllString(t.Version, "-")
		}
		a["labels"] = labels
	}
	for n := range raw.D {
		if err := app.ValidSegment("add-on", n); err != nil {
			return nil, nil, "", err
		}
		if _, clash := raw.A[n]; clash {
			return nil, nil, "", fmt.Errorf("%s is both an app and an add-on", n)
		}
	}
	return raw.D, raw.A, fill(t.Notes), nil
}

// keepWhen reads and removes an entry's `when`.
func keepWhen(m map[string]any) bool {
	w, ok := m["when"]
	if !ok {
		return true
	}
	delete(m, "when")
	s, _ := w.(string)
	return truthy(s)
}

// condEnv resolves the {when, value, else} values of an env map.
func condEnv(v any) {
	env, _ := v.(map[string]any)
	for k, val := range env {
		m, ok := val.(map[string]any)
		if !ok {
			continue
		}
		w, _ := m["when"].(string)
		switch e, hasElse := m["else"]; {
		case truthy(w):
			env[k] = m["value"]
		case hasElse:
			env[k] = e
		default:
			delete(env, k)
		}
	}
}

// walk replaces every string (map keys too).
func walk(v any, f func(string) string) any {
	switch x := v.(type) {
	case string:
		return f(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for _, k := range slices.Sorted(maps.Keys(x)) {
			out[f(k)] = walk(x[k], f)
		}
		return out
	case []any:
		for i, e := range x {
			x[i] = walk(e, f)
		}
	case map[string]map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[f(k)] = walk(map[string]any(e), f)
		}
		return out
	}
	return v
}

// UnmarshalJSON reads a template; one written before the rename to
// add-ons (#902) says "databases" and links {db: ...} (app.UpgradeAppMap).
func (t *Template) UnmarshalJSON(b []byte) error {
	type plain Template
	var v struct {
		plain
		Old map[string]map[string]any `json:"databases"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*t = Template(v.plain)
	if t.Databases == nil && v.Old != nil {
		t.Databases = v.Old
	}
	for _, m := range t.Apps {
		app.UpgradeAppMap(m)
	}
	return nil
}
