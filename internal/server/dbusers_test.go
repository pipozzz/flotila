package server

import (
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func TestLinkUsersSQL(t *testing.T) {
	links := []roleLink{{App: "p--e--api", User: "u_api_1", Role: "owner"}, {App: "p--e--report", User: "u_report_2", Role: "readonly"}}
	pw := map[string]string{"u_api_1": "aa", "u_report_2": "bb"}
	sql, err := linkUsersSQL(&app.Database{Kind: "postgres", Name: "main"}, links, pw, []string{"u_old_3"})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(sql, "\n")
	for _, want := range []string{"CREATE ROLE u_api_1 LOGIN PASSWORD 'aa'", "GRANT CREATE ON SCHEMA public TO u_api_1",
		"GRANT SELECT ON ALL TABLES IN SCHEMA public TO u_report_2", "FOR ROLE u_api_1 IN SCHEMA public GRANT SELECT ON TABLES TO u_report_2",
		"REASSIGN OWNED BY u_report_2 TO " + app.DBUser, "DROP ROLE IF EXISTS u_old_3"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(all, "REVOKE ALL ON ALL TABLES IN SCHEMA public FROM u_api_1") {
		t.Error("the owner's own rights revoked")
	}
	// Roles exist before the grants that name them.
	if strings.Index(all, "CREATE ROLE u_report_2") > strings.Index(all, "FOR ROLE u_api_1") {
		t.Error("grants before roles")
	}
	sql, err = linkUsersSQL(&app.Database{Kind: "mysql", Name: "main"}, links[1:], pw, nil)
	if err != nil || !strings.Contains(strings.Join(sql, "\n"), "GRANT SELECT, SHOW VIEW ON `main`.* TO 'u_report_2'@'%'") {
		t.Fatalf("mysql: %v %v", sql, err)
	}
	if _, err := linkUsersSQL(&app.Database{Kind: "postgres"}, links, map[string]string{}, nil); err == nil {
		t.Fatal("no password accepted")
	}
}

func TestManualUsers(t *testing.T) {
	items := map[string]string{
		"u_api_abc123":                "aa",
		"bi":                          "bb",
		app.ManualDBUserKey("bi"):     `{"role":"readonly","schema":"reporting","by":"ana","created":"2026-12-01T10:00:00Z"}`,
		app.ManualDBUserKey("gone"):   `{"role":"readonly"}`, // no password: ignored
		app.ManualDBUserKey("broken"): `{`,
		"broken":                      "cc",
	}
	got := manualUsers(items)
	if len(got) != 1 || got[0].User != "bi" || !got[0].Manual || got[0].Schema != "reporting" || got[0].By != "ana" || got[0].Created == nil || got[0].Rotated != nil {
		t.Fatalf("manual users: %+v", got)
	}
	setManualRotated(items, "bi", got[0].Created.Add(time.Hour))
	if got = manualUsers(items); got[0].Rotated == nil || got[0].Schema != "reporting" {
		t.Fatalf("rotated: %+v", got)
	}
	// A schema user: its schema made and granted, not public.
	sql, err := linkUsersSQL(&app.Database{Kind: "postgres", Name: "main"}, got, items, nil)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(sql, "\n")
	for _, want := range []string{"CREATE ROLE bi LOGIN PASSWORD 'bb'", "CREATE SCHEMA IF NOT EXISTS reporting AUTHORIZATION " + app.DBUser,
		"GRANT USAGE ON SCHEMA reporting TO bi", "GRANT SELECT ON ALL TABLES IN SCHEMA reporting TO bi",
		"FOR ROLE " + app.DBUser + " IN SCHEMA reporting GRANT SELECT ON TABLES TO bi"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(all, "SCHEMA public TO bi") {
		t.Error("a schema user got public")
	}
}
