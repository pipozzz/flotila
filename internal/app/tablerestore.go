package app

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Table restore: chosen tables of a database backup restored without
// touching the rest (server/tablerestore.go, render/tablerestore.go).

// TableRestoreKinds are the kinds whose backups restore table by table:
// postgres custom-format dumps (pg_restore -l/-L) and mysqldump text.
var TableRestoreKinds = map[string]bool{"postgres": true, "mysql": true, "mariadb": true}

// MaxRestoreTables caps the tables of one restore.
const MaxRestoreTables = 50

// Where restored tables land.
const (
	// TablesRename: under a new name <table>_restored_<time> next to the
	// table (the default).
	TablesRename = "rename"
	// TablesOriginal: under their own names; created where they do not
	// exist, or with replace their rows replaced.
	TablesOriginal = "original"
)

// tableIdent is the name part a table restore accepts: plain identifiers
// only, so a name is safe in shell, awk and SQL without escaping.
var tableIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

// ValidTableName reports whether a listed table can be restored: postgres
// "schema.table", mysql/mariadb "table", each part a plain identifier.
func ValidTableName(kind, name string) bool {
	if kind == "postgres" {
		s, t, ok := strings.Cut(name, ".")
		return ok && tableIdent.MatchString(s) && tableIdent.MatchString(t)
	}
	return tableIdent.MatchString(name)
}

// PickTables checks the requested tables against the snapshot's list:
// postgres names without a schema mean public. The result keeps the
// request's order without duplicates.
func PickTables(kind string, want, available []string) ([]string, error) {
	if len(want) == 0 {
		return nil, errors.New("tables: name at least one table")
	}
	if len(want) > MaxRestoreTables {
		return nil, fmt.Errorf("tables: at most %d per restore", MaxRestoreTables)
	}
	var out []string
	for _, w := range want {
		w = strings.TrimSpace(w)
		if kind == "postgres" && !strings.Contains(w, ".") {
			w = "public." + w
		}
		if !ValidTableName(kind, w) {
			return nil, fmt.Errorf("tables: %q is not a plain table name", w)
		}
		if !slices.Contains(available, w) {
			return nil, fmt.Errorf("tables: %s is not in the backup", w)
		}
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out, nil
}

// RestoredName is the name a table gets in rename mode: the table name
// (cut so the whole fits in 63 characters) + "_restored_" + stamp.
func RestoredName(table, stamp string) string {
	suffix := "_restored_" + stamp
	if max := 63 - len(suffix); len(table) > max {
		table = table[:max]
	}
	return table + suffix
}

// TableTarget is one restored table: Table in the backup, As the table
// it becomes (postgres: schema.table).
type TableTarget struct {
	Table string `json:"table"`
	As    string `json:"as"`
}

// TableTargets names the tables a restore creates or replaces.
func TableTargets(kind string, tables []string, target, stamp string) []TableTarget {
	out := make([]TableTarget, 0, len(tables))
	for _, t := range tables {
		as := t
		if target != TablesOriginal {
			if s, n, ok := strings.Cut(t, "."); ok && kind == "postgres" {
				as = s + "." + RestoredName(n, stamp)
			} else {
				as = RestoredName(t, stamp)
			}
		}
		out = append(out, TableTarget{Table: t, As: as})
	}
	return out
}
