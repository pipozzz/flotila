package render

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestRouteRulesMeta(t *testing.T) {
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"},
		Redirects: []app.EdgeRedirect{{From: "/old", To: "/new", Code: 301}, {From: "/blog/*", To: "https://blog.example.com/{path}", Code: 302}},
		Rewrites:  []app.EdgeRewrite{{From: "/v1/*", To: "/api/v1/{path}"}}}
	want := map[string]string{
		"flotila_redir_0": `0>301>(?i)^/old$>/new 1>302>(?i)^/blog/(.*)$>https://blog.example.com/{path}`,
		"flotila_rw_0":    `0>(?i)^/v1/(.*)$>/api/v1/{path}`,
	}
	if m := edgeMeta(&sv); !maps.Equal(m, want) {
		t.Fatalf("meta %v", m)
	}
}

// TestRouteRulesTemplate renders the edge template's redirects and
// rewrites over the meta (edgetmpl_test.go).
func TestRouteRulesTemplate(t *testing.T) {
	render := func(web, api map[string]string) string {
		cat := &edgeCatalog{}
		cat.add("web", edgeInst{Address: "10.0.0.1", Port: 80, Status: "passing", Tags: []string{"flotila", "flotila.domain=a.example.com"}, ServiceMeta: web})
		cat.add("api", edgeInst{Address: "10.0.0.2", Port: 80, Status: "passing", Tags: []string{"flotila", "flotila.domain=a.example.com"}, ServiceMeta: api})
		return edgeSite(t, renderEdge(t, cat, nil), "a.example.com")
	}
	web := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"},
		Redirects: []app.EdgeRedirect{{From: "/old", To: "/new", Code: 301}, {From: "/blog/*", To: "https://blog.example.com/{path}", Code: 302}},
		Rewrites:  []app.EdgeRewrite{{From: "/v1/*", To: "/v2/{path}"}, {From: "/v2/legacy", To: "/v2/current"}}}
	api := app.Service{Name: "api", Port: 80, Domains: []string{"a.example.com"}, Path: "/api", StripPrefix: true,
		Redirects: []app.EdgeRedirect{{From: "/api/old/*", To: "/api/new/{path}", Code: 308}},
		Rewrites:  []app.EdgeRewrite{{From: "/api/x", To: "/api/y"}}}
	m := edgeMeta(&web)
	m["flotila_allow"] = "10.0.0.0/8"
	site := render(m, edgeMeta(&api))
	// Routes sort the longest path first: the api service is r0.
	apiH, webH, ok := strings.Cut(site, "# web: the rest of the domain.")
	if !ok || !strings.Contains(apiH, "@flotila_p0 path /api /api/*") {
		t.Fatalf("handles:\n%s", site)
	}
	for _, want := range []string{
		"@flotila_rd1_0 path_regexp rd1_0 `(?i)^/old$`\n      redir @flotila_rd1_0 \"/new\" 301\n",
		"@flotila_rd1_1 path_regexp rd1_1 `(?i)^/blog/(.*)$`\n      redir @flotila_rd1_1 \"https://blog.example.com/{re.rd1_1.1}\" 302\n",
		"@flotila_rw1_0 path_regexp rw1_0 `(?i)^/v1/(.*)$`\n      rewrite @flotila_rw1_0 \"/v2/{re.rw1_0.1}\"\n",
		"@flotila_rw1_1 path_regexp rw1_1 `(?i)^/v2/legacy$`\n      rewrite @flotila_rw1_1 \"/v2/current\"\n",
	} {
		if !strings.Contains(webH, want) {
			t.Errorf("web: missing %q in:\n%s", want, webH)
		}
	}
	for _, want := range []string{
		"@flotila_rd0_0 path_regexp rd0_0 `(?i)^/api/old/(.*)$`\n      redir @flotila_rd0_0 \"/api/new/{re.rd0_0.1}\" 308\n",
		"@flotila_rw0_0 path_regexp rw0_0 `(?i)^/api/x$`\n      rewrite @flotila_rw0_0 \"/api/y\"\n",
	} {
		if !strings.Contains(apiH, want) {
			t.Errorf("api: missing %q in:\n%s", want, apiH)
		}
	}
	if strings.Contains(apiH, "rd1_") || strings.Contains(webH, "rd0_") {
		t.Fatalf("rules outside their handle:\n%s", site)
	}
	// In order: access rules, redirects, rewrites, strip_prefix, the proxy.
	order := func(h string, marks ...string) {
		t.Helper()
		last := -1
		for _, mk := range marks {
			i := strings.Index(h, mk)
			if i < 0 || i < last {
				t.Fatalf("%q out of order in:\n%s", mk, h)
			}
			last = i
		}
	}
	order(webH, "@flotila_denied1", "redir @flotila_rd1_0", "redir @flotila_rd1_1", "rewrite @flotila_rw1_0", "rewrite @flotila_rw1_1", "reverse_proxy")
	order(apiH, "redir @flotila_rd0_0", "rewrite @flotila_rw0_0", "uri strip_prefix /api", "reverse_proxy")
	if site := render(nil, map[string]string{"flotila_path": "/api"}); strings.Contains(site, "redir ") || strings.Contains(site, "rewrite @") || strings.Contains(site, "path_regexp") {
		t.Fatalf("without rules:\n%s", site)
	}
}

// TestRouteRulesMany: a hundred rules pack into the keys the budget allows.
func TestRouteRulesMany(t *testing.T) {
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}}
	for i := range 60 {
		sv.Redirects = append(sv.Redirects, app.EdgeRedirect{From: fmt.Sprintf("/o%d", i), To: fmt.Sprintf("/n%d", i)})
	}
	for i := range 40 {
		sv.Rewrites = append(sv.Rewrites, app.EdgeRewrite{From: fmt.Sprintf("/r%d/*", i), To: fmt.Sprintf("/s%d/{path}", i)})
	}
	a := &app.App{Name: "shop", Image: "nginx", Services: []app.Service{sv}}
	a.Normalize()
	a.Defaults()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	m := edgeMeta(&a.Services[0])
	cat := &edgeCatalog{}
	cat.add("web", edgeInst{Address: "10.0.0.1", Port: 80, Status: "passing", Tags: []string{"flotila", "flotila.domain=a.example.com"}, ServiceMeta: m})
	site := edgeSite(t, renderEdge(t, cat, nil), "a.example.com")
	if n := strings.Count(site, "redir @"); n != 60 {
		t.Fatalf("%d redirects", n)
	}
	if n := strings.Count(site, "rewrite @"); n != 40 {
		t.Fatalf("%d rewrites", n)
	}
	if !strings.Contains(site, `redir @flotila_rd0_59 "/n59" 301`) || !strings.Contains(site, `rewrite @flotila_rw0_39 "/s39/{re.rw0_39.1}"`) {
		t.Fatalf("last rules:\n%s", site)
	}
}
