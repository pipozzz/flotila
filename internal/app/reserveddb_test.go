package app

import "testing"

func TestReservedDBName(t *testing.T) {
	for _, c := range []struct {
		kind, name string
		bad        bool
	}{
		{"postgres", "postgres", true},
		{"postgres", "template0", true},
		{"postgres", "template1", true},
		{"postgres", "mysql", false},
		{"postgres", "shop", false},
		{"mysql", "mysql", true},
		{"mysql", "sys", true},
		{"mysql", "information-schema", false}, // dashes stay dashes in MySQL
		{"mysql", "postgres", false},
		{"mariadb", "mysql", true},
		{"mariadb", "sys", true},
		{"mongodb", "admin", true},
		{"mongodb", "config", true},
		{"mongodb", "local", true},
		{"mongodb", "shop", false},
		{"clickhouse", "system", true},
		{"clickhouse", "information-schema", true}, // EngineDB: information_schema
		{"clickhouse", "default", false},
		{"clickhouse", "events", false},
		{"redis", "admin", false},
		{"s3", "system", false},
		{"libsql", "postgres", false},
	} {
		err := ReservedDBName(c.kind, c.name)
		if (err != nil) != c.bad {
			t.Errorf("%s %q: err = %v, want reserved %v", c.kind, c.name, err, c.bad)
		}
	}
	// Validate (which runs on every save) does not refuse them: existing
	// records keep working.
	d := Database{ID: "p--prod--mysql", Project: "p", Environment: "prod", Name: "mysql", Kind: "mysql"}
	d.Defaults()
	if err := d.Validate(); err != nil {
		t.Errorf("Validate of an existing reserved name: %v", err)
	}
}
