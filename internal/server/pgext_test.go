package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

func TestPGExtensions(t *testing.T) {
	on := true
	d := &app.Database{ID: "p--e--pg", Kind: "postgres", Version: "17", PGExtensions: []string{"pg_trgm", "citext"}, Insights: &on}
	if p := pgExtPending(d, &store.DBMaint{ExtApplied: []string{"citext"}}); len(p) != 1 || p[0] != "pg_trgm" {
		t.Fatal(p)
	}
	if p := pgExtPending(d, &store.DBMaint{ExtApplied: []string{"citext", "hstore", "pg_trgm"}}); len(p) != 0 {
		t.Fatal(p)
	}
	sql, err := pgExtSQL(d)
	if err != nil || strings.Join(sql, ";") != `CREATE EXTENSION IF NOT EXISTS "pg_trgm";CREATE EXTENSION IF NOT EXISTS "citext"` {
		t.Fatal(sql, err)
	}
	bad := *d
	bad.PGExtensions = []string{`x"; DROP TABLE t; --`}
	if _, err := pgExtSQL(&bad); err == nil {
		t.Fatal("a name off the allow list passed")
	}
	if q := pgExtQuery([]string{"citext", "uuid-ossp"}); !strings.Contains(q, `name IN ('citext', 'uuid-ossp')`) {
		t.Fatal(q)
	}
	rows := pgExtRows(d, []pgExtRow{
		{Name: "citext", DefaultVersion: "1.6", InstalledVersion: "1.6"},
		{Name: "hstore", DefaultVersion: "1.8", InstalledVersion: "1.8"},               // off the list: left
		{Name: "pg_stat_statements", DefaultVersion: "1.11", InstalledVersion: "1.11"}, // insights use it
		{Name: "plpgsql", DefaultVersion: "1.0", InstalledVersion: "1.0"},              // not allowed
		{Name: "unaccent", DefaultVersion: "1.1"},                                      // available, not installed
	})
	got := map[string]pgExtRow{}
	for _, r := range rows {
		got[r.Name] = r
	}
	if r := got["citext"]; !r.Wanted || r.Left || r.Droppable || !r.Available {
		t.Errorf("citext %+v", r)
	}
	if r := got["hstore"]; r.Wanted || !r.Left || !r.Droppable {
		t.Errorf("hstore %+v", r)
	}
	if r := got["pg_stat_statements"]; r.Left || r.Droppable {
		t.Errorf("pg_stat_statements %+v", r)
	}
	if r := got["plpgsql"]; r.Allowed || r.Droppable {
		t.Errorf("plpgsql %+v", r)
	}
	if r := got["unaccent"]; r.Left || r.Droppable || !r.Allowed {
		t.Errorf("unaccent %+v", r)
	}
	if r := got["pg_trgm"]; !r.Wanted || r.Available {
		t.Errorf("pg_trgm (missing from the image) %+v", r)
	}
	for name, ok := range map[string]bool{"hstore": true, "citext": false, "pg_stat_statements": false, "plpgsql": false, "vector": false} {
		if err := pgExtDropErr(d, name); (err == nil) != ok {
			t.Errorf("drop %s: %v", name, err)
		}
	}
}
