package server

import (
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestDumpMasked(t *testing.T) {
	yes, no := true, false
	plain := &app.Database{ID: "shop--prod--main", Kind: "postgres"}
	rules := &app.Database{ID: "shop--prod--main", Kind: "postgres", Masking: []app.MaskRule{{Table: "users", Column: "email", Rule: "email"}}}
	for _, c := range []struct {
		name   string
		db     *app.Database
		asked  *bool
		admin  bool
		masked bool
		code   int
	}{
		{"no rules, default", plain, nil, false, false, 0},
		{"no rules, asked masked", plain, &yes, true, false, 422},
		{"no rules, asked unmasked", plain, &no, false, false, 0},
		{"rules, default for a deployer", rules, nil, false, true, 0},
		{"rules, default for an admin", rules, nil, true, true, 0},
		{"rules, unmasked by a deployer", rules, &no, false, false, 403},
		{"rules, unmasked by an admin", rules, &no, true, false, 0},
		{"rules, masked asked", rules, &yes, false, true, 0},
	} {
		masked, code, err := dumpMasked(c.db, c.asked, c.admin)
		if masked != c.masked || code != c.code || (err != nil) != (c.code != 0) {
			t.Errorf("%s: masked %v code %d err %v", c.name, masked, code, err)
		}
	}
}

func TestDumpName(t *testing.T) {
	db := &app.Database{ID: "shop--prod--main"}
	d := &dumpRec{File: "dump.sql.gz", Created: time.Date(2026, 12, 20, 10, 5, 0, 0, time.UTC)}
	if n := dumpName(db, d); n != "shop-prod-main-20261220-1005.sql.gz" {
		t.Fatal(n)
	}
	d.Masked = true
	if n := dumpName(db, d); n != "shop-prod-main-masked-20261220-1005.sql.gz" {
		t.Fatal(n)
	}
}
