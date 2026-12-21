package app

import (
	"slices"
	"testing"
)

func TestPGExtensions(t *testing.T) {
	d := Database{ID: MakeID("shop", "prod", "pg"), Name: "pg", Project: "shop", Environment: "prod", Kind: "postgres", Version: "17",
		PGExtensions: []string{"pg_trgm", "uuid-ossp", "citext"}}
	d.Defaults()
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(d.PGExtensionsAllowed(), "vector") {
		t.Fatal("vector without its image")
	}
	d.Extensions = []string{"vector"}
	d.PGExtensions = append(d.PGExtensions, "vector")
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := PGExtensionSQL("uuid-ossp"); got != `CREATE EXTENSION IF NOT EXISTS "uuid-ossp"` {
		t.Fatal(got)
	}
	for _, bad := range []Database{
		{Kind: "postgres", Version: "17", PGExtensions: []string{"pg_cron"}},
		{Kind: "postgres", Version: "17", PGExtensions: []string{"postgis"}},
		{Kind: "postgres", Version: "17", PGExtensions: []string{"citext", "citext"}},
		{Kind: "postgres", Version: "17", PGExtensions: []string{`x"; DROP TABLE t; --`}},
		{Kind: "mysql", Version: "8", PGExtensions: []string{"citext"}},
	} {
		bad.ID, bad.Name, bad.Project, bad.Environment = d.ID, d.Name, d.Project, d.Environment
		bad.MemoryMB = 256
		if bad.Validate() == nil {
			t.Errorf("%+v passed", bad.PGExtensions)
		}
	}
}
