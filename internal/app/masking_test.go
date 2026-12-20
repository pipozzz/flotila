package app

import (
	"strings"
	"testing"
)

func TestMaskRules(t *testing.T) {
	ok := []MaskRule{{Table: "users", Column: "email", Rule: "email"}, {Table: "public.users", Column: "name", Rule: "name"},
		{Table: "audit_log", Rule: "truncate"}, {Table: "users", Column: "note", Rule: "fixed:it's redacted"}}
	if errs := validMaskRules("postgres", ok); len(errs) != 0 {
		t.Fatal(errs)
	}
	for _, bad := range [][]MaskRule{
		{{Table: "users; drop", Column: "email", Rule: "email"}},
		{{Table: "users", Column: "e-mail", Rule: "email"}},
		{{Table: "users", Column: "email", Rule: "scramble"}},
		{{Table: "users", Column: "email", Rule: "truncate"}},
		{{Table: "users", Column: "email", Rule: "email"}, {Table: "users", Column: "email", Rule: "hash"}},
	} {
		if errs := validMaskRules("postgres", bad); len(errs) == 0 {
			t.Errorf("%v: valid", bad)
		}
	}
	if errs := validMaskRules("redis", ok); len(errs) == 0 {
		t.Error("redis masking valid")
	}
	for kind, want := range map[string][]string{
		"postgres": {`UPDATE "users" SET "email" = 'user+' || left(md5("email"::text), 10) || '@example.com' WHERE "email" IS NOT NULL`,
			`UPDATE "public"."users" SET "name" = 'Person ' || upper(left(md5("name"::text), 6)) WHERE "name" IS NOT NULL`,
			`TRUNCATE "audit_log" CASCADE`, `UPDATE "users" SET "note" = 'it''s redacted' WHERE "note" IS NOT NULL`},
		"mysql": {"UPDATE `users` SET `email` = CONCAT('user+', LEFT(MD5(`email`), 10), '@example.com') WHERE `email` IS NOT NULL",
			"UPDATE `public`.`users` SET `name` = CONCAT('Person ', UPPER(LEFT(MD5(`name`), 6))) WHERE `name` IS NOT NULL",
			"DELETE FROM `audit_log`", "UPDATE `users` SET `note` = 'it''s redacted' WHERE `note` IS NOT NULL"},
	} {
		for i, r := range ok {
			got, err := MaskSQL(kind, r)
			if err != nil || got != want[i] {
				t.Errorf("%s %v:\n got %s\nwant %s (%v)", kind, r, got, want[i], err)
			}
		}
	}
	if q, _ := MaskSQL("postgres", MaskRule{Table: "u", Column: "p", Rule: "phone"}); !strings.Contains(q, "% 10000000") {
		t.Errorf("phone: %s", q)
	}
}
