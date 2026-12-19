package server

import (
	"net/url"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/auth"
)

func TestLogFilter(t *testing.T) {
	admin := identity{Name: "a", Role: auth.Admin, base: auth.Admin, baseAll: true}
	shopOnly := identity{Name: "v", Role: auth.Viewer, Projects: []string{"shop", "blog"}, base: auth.Viewer, baseIn: []string{"shop", "blog"}}
	for _, c := range []struct {
		id   identity
		q    string
		want string // "" = an error
	}{
		{admin, "", `namespace:="default"`},
		{admin, "scope=all", `!namespace:="flotila-recordings"`},
		{admin, "scope=platform&q=panic", `namespace:="flotila-system" i("panic")`},
		{shopOnly, "scope=platform", ""},
		{shopOnly, "", `namespace:="default" project:in("shop","blog")`},
		{shopOnly, "project=other", ""},
		{shopOnly, "project=shop&environment=prod&app=web&service=worker&level=warn",
			`namespace:="default" project:="shop" environment:="prod" app:="web" group:="worker" level:in("warn","error")`},
		{admin, `q=say "hi" \ there`, `namespace:="default" i("say \"hi\" \\ there")`},
		{admin, "app=Web", ""},
		{admin, "level=trace", ""},
		{admin, "scope=nodes", ""},
	} {
		q, _ := url.ParseQuery(c.q)
		got, err := logFilter(c.id, q)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s %q: no error, got %s", c.id.Name, c.q, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s %q: %s %v, want %s", c.id.Name, c.q, got, err, c.want)
		}
	}
	if q := logQuote("a\nb"); strings.Contains(q, "\n") {
		t.Errorf("control character kept: %q", q)
	}
}
