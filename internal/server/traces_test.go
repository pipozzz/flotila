package server

import (
	"net/url"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/auth"
)

func TestTraceFilter(t *testing.T) {
	admin := identity{Name: "a", Role: auth.Admin, base: auth.Admin, baseAll: true}
	shopOnly := identity{Name: "v", Role: auth.Viewer, Projects: []string{"shop", "blog"}, base: auth.Viewer, baseIn: []string{"shop", "blog"}}
	q := func(s string) url.Values { v, _ := url.ParseQuery(s); return v }

	f, err := traceFilter(admin, q("project=shop&app=api&service=web&name=GET%20/x&errors=true&min_ms=250"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"resource_attr:flotila.project":="shop"`, `"resource_attr:flotila.app":="api"`, `"resource_attr:flotila.service":="web"`,
		`name:i("GET /x")`, `status_code:=2`, `duration:>=250000000`} {
		if !strings.Contains(f, want) {
			t.Errorf("%s: no %s", f, want)
		}
	}
	if f, _ := traceFilter(admin, q("")); f != `trace_id:* -"resource_attr:flotila.component":="control-plane"` {
		t.Errorf("admin, no filters: %s", f)
	}
	// A limited user: always their projects, never another one.
	f, _ = traceFilter(shopOnly, q(""))
	if !strings.Contains(f, `"resource_attr:flotila.project":in("shop","blog")`) {
		t.Errorf("limited: %s", f)
	}
	if _, err := traceFilter(shopOnly, q("project=other")); err == nil {
		t.Error("limited user read another project")
	}
	for _, bad := range []string{"app=Bad%20Name", "errors=yes", "min_ms=-1", "min_ms=x", "name=" + strings.Repeat("x", 201)} {
		if _, err := traceFilter(admin, q(bad)); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
	// Quotes cannot leave the string.
	f, _ = traceFilter(admin, q(`name=a")%20OR%20("`))
	if !strings.Contains(f, `name:i("a\") OR (\"")`) {
		t.Errorf("quoting: %s", f)
	}
	if _, err := logFilter(admin, q("trace=zz")); err == nil {
		t.Error("log filter took a bad trace ID")
	}
	if f, _ := logFilter(admin, q("trace=5F54AF274044CEC6B78FDC7D5A4DD367")); !strings.Contains(f, `trace_id:="5f54af274044cec6b78fdc7d5a4dd367"`) {
		t.Errorf("log trace filter: %s", f)
	}
}
