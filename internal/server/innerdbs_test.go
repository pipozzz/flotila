package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// An app with links to two databases of one MySQL add-on: the rights are
// taken once, then given in both; _ is no wildcard in the grant.
func TestLinkUsersSQLInner(t *testing.T) {
	links := []roleLink{{App: "a", User: "u_a_1", Role: "readonly"}, {App: "a", User: "u_a_1", Role: "owner", Database: "my_blog"}}
	sql, err := linkUsersSQL(&app.Database{Kind: "mysql", Name: "main"}, links, map[string]string{"u_a_1": "aa"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(sql, "\n")
	if strings.Count(all, "REVOKE ALL PRIVILEGES") != 1 || !strings.Contains(all, "GRANT SELECT, SHOW VIEW ON `main`.* TO 'u_a_1'") ||
		!strings.Contains(all, "GRANT ALL PRIVILEGES ON `my\\_blog`.* TO 'u_a_1'") {
		t.Fatal(all)
	}
}
