package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestSpecChanges(t *testing.T) {
	old := &app.App{ID: "shop--prod--web", Image: "nginx:1.27", Env: map[string]string{"A": "1", "B": "2", "GONE": "x"},
		Services: []app.Service{{Name: "web", Count: 2, CPU: 100, MemoryMB: 128, Domains: []string{"shop.example.com"}}, {Name: "worker", Count: 1}}}
	cur := cloneApp(old)
	cur.Image = "nginx:1.28"
	cur.Env["A"] = "secret-new"
	delete(cur.Env, "GONE")
	cur.Env["NEW"] = "n"
	cur.Services[0].Count = 3
	cur.Services[0].Domains = []string{"shop.example.com", "www.shop.example.com"}
	cur.Services = cur.Services[:1]
	cur.Build = "b-2" // not configuration
	got := map[string]specChange{}
	for _, c := range specChanges(deploySpec(old), deploySpec(cur)) {
		got[c.Path] = c
	}
	want := map[string]string{
		"image":                  "changed nginx:1.27 → nginx:1.28",
		"env.A":                  "changed  → ",
		"env.GONE":               "removed  → ",
		"env.NEW":                "added  → ",
		"services[web].count":    "changed 2 → 3",
		"services[web].domains":  `changed ["shop.example.com"] → ["shop.example.com","www.shop.example.com"]`,
		"services[worker].count": "removed 1 → ",
		"services[worker].name":  "removed worker → ",
	}
	for p, w := range want {
		c, ok := got[p]
		if !ok {
			t.Errorf("%s: missing (got %v)", p, got)
			continue
		}
		if s := fmt.Sprintf("%s %s → %s", c.Kind, c.From, c.To); s != w {
			t.Errorf("%s: %q, want %q", p, s, w)
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok && !strings.HasPrefix(p, "services[worker].") {
			t.Errorf("unexpected change %s: %+v", p, got[p])
		}
	}
	if strings.Contains(string(deploySpec(cur)), "secret-new") {
		t.Fatal("env value in the spec")
	}
	if len(specChanges(deploySpec(old), deploySpec(old))) != 0 {
		t.Fatal("changes between equal specs")
	}
}

func TestCommitLine(t *testing.T) {
	out := []byte("Cloning\nflotila: commit 0123456789abcdef0123456789abcdef01234567\r\nflotila-commit-time: 1\n")
	if got := commitLine(out); got != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatal(got)
	}
	if commitLine([]byte("flotila: commit $(oops)\n")) != "" {
		t.Fatal("accepted a non-SHA")
	}
}

func TestSpecChangesBuildArgs(t *testing.T) {
	old := &app.App{ID: "shop--prod--web", Source: &app.GitSource{Repo: "https://github.com/acme/web", BuildArgs: map[string]string{"VERSION": "1"}},
		Services: []app.Service{{Name: "web"}}}
	cur := cloneApp(old)
	cur.Source = &app.GitSource{Repo: old.Source.Repo, BuildArgs: map[string]string{"VERSION": "2", "NODE_ENV": "production"}, BuildSecrets: []string{"NPM_TOKEN"}}
	got := map[string]string{}
	for _, c := range specChanges(deploySpec(old), deploySpec(cur)) {
		got[c.Path] = fmt.Sprintf("%s %s → %s", c.Kind, c.From, c.To)
	}
	for p, w := range map[string]string{
		"source.build_args.VERSION":  "changed 1 → 2",
		"source.build_args.NODE_ENV": "added  → production",
		"source.build_secrets":       `added  → ["NPM_TOKEN"]`,
	} {
		if got[p] != w {
			t.Errorf("%s: %q, want %q (all: %v)", p, got[p], w, got)
		}
	}
}
