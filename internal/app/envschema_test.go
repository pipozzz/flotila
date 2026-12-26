package app

import (
	"strings"
	"testing"
)

func TestEnvSchemaTypes(t *testing.T) {
	cases := []struct {
		k      EnvSchemaKey
		good   []string
		bad    []string
		phrase string
	}{
		{EnvSchemaKey{}, []string{"anything", ""}, nil, ""},
		{EnvSchemaKey{Type: "int"}, []string{"42", "-7", " 3 "}, []string{"4.2", "x", "1e3"}, "not an integer"},
		{EnvSchemaKey{Type: "bool"}, []string{"true", "FALSE", "1", "no", "On"}, []string{"maybe", "2"}, "not a boolean"},
		{EnvSchemaKey{Type: "url"}, []string{"https://example.com/x", "postgres://u@db:5432/app", "redis://cache"}, []string{"example.com", "/path", "https://"}, "not a URL"},
		{EnvSchemaKey{Type: "email"}, []string{"ops@example.com"}, []string{"ops", "Ops <ops@example.com>", "a@b c"}, "not an email"},
		{EnvSchemaKey{Type: "enum", Enum: []string{"debug", "info"}}, []string{"info"}, []string{"INFO", "warn"}, "not one of debug, info"},
		{EnvSchemaKey{Type: "regexp", Pattern: `[a-z]+-\d`}, []string{"eu-1"}, []string{"eu-1x", "xeu-1 ", "EU-1"}, "does not match"},
	}
	for _, c := range cases {
		for _, v := range c.good {
			if m := c.k.Check(v); m != "" {
				t.Errorf("%s %q: %s", c.k.Type, v, m)
			}
		}
		for _, v := range c.bad {
			m := c.k.Check(v)
			if !strings.Contains(m, c.phrase) {
				t.Errorf("%s %q: %q", c.k.Type, v, m)
			}
			if v != "" && strings.Contains(m, v) && c.k.Type != "enum" {
				t.Errorf("%s: the value in the message %q", c.k.Type, m)
			}
		}
	}
	// References and sealed values are checked for presence only.
	k := EnvSchemaKey{Type: "int", Required: true}
	for _, v := range []string{"${{db.PORT}}", "${{secret:vault:p#k}}", "sealed:v1:abc"} {
		if m := k.Check(v); m != "" {
			t.Errorf("%q: %s", v, m)
		}
	}
	// An empty value of a required key: invalid (a warning), not missing.
	src := &EnvSources{}
	src.Add("K", "", "")
	if ps := CheckEnvSchema(map[string]*EnvSchemaKey{"K": &k}, src); len(ps) != 1 || ps[0].Problem != "invalid" || !strings.Contains(ps[0].Detail, "empty") {
		t.Errorf("empty required: %+v", ps)
	}
}

func TestEnvSchemaValidate(t *testing.T) {
	bad := map[string]*EnvSchemaKey{
		"1BAD":  {},
		"A":     {Type: "number"},
		"B":     {Type: "enum"},
		"C":     {Enum: []string{"x"}},
		"D":     {Type: "regexp"},
		"E":     {Pattern: "x"},
		"F":     {Type: "regexp", Pattern: "("},
		"G":     nil,
		"H":     {Type: "enum", Enum: []string{"a,b"}},
		"I":     {Type: "enum", Enum: []string{"a", "a"}},
		"OK":    {Type: "url", Required: true},
		"OK_RE": {Type: "regexp", Pattern: "x+"},
	}
	a := &App{EnvSchema: bad}
	a.normalizeEnvSchema()
	err := a.validEnvSchema()
	if err == nil {
		t.Fatal("no error")
	}
	for _, s := range []string{`"1BAD"`, "A: type", "B: type enum", "C: enum is", "D: type regexp", "E: pattern is", "F: pattern", "G: an object", "H: enum", "I: enum"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("missing %q in %v", s, err)
		}
	}
	if strings.Contains(err.Error(), "OK") {
		t.Errorf("valid keys refused: %v", err)
	}
	a = &App{EnvSchema: map[string]*EnvSchemaKey{"X": {Type: " String "}}}
	a.normalizeEnvSchema()
	if a.EnvSchema["X"].Type != "" || a.validEnvSchema() != nil {
		t.Fatal(a.EnvSchema["X"])
	}
}

func TestCheckEnvSchema(t *testing.T) {
	schema := map[string]*EnvSchemaKey{
		"DATABASE_URL": {Required: true, Type: "url"},
		"PORT":         {Type: "int", Description: "listen port"},
		"MODE":         {Required: true, Type: "enum", Enum: []string{"a", "b"}},
		"OPTIONAL":     {},
		"MISSING":      {Required: true, Description: "the API key"},
	}
	a := &App{Env: map[string]string{"PORT": "eighty"}, Services: []Service{{Name: "worker", Env: map[string]string{"MODE": "c"}}}}
	src := AppEnvSources(a, func(_, key, _ string) bool { return key == "SECRET" })
	src.Has("DATABASE_URL")
	a.Env["SECRET"] = "abc"
	if p := CheckEnvSchema(map[string]*EnvSchemaKey{"SECRET": {Type: "int"}}, AppEnvSources(a, func(_, key, _ string) bool { return key == "SECRET" })); len(p) != 0 {
		t.Fatalf("a secret checked: %+v", p)
	}
	delete(a.Env, "SECRET")
	ps := CheckEnvSchema(schema, src)
	if len(ps) != 3 {
		t.Fatalf("%+v", ps)
	}
	if ps[0].Key != "MISSING" || ps[0].Problem != "missing" || ps[0].Description != "the API key" {
		t.Errorf("%+v", ps[0])
	}
	if ps[1].Key != "MODE" || ps[1].Problem != "invalid" || !strings.Contains(ps[1].Detail, "(in service worker)") {
		t.Errorf("%+v", ps[1])
	}
	if ps[2].Key != "PORT" || ps[2].Detail != "not an integer" || ps[2].Description != "listen port" {
		t.Errorf("%+v", ps[2])
	}
	for _, p := range ps {
		if strings.Contains(p.String(), "eighty") {
			t.Fatal(p.String())
		}
	}
	if got := MissingRequired(ps); len(got) != 1 || got[0] != "MISSING" {
		t.Fatal(got)
	}
}
