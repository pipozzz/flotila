package server

import (
	"net/url"
	"strings"
	"testing"
	"time"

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

func TestLogWindow(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	q := func(s string) url.Values { v, _ := url.ParseQuery(s); return v }
	lq, asc, limit, err := logWindow("app:=x", q(""), now)
	if err != nil || asc || limit != 200 || lq != `app:=x _time:[2026-12-25T11:00:00Z, 2026-12-25T12:00:00Z) | sort by (_time desc) | limit 200 | fields `+logFields {
		t.Fatal(lq, asc, limit, err)
	}
	lq, asc, _, err = logWindow("*", q("range=15m&before=2026-12-25T10:00:00.5Z&limit=20"), now)
	if err != nil || asc || !strings.Contains(lq, "_time:[2026-12-25T09:45:00.5Z, 2026-12-25T10:00:00.5Z) | sort by (_time desc) | limit 20 ") {
		t.Fatal(lq, err)
	}
	// after: from the time on (inclusive), oldest first.
	lq, asc, _, err = logWindow("*", q("range=15m&after=2026-12-25T10:00:00.5Z&limit=21"), now)
	if err != nil || !asc || !strings.Contains(lq, "_time:[2026-12-25T10:00:00.5Z, 2026-12-25T10:15:00.5Z) | sort by (_time asc) | limit 21 ") {
		t.Fatal(lq, err)
	}
	for _, bad := range []string{"range=2h", "limit=0", "limit=1001", "before=x", "after=yesterday", "before=2026-12-25T10:00:00Z&after=2026-12-25T10:00:00Z"} {
		if _, _, _, err := logWindow("*", q(bad), now); err == nil {
			t.Fatal(bad)
		}
	}
}
