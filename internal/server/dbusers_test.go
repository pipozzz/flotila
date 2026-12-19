package server

import (
	"strings"
	"testing"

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
		"REASSIGN OWNED BY u_report_2 TO " + app.DBUser, "DROP ROLE u_old_3"} {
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
