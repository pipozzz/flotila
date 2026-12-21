package app

import (
	"strings"
	"testing"
)

func TestBuildArgsValidate(t *testing.T) {
	long := strings.Repeat("x", MaxBuildArgValue+1)
	for _, c := range []struct {
		args    map[string]string
		secrets []string
		err     string
	}{
		{map[string]string{"VERSION": "1.2", "node_env": "production", "EMPTY": ""}, []string{"NPM_TOKEN"}, ""},
		{map[string]string{"1BAD": "x"}, nil, "invalid name"},
		{map[string]string{"A-B": "x"}, nil, "invalid name"},
		{map[string]string{"LONG": long}, nil, "at most 4096 bytes"},
		{map[string]string{"NUL": "a\x00b"}, nil, "at most 4096 bytes"},
		{nil, []string{"bad name"}, "invalid name"},
		{nil, []string{"GIT_AUTH_TOKEN"}, "clone token"},
		{nil, []string{"A", "A"}, "A twice"},
		{map[string]string{"A": "1"}, []string{"A"}, "also a build argument"},
	} {
		a := &App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Source: &GitSource{Repo: "https://github.com/acme/web", BuildArgs: c.args, BuildSecrets: c.secrets},
			Services: []Service{{Name: "web", Port: 3000}}}
		a.Defaults()
		err := a.Validate()
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%v %v: %v, want %q", c.args, c.secrets, err, c.err)
		}
	}
}

func TestBuildSecretValues(t *testing.T) {
	g := &GitSource{BuildSecrets: []string{"NPM_TOKEN", "EMPTY"}}
	v, err := g.BuildSecretValues(map[string]string{"NPM_TOKEN": "t", "EMPTY": "", "OTHER": "o"})
	if err != nil || len(v) != 2 || v["NPM_TOKEN"] != "t" {
		t.Fatalf("%v %v", v, err)
	}
	if _, err := g.BuildSecretValues(map[string]string{"OTHER": "o"}); err == nil || !strings.Contains(err.Error(), "NPM_TOKEN, EMPTY not in the app's env") {
		t.Fatalf("missing: %v", err)
	}
	if v, err := (&GitSource{}).BuildSecretValues(nil); v != nil || err != nil {
		t.Fatal("no secrets")
	}
}
