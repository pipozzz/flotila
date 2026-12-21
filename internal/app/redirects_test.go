package app

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestRouteRules(t *testing.T) {
	web := func(rd []EdgeRedirect, rw []EdgeRewrite) Service {
		return Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Redirects: rd, Rewrites: rw}
	}
	ok := web([]EdgeRedirect{{From: " /old ", To: "/new"}, {From: "/blog/*", To: "https://blog.example.com/{path}", Code: 302},
		{From: "/docs*", To: "/manual{path}?from=docs#top", Code: 308}},
		[]EdgeRewrite{{From: "/v1/*", To: "/api/v1/{path}"}, {From: "/health", To: "/_internal/health"}})
	ok.normalizeEdge()
	if errs := ok.validateRouteRules(""); len(errs) > 0 {
		t.Fatal(errs)
	}
	if ok.Redirects[0].From != "/old" || ok.Redirects[0].Code != 301 {
		t.Fatalf("normalized %+v", ok.Redirects[0])
	}
	rd, rw := ok.RouteRuleChunks()
	if len(rd) != 1 || rd[0] != `0>301>(?i)^/old$>/new 1>302>(?i)^/blog/(.*)$>https://blog.example.com/{path} 2>308>(?i)^/docs(.*)$>/manual{path}?from=docs#top` {
		t.Fatalf("redirect chunks %q", rd)
	}
	if len(rw) != 1 || rw[0] != `0>(?i)^/v1/(.*)$>/api/v1/{path} 1>(?i)^/health$>/_internal/health` {
		t.Fatalf("rewrite chunks %q", rw)
	}
	// The patterns match like the edge does: the path or the prefix's rest.
	for from, cases := range map[string]map[string]string{
		"/blog/*":   {"/blog/a/b": "a/b", "/BLOG/x": "x", "/blog/": "", "/blog": "-", "/blogx": "-", "/x/blog/a": "-"},
		"/a.b(1)+$": {"/a.b(1)+$": "", "/aXb(1)+$": "-", "/a.b(1)": "-"},
	} {
		re := regexp.MustCompile(RulePattern(from))
		for p, want := range cases {
			m := re.FindStringSubmatch(p)
			got := "-"
			if m != nil {
				got = ""
				if len(m) > 1 {
					got = m[1]
				}
			}
			if got != want {
				t.Errorf("%s on %s: %q, want %q", from, p, got, want)
			}
		}
	}

	// Path routing: rules under the service's prefix only.
	api := web([]EdgeRedirect{{From: "/api/old", To: "/api/new"}, {From: "/api*", To: "/x"}}, []EdgeRewrite{{From: "/API/v1/*", To: "/v2/{path}"}})
	api.Path = "/api"
	api.normalizeEdge()
	if errs := api.validateRouteRules(""); len(errs) > 0 {
		t.Fatal(errs)
	}

	var many []EdgeRedirect
	for i := range MaxRouteRules + 1 {
		many = append(many, EdgeRedirect{From: fmt.Sprintf("/p%d", i), To: "/n", Code: 301})
	}
	var long []EdgeRedirect
	for i := range 20 {
		long = append(long, EdgeRedirect{From: fmt.Sprintf("/%s%d", strings.Repeat("a", 100), i), To: "/" + strings.Repeat("b", 100), Code: 301})
	}
	rd1 := func(from, to string) []EdgeRedirect { return []EdgeRedirect{{From: from, To: to, Code: 301}} }
	rw1 := func(from, to string) []EdgeRewrite { return []EdgeRewrite{{From: from, To: to}} }
	pathed := web(rd1("/other", "/x"), nil)
	pathed.Path = "/api"
	pathed2 := web(rd1("/apix", "/x"), nil)
	pathed2.Path = "/api"
	for name, sv := range map[string]Service{
		"no domain":       {Name: "w", Port: 80, Redirects: rd1("/a", "/b")},
		"tcp":             {Name: "w", Port: 22, TCPPort: 10022, Domains: []string{"a.example.com"}, Rewrites: rw1("/a", "/b")},
		"too many":        web(many, nil),
		"too long":        web(long, nil),
		"relative from":   web(rd1("old", "/new"), nil),
		"space":           web(rd1("/a b", "/new"), nil),
		"brace from":      web(rd1("/{path}", "/new"), nil),
		"star inside":     web(rd1("/a/*/b", "/new"), nil),
		"percent from":    web(rd1("/a%20b", "/new"), nil),
		"quote to":        web(rd1("/a", `/b"`), nil),
		"backslash to":    web(rd1("/a", `/b\`), nil),
		"placeholder":     web(rd1("/a/*", "/b/{env.SECRET}"), nil),
		"two paths":       web(rd1("/a/*", "/{path}/{path}"), nil),
		"path no star":    web(rd1("/a", "/b/{path}"), nil),
		"newline":         web(rd1("/a", "/b\nrespond 200"), nil),
		"backtick":        web(rd1("/a`", "/b"), nil),
		"separator":       web(rd1("/a", "/b>c"), nil),
		"js url":          web(rd1("/a", "javascript:alert(1)"), nil),
		"empty to":        web(rd1("/a", ""), nil),
		"to itself":       web(rd1("/a", "/A"), nil),
		"bad code":        web([]EdgeRedirect{{From: "/a", To: "/b", Code: 200}}, nil),
		"twice":           web([]EdgeRedirect{{From: "/a", To: "/b", Code: 301}, {From: "/A", To: "/c", Code: 301}}, nil),
		"flotila":         web(rd1("/_flotila/auth/check", "/b"), nil),
		"rewrite url":     web(nil, rw1("/a", "https://b.example.com/")),
		"rewrite query":   web(nil, rw1("/a", "/b?x=1")),
		"rewrite star":    web(nil, rw1("/a", "/b*")),
		"rewrite twice":   web(nil, []EdgeRewrite{{From: "/a", To: "/b"}, {From: "/a", To: "/c"}}),
		"outside path":    pathed,
		"segment of path": pathed2,
	} {
		sv.normalizeEdge()
		if errs := sv.validateRouteRules(""); len(errs) == 0 {
			t.Errorf("%s: no error", name)
		}
	}
	if sv := web(nil, nil); sv.validateRouteRules("") != nil {
		t.Fatal("no rules")
	}
}
