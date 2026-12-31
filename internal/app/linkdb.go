package app

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Databases inside an add-on: a link's Database names one next to the
// add-on's main database (the one with the add-on's name), so several
// apps share one server without seeing each other's tables. Backups,
// restores, clones and major upgrades take every one of them
// (render/innerdb.go).

// InnerDBPattern is what a database inside an add-on may be called; it is
// also a POSIX regular expression for the servers' own ~ and REGEXP.
const InnerDBPattern = `^[a-z][a-z0-9_]{0,47}$`

var innerDBRe = regexp.MustCompile(InnerDBPattern)

// reservedInner are the engines' own databases.
var reservedInner = []string{"postgres", "template0", "template1", "mysql", "sys", "information_schema", "performance_schema"}

// ValidInnerDB checks the name of a database inside an add-on of kind
// whose main database is main ("" = not known yet).
func ValidInnerDB(kind, main, name string) error {
	switch {
	case kind != "" && !slices.Contains(LinkRoleKinds, kind):
		return fmt.Errorf("databases of their own are for %s, not %s", strings.Join(LinkRoleKinds, ", "), kind)
	case !innerDBRe.MatchString(name):
		return fmt.Errorf("database %q: a lowercase letter, then lowercase letters, digits or _ (at most 48)", name)
	case slices.Contains(reservedInner, name) || strings.HasPrefix(name, "pg_"):
		return fmt.Errorf("database %q is the server's own", name)
	case name == main:
		return fmt.Errorf("database %q is the add-on's main database: leave database empty to use it", name)
	}
	return nil
}

func (l DBLink) validateDatabase() error {
	if l.Database == "" {
		return nil
	}
	if err := ValidInnerDB(l.Kind, l.Name, l.Database); err != nil {
		return fmt.Errorf("add-on %q: %w", l.DB, err)
	}
	if l.Pooled {
		return fmt.Errorf("add-on %q: a link with a database of its own cannot be pooled (the pooler serves the main database)", l.DB)
	}
	return nil
}
