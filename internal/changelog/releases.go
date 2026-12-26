package changelog

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Published is a release of flotila on GitHub, as the update check keeps
// it: the version, its page, when and the Breaking / action needed text.
type Published struct {
	Version   string    `json:"version"`
	Name      string    `json:"name,omitempty"`
	URL       string    `json:"url,omitempty"`
	Published time.Time `json:"published,omitzero"`
	Breaking  string    `json:"breaking,omitempty"`
}

// BreakingMax caps the kept Breaking / action needed text of a release.
const BreakingMax = 2000

var headingRe = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)

// githubRelease: the fields of the GitHub releases API used here.
type githubRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	HTMLURL     string    `json:"html_url"`
	Body        string    `json:"body"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
}

// ParseGitHub reads the GitHub releases API's list: published, not
// pre-release releases tagged vX.Y.Z (other tags, such as the Terraform
// provider's, are skipped), newest version first, at most max.
func ParseGitHub(b []byte, max int) ([]Published, error) {
	var in []githubRelease
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, fmt.Errorf("releases: %w", err)
	}
	seen := map[string]bool{}
	out := []Published{}
	for _, r := range in {
		v := Canon(r.TagName)
		if r.Draft || r.Prerelease || v == "" || seen[v] || !strings.HasPrefix(r.TagName, "v") {
			continue
		}
		seen[v] = true
		p := Published{Version: v, Name: oneLine(r.Name, 200), Published: r.PublishedAt.UTC(), Breaking: cut(BreakingSection(r.Body), BreakingMax)}
		if strings.HasPrefix(r.HTMLURL, "https://github.com/") {
			p.URL = r.HTMLURL
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool { return Compare(out[i].Version, out[j].Version) > 0 })
	if max > 0 && len(out) > max {
		out = out[:max]
	}
	return out, nil
}

// BreakingSection: the Breaking / action needed section of release notes
// (any heading level whose title starts with "Breaking"), unwrapped; ""
// when there is none.
func BreakingSection(md string) string {
	var buf []string
	level := 0
	for _, l := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		if m := headingRe.FindStringSubmatch(l); m != nil {
			if level > 0 && len(m[1]) <= level {
				break
			}
			if level == 0 && strings.HasPrefix(strings.ToLower(m[2]), "breaking") {
				level = len(m[1])
				continue
			}
		}
		if level > 0 {
			buf = append(buf, l)
		}
	}
	return Unwrap(strings.Join(buf, "\n"))
}

// Newer: the releases newer than v, newest first.
func Newer(rels []Published, v string) []Published {
	out := []Published{}
	for _, r := range rels {
		if Compare(r.Version, v) > 0 {
			out = append(out, r)
		}
	}
	return out
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	return cut(s, max)
}

// cut shortens s to at most max bytes on a rune boundary, marking it.
func cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	limit := max - len("…")
	n := 0
	for i, c := range s {
		if i+utf8.RuneLen(c) > limit {
			break
		}
		n = i + utf8.RuneLen(c)
	}
	return s[:n] + "…"
}
