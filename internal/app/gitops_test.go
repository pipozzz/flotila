package app

import (
	"strings"
	"testing"
	"time"
)

func TestGitOpsValidate(t *testing.T) {
	ok := []GitOps{
		{Repo: "https://github.com/acme/infra.git", GitHub: "acme"},
		{Repo: "https://gitlab.example.com/group/sub/infra", Git: "gl", Branch: "prod", Path: "/deploy/flotila.yaml", Mode: "Apply", SelfHeal: true, Role: "admin", Interval: "1m"},
		{URL: "https://example.com/flotila.yaml", Mode: "plan"},
	}
	for _, g := range ok {
		g.Normalize()
		if err := g.Validate(); err != nil {
			t.Errorf("%+v: %v", g, err)
		}
	}
	g := GitOps{Repo: "https://github.com/acme/infra.git/", GitHub: "acme"}
	g.Normalize()
	if g.Repo != "https://github.com/acme/infra" || g.Branch != "main" || g.Path != "flotila.yaml" || g.Mode != "plan" || g.Role != "deployer" || g.Every() != 5*time.Minute {
		t.Fatalf("defaults: %+v", g)
	}
	bad := map[string]GitOps{
		"one of":    {Repo: "https://github.com/a/b"},
		"not both":  {URL: "https://x/f.yaml", Repo: "https://github.com/a/b"},
		"one of ":   {GitHub: "a", Git: "b", Repo: "https://github.com/a/b"},
		"repo":      {GitHub: "a", Repo: "git@github.com:a/b"},
		"path":      {GitHub: "a", Repo: "https://github.com/a/b", Path: "../x.yaml"},
		"branch":    {GitHub: "a", Repo: "https://github.com/a/b", Branch: "a b"},
		"mode":      {URL: "https://x/f", Mode: "sync"},
		"role":      {URL: "https://x/f", Role: "viewer"},
		"interval":  {URL: "https://x/f", Interval: "30s"},
		"self_heal": {URL: "https://x/f", SelfHeal: true},
		"url":       {URL: "ftp://x/f"},
	}
	for want, g := range bad {
		g.Normalize()
		err := g.Validate()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}
