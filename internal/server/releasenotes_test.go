package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/github"
)

func TestReleaseLine(t *testing.T) {
	for _, c := range []struct{ msg, author, group, line string }{
		{"feat: Apple Pay at checkout (#12)", "Dana", "Features", "- Apple Pay at checkout (#12) (Dana)"},
		{"fix(cart): totals for bundles", "", "Fixes", "- **cart:** totals for bundles"},
		{"feat(api)!: drop v1", "Ann", "Features", "- **api:** drop v1 (breaking) (Ann)"},
		{"chore: bump deps", "Bo", "Other", "- chore: bump deps (Bo)"},
		{"Update README", "Bo", "Other", "- Update README (Bo)"},
		{"FIX: case", "", "Fixes", "- case"},
		{"refactor!: new layout", "", "Other", "- refactor!: new layout (breaking)"},
	} {
		g, l := releaseLine(github.CompareCommit{Message: c.msg, Author: c.author})
		if g != c.group || l != c.line {
			t.Errorf("%q: got %q %q, want %q %q", c.msg, g, l, c.group, c.line)
		}
	}
}

func TestCommitSectionGroups(t *testing.T) {
	cr := commitRange{Available: true, Total: 5, URL: "https://forge/compare", Commits: []github.CompareCommit{
		{Message: "fix: one"}, {Message: "feat: two"}, {Message: "docs: three"}, {Message: "feat: four"},
	}}
	got := commitSection(cr)
	fi, fx, ot := strings.Index(got, "### Features"), strings.Index(got, "### Fixes"), strings.Index(got, "### Other")
	if fi < 0 || fx < fi || ot < fx {
		t.Fatalf("groups out of order:\n%s", got)
	}
	if strings.Index(got, "- four") > strings.Index(got, "- two") {
		t.Errorf("newest first expected:\n%s", got)
	}
	if !strings.Contains(got, "And 1 more commits.") || !strings.Contains(got, "[All changes](https://forge/compare)") {
		t.Errorf("missing tail:\n%s", got)
	}
	if commitSection(commitRange{Reason: reasonNoRepo}) != "" {
		t.Error("image apps: no commits line")
	}
	if !strings.Contains(commitSection(commitRange{Reason: "no connection"}), "no connection") {
		t.Error("reason not shown")
	}
}

func TestSettingsLines(t *testing.T) {
	changes := []specChange{
		{Path: "image", Kind: "changed", From: "a:1", To: "a:2"},
		{Path: "env.API_KEY", Kind: "changed"},
		{Path: "env.NEW", Kind: "added", To: "sha256:x"},
		{Path: "env.OLD", Kind: "removed"},
		{Path: "services[web].memory_mb", Kind: "changed", From: "256", To: "512"},
		{Path: "services[web].count", Kind: "changed", From: "2", To: "3"},
		{Path: "services[web].health.path", Kind: "added", To: "/up"},
		{Path: "services[web].env.TOKEN", Kind: "added"},
		{Path: "services[worker].name", Kind: "added", To: "worker"},
		{Path: "services[worker].cpu", Kind: "added", To: "100"},
		{Path: "source.branch", Kind: "changed", From: "main", To: "dev"},
		{Path: "services[web].files[/etc/app.conf].path", Kind: "added", To: "/etc/app.conf"},
		{Path: "services[web].files[/etc/app.conf].content_sha256", Kind: "added", To: "abc"},
		{Path: "services[web].sidecars[proxy].image", Kind: "changed", From: "x:1", To: "x:2"},
		{Path: "services[web].sidecars[proxy].env.PROXY_PW", Kind: "changed"},
	}
	got := strings.Join(settingsLines(changes), "\n")
	want := strings.Join([]string{
		"New image",
		"Settings changed: `source.branch`",
		"Service `web`: `memory_mb`, `count` changed; `health.path` added",
		"Config file `/etc/app.conf` of service `web` added",
		"Sidecar `proxy` of service `web`: `image` changed",
		"Service `worker` added",
		"Env values changed: `API_KEY`, `proxy:PROXY_PW`",
		"Env keys added: `NEW`, `web:TOKEN`",
		"Env keys removed: `OLD`",
	}, "\n")
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	for _, secret := range []string{"256", "512", "/up", "a:2", "sha256", "main", "dev", "abc", "x:2"} {
		if strings.Contains(got, secret) {
			t.Errorf("a value leaked: %q", secret)
		}
	}
}

func TestGenerateReleaseNotes(t *testing.T) {
	if got := generateReleaseNotes(commitRange{}, nil, true); !strings.Contains(got, "first deploy") {
		t.Errorf("first: %q", got)
	}
	if got := generateReleaseNotes(commitRange{Reason: reasonNoRepo}, []specChange{}, false); !strings.Contains(got, "Nothing changed") {
		t.Errorf("empty: %q", got)
	}
	got := generateReleaseNotes(commitRange{Available: true, Commits: []github.CompareCommit{{Message: "feat: x"}}},
		[]specChange{{Path: "env.A", Kind: "added"}}, false)
	if !strings.HasPrefix(got, "## Changes\n\n### Features\n\n- x\n") || !strings.Contains(got, "## Settings\n\n- Env keys added: `A`\n") {
		t.Errorf("notes:\n%s", got)
	}
}
