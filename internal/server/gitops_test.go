package server

import (
	"strings"
	"testing"
)

func TestCLIEscapes(t *testing.T) {
	js, err := cliEscapes([]byte("project: p\nenvironments:\n  s:\n    env_groups:\n      g: {env: {A: \"$${X}\", B: \"${{db.URL}}\", C: null}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := parseDoc(js)
	if err != nil {
		t.Fatal(err)
	}
	env := d.Environments["s"].EnvGroups["g"].Env
	if env["A"] != "${X}" || env["B"] != "${{db.URL}}" || env["C"] != nil {
		t.Fatalf("env: %v", env)
	}
	if _, err := cliEscapes([]byte("project: p\nenvironments: {s: {env_groups: {g: {env: {A: \"x${SECRET}y\"}}}}}\n")); err == nil || !strings.Contains(err.Error(), "${SECRET}") {
		t.Fatalf("placeholder: %v", err)
	}
}
