// Package changelog parses CHANGELOG.md (embedded in the binary by the
// root package) into releases and their sections for the UI's What's new
// dialog, and the GitHub releases API's answer for the update check.
package changelog

import (
	"regexp"
	"strconv"
	"strings"
)

// Release is one version's entry: `## [X.Y.Z] - date`, an intro and
// `### Title` sections (Breaking / action needed, Added, Changed, Fixed…).
type Release struct {
	Version  string    `json:"version"`
	Date     string    `json:"date,omitempty"`
	Intro    string    `json:"intro,omitempty"`
	Sections []Section `json:"sections"`
}

// Section is one `### Title` block of a release, as Markdown with list
// items unwrapped onto one line (the UI's Markdown subset needs that).
type Section struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// Breaking is the title of the section that says what to do on upgrade.
const Breaking = "Breaking / action needed"

var (
	releaseRe = regexp.MustCompile(`^## \[v?(\d+\.\d+\.\d+)\](?:\s*-\s*(\S+))?\s*$`)
	semverRe  = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)
)

// Parse reads a changelog: the releases newest first as in the file;
// [Unreleased] and the sections after the releases (## without a version)
// are left out.
func Parse(text string) []Release {
	var out []Release
	var cur *Release
	var sec *Section
	var buf []string
	flush := func() {
		body := Unwrap(strings.Join(buf, "\n"))
		buf = nil
		if cur == nil {
			return
		}
		if sec == nil {
			cur.Intro = body
		} else {
			sec.Body = body
			cur.Sections = append(cur.Sections, *sec)
		}
		sec = nil
	}
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, "## ") {
			flush()
			if cur != nil {
				out = append(out, *cur)
				cur = nil
			}
			if m := releaseRe.FindStringSubmatch(l); m != nil {
				cur = &Release{Version: m[1], Date: m[2], Sections: []Section{}}
			}
			continue
		}
		if cur == nil {
			continue
		}
		if t, ok := strings.CutPrefix(l, "### "); ok {
			flush()
			sec = &Section{Title: strings.TrimSpace(t)}
			continue
		}
		buf = append(buf, l)
	}
	flush()
	if cur != nil {
		out = append(out, *cur)
	}
	return out
}

// Between: the releases newer than since and not newer than until
// ("" or not a version: no bound), newest first, at most max (0: all).
func Between(rels []Release, since, until string, max int) []Release {
	out := []Release{}
	for _, r := range rels {
		if since != "" && Valid(since) && Compare(r.Version, since) <= 0 {
			continue
		}
		if until != "" && Valid(until) && Compare(r.Version, until) > 0 {
			continue
		}
		out = append(out, r)
		if max > 0 && len(out) == max {
			break
		}
	}
	return out
}

// Section returns a release's section by title ("" when it has none).
func (r Release) Section(title string) string {
	for _, s := range r.Sections {
		if strings.EqualFold(s.Title, title) {
			return s.Body
		}
	}
	return ""
}

// Valid: v is X.Y.Z (a leading v allowed).
func Valid(v string) bool { return semverRe.MatchString(v) }

// Canon: X.Y.Z without the leading v ("" when not a version).
func Canon(v string) string {
	if !Valid(v) {
		return ""
	}
	return strings.TrimPrefix(v, "v")
}

// Compare orders two versions (-1, 0, 1); one that is not X.Y.Z sorts
// before every version.
func Compare(a, b string) int {
	pa, oka := parts(a)
	pb, okb := parts(b)
	switch {
	case !oka && !okb:
		return 0
	case !oka:
		return -1
	case !okb:
		return 1
	}
	for i := range 3 {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

func parts(v string) ([3]int, bool) {
	m := semverRe.FindStringSubmatch(v)
	if m == nil {
		return [3]int{}, false
	}
	var p [3]int
	for i := range 3 {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return [3]int{}, false
		}
		p[i] = n
	}
	return p, true
}

var itemRe = regexp.MustCompile(`^(\s*)(?:[-*+]|\d+[.)])\s+`)

// Unwrap joins the wrapped lines of list items onto the item's line and
// the lines of a paragraph onto one, keeping blank lines, headings and
// fenced code; the text is trimmed.
func Unwrap(md string) string {
	var out []string
	inCode := false
	itemIndent := -1 // indent of the open list item's marker, -1: none
	para := false
	for _, l := range strings.Split(md, "\n") {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, "```"):
			inCode = !inCode
			out = append(out, l)
			itemIndent, para = -1, false
			continue
		case inCode:
			out = append(out, l)
			continue
		case t == "":
			out = append(out, "")
			itemIndent, para = -1, false
			continue
		case headingRe.MatchString(t):
			out = append(out, t)
			itemIndent, para = -1, false
			continue
		}
		if m := itemRe.FindStringSubmatch(l); m != nil {
			out = append(out, strings.TrimRight(l, " \t"))
			itemIndent, para = len(m[1]), false
			continue
		}
		indent := len(l) - len(strings.TrimLeft(l, " \t"))
		if (itemIndent >= 0 && indent > itemIndent) || para {
			out[len(out)-1] += " " + t
			continue
		}
		out = append(out, t)
		itemIndent, para = -1, true
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
