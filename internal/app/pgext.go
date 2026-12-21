package app

import (
	"fmt"
	"slices"
	"strings"
)

// Postgres extensions per database (Database.PGExtensions): created with
// CREATE EXTENSION IF NOT EXISTS through exec in the primary when the
// database is saved and running, retried by the maintenance loop until
// they are in (server/pgext.go). Only names from PGContrib (in the
// official image's contrib) or the image's own extension (Extensions:
// vector, postgis, timescaledb) are accepted, so a name is never anything
// but a constant identifier in SQL.

// PGContrib: the contrib and bundled extensions every postgres image of
// the supported majors carries.
var PGContrib = []string{
	"btree_gin", "btree_gist", "citext", "fuzzystrmatch", "hstore", "intarray",
	"ltree", "pg_stat_statements", "pg_trgm", "pgcrypto", "tablefunc",
	"unaccent", "uuid-ossp",
}

// PGExtensionsAllowed are the names d may list in PGExtensions: PGContrib
// and the extension its image carries.
func (d *Database) PGExtensionsAllowed() []string {
	out := slices.Clone(PGContrib)
	for _, e := range d.Extensions {
		if _, ok := ExtensionImages[e]; ok && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	slices.Sort(out)
	return out
}

// PGExtensionAllowed reports whether name is in the allow list of d.
func (d *Database) PGExtensionAllowed(name string) bool {
	return slices.Contains(d.PGExtensionsAllowed(), name)
}

// PGExtensionSQL creates one extension (an allowed name: quoting is plain).
func PGExtensionSQL(name string) string {
	return fmt.Sprintf(`CREATE EXTENSION IF NOT EXISTS "%s"`, name)
}

func (d *Database) validatePGExtensions() []error {
	if len(d.PGExtensions) == 0 {
		return nil
	}
	if d.Kind != "postgres" {
		return []error{fmt.Errorf("pg_extensions: only for postgres")}
	}
	var errs []error
	allowed := d.PGExtensionsAllowed()
	for i, e := range d.PGExtensions {
		switch {
		case slices.Contains(d.PGExtensions[:i], e):
			errs = append(errs, fmt.Errorf("pg_extensions: %q twice", e))
		case slices.Contains(allowed, e):
		case slices.Contains(Extensions["postgres"], e):
			errs = append(errs, fmt.Errorf("pg_extensions: %q needs its image: set extensions: [%s] first", e, e))
		default:
			errs = append(errs, fmt.Errorf("pg_extensions: %q is not available (available: %s)", e, strings.Join(allowed, ", ")))
		}
	}
	return errs
}
