package changelog

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pipozzz/flotila"
)

func TestParseRealChangelog(t *testing.T) {
	rels := Parse(flotila.Changelog)
	if len(rels) < 50 {
		t.Fatalf("only %d releases parsed", len(rels))
	}
	if rels[len(rels)-1].Version != "0.1.0" {
		t.Errorf("oldest = %s", rels[len(rels)-1].Version)
	}
	for i, r := range rels {
		if !Valid(r.Version) || r.Version == "" {
			t.Fatalf("release %d: version %q", i, r.Version)
		}
		if i > 0 && Compare(rels[i-1].Version, r.Version) <= 0 {
			t.Errorf("%s listed before %s", rels[i-1].Version, r.Version)
		}
		if r.Date == "" {
			t.Errorf("%s: no date", r.Version)
		}
		for _, s := range r.Sections {
			if s.Title == "" {
				t.Errorf("%s: a section without a title", r.Version)
			}
			// The UI's Markdown subset needs every list item on one line.
			for _, l := range strings.Split(s.Body, "\n") {
				if strings.HasPrefix(l, "  ") && !itemRe.MatchString(l) {
					t.Errorf("%s/%s: a wrapped line left: %q", r.Version, s.Title, l)
				}
			}
		}
		if strings.Contains(r.Intro, "Terraform provider") && strings.Contains(r.Intro, "](https://registry.terraform.io") {
			t.Errorf("%s: the trailing Terraform section leaked into the intro", r.Version)
		}
	}
	// Recent releases put Breaking / action needed first.
	if rels[0].Sections[0].Title != Breaking {
		t.Errorf("newest release's first section = %q", rels[0].Sections[0].Title)
	}
	if rels[0].Section(Breaking) == "" {
		t.Error("newest release: no Breaking / action needed text")
	}
	// The link references at the end are not part of 0.1.0.
	last := rels[len(rels)-1]
	if strings.Contains(last.Intro, "[0.36.0]:") || len(last.Sections) != 0 {
		t.Errorf("0.1.0 = %+v", last)
	}
}

func TestParse(t *testing.T) {
	src := "# Changelog\n\nIntro.\n\n## [Unreleased]\n\n- later\n\n## [1.2.0] - 2026-01-02\n\nTwo lines\nof intro.\n\n### Breaking / action needed\n\n- One item\n  wrapped here (#801\n  #802).\n  - nested\n    too.\n\n### Added\n\n```\ncode\n  kept\n```\n\n## [1.1.0] - 2026-01-01\n\n### Fixed\n\n- x\n\n## Terraform provider\n\nNot a release.\n"
	rels := Parse(src)
	if len(rels) != 2 || rels[0].Version != "1.2.0" || rels[0].Date != "2026-01-02" || rels[1].Version != "1.1.0" {
		t.Fatalf("%+v", rels)
	}
	if rels[0].Intro != "Two lines of intro." {
		t.Errorf("intro %q", rels[0].Intro)
	}
	if got := rels[0].Section(Breaking); got != "- One item wrapped here (#801 #802).\n  - nested too." {
		t.Errorf("breaking %q", got)
	}
	if got := rels[0].Section("added"); got != "```\ncode\n  kept\n```" {
		t.Errorf("added %q", got)
	}
	if rels[1].Intro != "" || rels[1].Section("Fixed") != "- x" {
		t.Errorf("%+v", rels[1])
	}
	if b := Between(rels, "1.1.0", "", 0); len(b) != 1 || b[0].Version != "1.2.0" {
		t.Errorf("between %+v", b)
	}
	if b := Between(rels, "", "1.1.0", 0); len(b) != 1 || b[0].Version != "1.1.0" {
		t.Errorf("until %+v", b)
	}
	if b := Between(rels, "0.9.0", "dev", 1); len(b) != 1 || b[0].Version != "1.2.0" {
		t.Errorf("max %+v", b)
	}
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"0.10.0", "0.9.9", 1}, {"v1.0.0", "1.0.0", 0}, {"1.0.0", "1.0.1", -1}, {"dev", "0.1.0", -1}, {"dev", "x", 0}, {"2.0.0", "", 1}} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d", c.a, c.b, got)
		}
	}
	if Canon("v0.5.1") != "0.5.1" || Canon("0.5") != "" || Canon("v0.5.1-rc1") != "" {
		t.Error("Canon")
	}
}

func TestParseGitHub(t *testing.T) {
	b := []byte(`[
	 {"tag_name":"v0.9.0","name":"v0.9.0","html_url":"https://github.com/pipozzz/flotila/releases/tag/v0.9.0","published_at":"2026-01-01T10:00:00Z","body":"Intro\n\n## Breaking / action needed\n\n- Run a\n  migration.\n\n## Added\n\n- b"},
	 {"tag_name":"v0.11.0","name":"v0.11.0","html_url":"https://evil.example/x","published_at":"2026-01-03T10:00:00Z","body":"### Breaking\nNone.\n### Fixed\n- c"},
	 {"tag_name":"v0.12.0-rc1","prerelease":true},
	 {"tag_name":"v0.13.0","draft":true},
	 {"tag_name":"terraform-provider/v0.20.0","name":"tf"},
	 {"tag_name":"v0.10.0","name":"  v0.10.0\n  ","body":""}
	]`)
	rels, err := ParseGitHub(b, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 3 || rels[0].Version != "0.11.0" || rels[1].Version != "0.10.0" || rels[2].Version != "0.9.0" {
		t.Fatalf("%+v", rels)
	}
	if rels[0].URL != "" || rels[0].Breaking != "None." {
		t.Errorf("0.11.0 = %+v", rels[0])
	}
	if rels[2].Breaking != "- Run a migration." || rels[2].URL == "" || rels[2].Published.IsZero() {
		t.Errorf("0.9.0 = %+v", rels[2])
	}
	if rels[1].Name != "v0.10.0" || rels[1].Breaking != "" {
		t.Errorf("0.10.0 = %+v", rels[1])
	}
	if n := Newer(rels, "0.10.0"); len(n) != 1 || n[0].Version != "0.11.0" {
		t.Errorf("newer %+v", n)
	}
	if r, _ := ParseGitHub(b, 1); len(r) != 1 {
		t.Errorf("max: %d", len(r))
	}
	if _, err := ParseGitHub([]byte(`{"message":"rate limited"}`), 0); err == nil {
		t.Error("an object read as a list")
	}
	long := strings.Repeat("é", BreakingMax)
	if c := cut(long, BreakingMax); len(c) > BreakingMax || !strings.HasSuffix(c, "…") || !utf8.ValidString(c) {
		t.Errorf("cut: %d", len(c))
	}
}
