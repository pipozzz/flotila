package server

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/pipozzz/flotila/internal/store"
)

// Runbooks (#757): an alert rule's runbook says what to do when it fires.
// It is an http(s) URL, or a reference to a heading of the firing app's or
// database's notes ("notes" or "notes#<anchor>", notes.go), shown in the
// UI as #/apps/<id>?note=<anchor>. A rule without one links to its kind's
// section of the docs. The link is resolved when the alert fires and
// travels with it: the notification (every channel kind, templates'
// {{.Runbook}}), the event log and the inbox, an incident it opens, the
// alerts list and the Diagnose tab.

const (
	// runbookDocs is the guide page with a section per alert kind,
	// anchored by the kind's name with dashes (docs/guide/runbooks.md;
	// no underscores, which chat Markdown would escape in a bare link).
	runbookDocs = "https://flotila.dev/guide/runbooks#"
	// runbookMax caps a runbook (it is copied into every alert event).
	runbookMax = 300
)

var runbookNotesRe = regexp.MustCompile(`^notes(#[a-z0-9][a-z0-9-]{0,79})?$`)

// validRunbook checks a rule's runbook; scoped: the rule's kind is about
// apps and databases (only those have notes).
func validRunbook(ref string, scoped bool) error {
	if ref == "" {
		return nil
	}
	if len(ref) > runbookMax {
		return fmt.Errorf("runbook: at most %d characters", runbookMax)
	}
	if ref == "notes" || strings.HasPrefix(ref, "notes#") {
		if !runbookNotesRe.MatchString(ref) {
			return errors.New(`runbook: "notes" or "notes#<heading>" with the heading's anchor (lowercase letters, digits and dashes)`)
		}
		if !scoped {
			return errors.New("runbook: notes are an app's or database's, and this kind's alerts are about nodes or the cluster: use a URL")
		}
		return nil
	}
	return checkRunbookURL(ref)
}

// checkRunbookURL accepts an absolute http(s) URL with a host and no
// credentials, spaces or control characters (it is shown as a link).
func checkRunbookURL(s string) error {
	bad := errors.New(`runbook: an http(s) URL, or "notes" / "notes#<heading>" for the app's or database's notes`)
	if strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return bad
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Opaque != "" {
		return bad
	}
	return nil
}

// safeRunbookURL: an http(s) link from somewhere else (an inbound alert's
// annotation), or "" when it is not one.
func safeRunbookURL(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > runbookMax || checkRunbookURL(s) != nil {
		return ""
	}
	return s
}

// defaultRunbook is a kind's section of the docs ("" for an unknown kind).
func defaultRunbook(kind string) string {
	if _, ok := kindOf(kind); !ok {
		return ""
	}
	return runbookDocs + strings.ReplaceAll(kind, "_", "-")
}

// runbookTargets tells whether an alert's target (its name: a job ID) is
// an app or a database, for notes references.
type runbookTargets struct {
	apps, dbs map[string]bool
}

// runbookLink resolves a rule's runbook for an alert about target: a URL
// as it is; notes into the target's page in the UI (base: the public URL;
// a #/ address without one); the kind's docs otherwise, also for notes of
// a target that is no app or database.
func runbookLink(rule *store.AlertRule, target string, t runbookTargets, base string) string {
	ref := rule.Runbook
	if anchor, ok := strings.CutPrefix(ref, "notes"); ok && runbookNotesRe.MatchString(ref) {
		page := ""
		switch {
		case t.apps[target]:
			page = "#/apps/" + url.PathEscape(target)
		case t.dbs[target]:
			page = "#/addons/" + url.PathEscape(target)
		}
		if page == "" {
			return defaultRunbook(rule.Kind)
		}
		if a := strings.TrimPrefix(anchor, "#"); a != "" {
			page += "?note=" + a
		}
		if base != "" {
			return base + "/" + page
		}
		return page
	}
	if ref != "" {
		return ref
	}
	return defaultRunbook(rule.Kind)
}

// absoluteRunbook: the link if a message outside the UI can open it.
func absoluteRunbook(link string) string {
	if strings.HasPrefix(link, "https://") || strings.HasPrefix(link, "http://") {
		return link
	}
	return ""
}

// resolveRunbooks sets each condition's runbook link from its rule.
func (s *Server) resolveRunbooks(rules []*store.AlertRule, conds []condition) {
	byName := map[string]*store.AlertRule{}
	notes := false
	for _, r := range rules {
		byName[r.Name] = r
		notes = notes || strings.HasPrefix(r.Runbook, "notes")
	}
	var t runbookTargets
	base := ""
	if notes {
		t = runbookTargets{apps: map[string]bool{}, dbs: map[string]bool{}}
		if names, err := s.store.List(); err == nil {
			for _, n := range names {
				t.apps[n] = true
			}
		}
		if names, err := s.store.ListDBs(); err == nil {
			for _, n := range names {
				t.dbs[n] = true
			}
		}
		base = s.ackBase()
	}
	for i := range conds {
		if r := byName[conds[i].Rule]; r != nil {
			conds[i].Runbook = runbookLink(r, conds[i].Name, t, base)
		}
	}
}
