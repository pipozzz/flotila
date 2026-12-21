package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
	"golang.org/x/crypto/bcrypt"
)

// edgeInsts registers an app's web services as the edge sees them: one
// passing instance each with the job's tags and meta.
func edgeInsts(t *testing.T, cat *edgeCatalog, a *app.App, addr string) {
	t.Helper()
	for i, tg := range AppJob(a).TaskGroups {
		for _, s := range tg.Services {
			if s.PortLabel == "" {
				continue
			}
			cat.add(s.Name, edgeInst{Address: addr, Port: 20000 + i, Status: "passing", Tags: s.Tags, ServiceMeta: s.Meta})
		}
	}
}

func pathApp(t *testing.T, name string, svcs ...app.Service) *app.App {
	t.Helper()
	for i := range svcs {
		svcs[i].Port, svcs[i].Count, svcs[i].CPU, svcs[i].MemoryMB = 8080, 1, 100, 64
	}
	a := &app.App{ID: app.MakeID("shop", "prod", name), Name: name, Project: "shop", Environment: "prod", Image: "acme/web:1", Services: svcs}
	a.Defaults()
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestEdgePathRouting(t *testing.T) {
	cat := &edgeCatalog{}
	// Two apps on one domain: the site (front, no path) and an API with
	// two services, one stripped; and a single-service app elsewhere.
	front := pathApp(t, "front", app.Service{Name: "web", Domains: []string{"shop.example.com"},
		ErrorPages: map[string]string{"502": "Front is down"}, RedirectFrom: []string{"www.shop.example.com"}, SignIn: &app.SignIn{}})
	api := pathApp(t, "api",
		app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api", StripPrefix: true,
			ErrorPages: map[string]string{"502": "API is down"}, AllowIPs: []string{"10.0.0.0/8"}},
		app.Service{Name: "v2", Domains: []string{"shop.example.com"}, Path: "/api/v2",
			Maintenance: &app.Maintenance{Enabled: true}})
	other := pathApp(t, "other", app.Service{Name: "web", Domains: []string{"other.example.com"}})
	edgeInsts(t, cat, api, "10.0.0.2") // registered before the front: order is the edge's call
	edgeInsts(t, cat, front, "10.0.0.1")
	edgeInsts(t, cat, other, "10.0.0.3")
	cat.add("flotila", edgeInst{Address: "10.0.0.9", Port: 8080, Status: "passing", Tags: []string{"flotila"}})
	// A canary of /api/v2 at 25 %.
	v2c := cat.svcs[api.ConsulName("v2")][0]
	v2c.Address, v2c.Tags = "10.0.0.5", append(v2c.Tags, "flotila.canary")
	v2c.ServiceMeta = map[string]string{"flotila_path": "/api/v2", "flotila_maint": "x", "flotila_weight": "25"}
	cat.svcs[api.ConsulName("v2")] = append(cat.svcs[api.ConsulName("v2")], v2c)
	out := renderEdge(t, cat, map[string]string{"STORAGE": "storage file_system /tmp/x"})

	site := edgeSite(t, out, "shop.example.com")
	if strings.Count(out, "\nshop.example.com {") != 1 {
		t.Fatalf("one site per domain:\n%s", out)
	}
	// Longest prefix first, the rest of the domain last.
	iv2 := strings.Index(site, "@flotila_p0 path /api/v2 /api/v2/*")
	iapi := strings.Index(site, "@flotila_p1 path /api /api/*")
	irest := strings.Index(site, "# shop--prod--front-web: the rest of the domain.\n  handle {")
	if iv2 < 0 || iapi < iv2 || irest < iapi {
		t.Fatalf("route order (%d %d %d):\n%s", iv2, iapi, irest, site)
	}
	// Per service: the maintenance of /api/v2, the allowlist and the strip of /api.
	v2 := site[iv2:iapi]
	if !strings.Contains(v2, "vars flotila_route r0") || !strings.Contains(v2, "respond @flotila_maint0 ") || strings.Contains(v2, "strip_prefix") {
		t.Errorf("v2 route:\n%s", v2)
	}
	apiRt := site[iapi:irest]
	for _, want := range []string{"vars flotila_route r1", "@flotila_denied1 not client_ip 10.0.0.0/8", "uri strip_prefix /api\n",
		"header_up X-Forwarded-Prefix /api", "reverse_proxy 10.0.0.2:20000 {"} {
		if !strings.Contains(apiRt, want) {
			t.Errorf("api route lacks %q:\n%s", want, apiRt)
		}
	}
	if strings.Contains(apiRt, "flotila_maint") {
		t.Errorf("maintenance leaked into /api:\n%s", apiRt)
	}
	rest := site[irest:]
	if !strings.Contains(v2, "@flotila_canary0 expression") || !strings.Contains(v2, "lb_policy weighted_round_robin 3 1") {
		t.Errorf("v2 canary:\n%s", v2)
	}
	if !strings.Contains(rest, "vars flotila_route r2") || strings.Contains(rest, "client_ip") || !strings.Contains(rest, "reverse_proxy 10.0.0.1:20000 {") ||
		!strings.Contains(rest, "@flotila_sso2 path /_flotila/auth/callback") || !strings.Contains(rest, "forward_auth 10.0.0.9:8080 {") {
		t.Errorf("front route:\n%s", rest)
	}
	// Error pages by the route that failed.
	errs, _, _ := strings.Cut(site[strings.Index(site, "handle_errors 502 {"):], "\n  }\n")
	if !strings.Contains(errs, "@flotila_e1 vars flotila_route r1") || !strings.Contains(errs, "API is down") ||
		!strings.Contains(errs, "@flotila_e2 vars flotila_route r2") || !strings.Contains(errs, "Front is down") || strings.Contains(errs, "flotila_e0") {
		t.Errorf("error pages:\n%s", errs)
	}
	if strings.Contains(site, "import flotila_unknown") {
		t.Errorf("a domain with a service for the rest has no fallback:\n%s", site)
	}
	// The redirect and the other app keep their own sites.
	if r := edgeSite(t, out, "www.shop.example.com"); !strings.Contains(r, "redir https://shop.example.com{uri} 308") {
		t.Errorf("redirect:\n%s", r)
	}
	if o := edgeSite(t, out, "other.example.com"); !strings.Contains(o, "# shop--prod--other-web: the rest of the domain.") || strings.Contains(o, "@flotila_p") {
		t.Errorf("other:\n%s", o)
	}
}

func TestEdgePathFallback(t *testing.T) {
	// Only a path on the domain: the rest is the unknown app page, or the
	// waking page while the domain's service without a path sleeps.
	api := pathApp(t, "api", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api"})
	cat := &edgeCatalog{}
	edgeInsts(t, cat, api, "10.0.0.2")
	cat.add("flotila", edgeInst{Address: "10.0.0.9", Port: 8080, Status: "passing", Tags: []string{"flotila"}})
	site := edgeSite(t, renderEdge(t, cat, map[string]string{"STORAGE": "storage file_system /tmp/x"}), "shop.example.com")
	if !strings.Contains(site, "  handle {\n    import flotila_unknown\n  }") || strings.Contains(site, "uri strip_prefix") {
		t.Fatalf("fallback:\n%s", site)
	}
	site = edgeSite(t, renderEdge(t, cat, map[string]string{"STORAGE": "storage file_system /tmp/x", "SLEEPING": "shop.example.com=shop--prod--front/web"}), "shop.example.com")
	if !strings.Contains(site, "  handle {\n    rewrite * /wake/_domain{path}\n    reverse_proxy 10.0.0.9:8080 {") {
		t.Fatalf("sleeping fallback:\n%s", site)
	}

	// The same domain and path twice: the first registered service.
	dup := pathApp(t, "dup", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/API"})
	edgeInsts(t, cat, dup, "10.0.0.7")
	site = edgeSite(t, renderEdge(t, cat, nil), "shop.example.com")
	if strings.Count(site, "handle @flotila_p") != 1 || strings.Contains(site, "10.0.0.7") {
		t.Fatalf("duplicate:\n%s", site)
	}
}

func TestEdgeSingleService(t *testing.T) {
	// One service per domain (no paths): one handle for the whole domain
	// with every rule, as before paths.
	hash, _ := bcrypt.GenerateFromPassword([]byte("password1"), bcrypt.MinCost)
	a := pathApp(t, "web", app.Service{Name: "web", Domains: []string{"a.example.com", "b.example.com"},
		BasicAuth:  []app.BasicAuth{{User: "ops", PasswordHash: string(hash)}},
		ErrorPages: map[string]string{"503": "Later"}, Headers: &app.Headers{Remove: []string{"Server"}}})
	cat := &edgeCatalog{}
	edgeInsts(t, cat, a, "10.0.0.1")
	out := renderEdge(t, cat, nil)
	for _, d := range []string{"a.example.com", "b.example.com"} {
		site := edgeSite(t, out, d)
		for _, want := range []string{"handle_errors 503 {\n    @flotila_e0 vars flotila_route r0", "  handle {\n    # In this order", "basic_auth {",
			"header {\n        defer\n        -Server\n      }", "reverse_proxy 10.0.0.1:20000 {"} {
			if !strings.Contains(site, want) {
				t.Errorf("%s lacks %q:\n%s", d, want, site)
			}
		}
	}
}

func TestPathValidate(t *testing.T) {
	ok := app.Service{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 64, Domains: []string{"a.example.com"}}
	for _, c := range []struct {
		svcs []app.Service
		want string
	}{
		{[]app.Service{{Path: "api"}}, "a prefix like /api"},
		{[]app.Service{{Path: "/api/"}}, "a prefix like /api"},
		{[]app.Service{{Path: "/a b"}}, "a prefix like /api"},
		{[]app.Service{{Path: "/{env.X}"}}, "a prefix like /api"},
		{[]app.Service{{Path: "/a/../b"}}, "no . or .."},
		{[]app.Service{{Path: "/" + strings.Repeat("a", 100)}}, "at most 100"},
		{[]app.Service{{Path: "/_flotila/x"}}, "edge's own"},
		{[]app.Service{{Path: "/api", SignIn: &app.SignIn{}}}, "sign_in works per domain"},
		{[]app.Service{{Path: "/api", SleepAfter: "30m"}}, "sleep_after works per domain"},
		{[]app.Service{{Path: "/api", RedirectFrom: []string{"b.example.com"}}}, "redirect_from"},
		{[]app.Service{{Path: "/api", Domains: []string{}}}, "path needs domains"},
		{[]app.Service{{Name: "a", Path: "/api"}, {Name: "b", Path: "/API"}}, "service a's already"},
		{[]app.Service{{Name: "a"}, {Name: "b"}}, "service a's already"},
		{[]app.Service{{Name: "a"}, {Name: "b", Path: "/x", Domains: []string{"b.example.com"}, RedirectFrom: nil}, {Name: "c", Domains: []string{"c.example.com"}, RedirectFrom: []string{"b.example.com"}}}, "is a domain of the app"},
	} {
		var svcs []app.Service
		for _, s := range c.svcs {
			sv := ok
			if s.Name != "" {
				sv.Name = s.Name
			}
			if s.Domains != nil {
				sv.Domains = s.Domains
			}
			sv.Path, sv.SignIn, sv.SleepAfter, sv.RedirectFrom = s.Path, s.SignIn, s.SleepAfter, s.RedirectFrom
			svcs = append(svcs, sv)
		}
		a := &app.App{ID: "shop--prod--x", Name: "x", Project: "shop", Environment: "prod", Image: "acme/x:1", Services: svcs}
		a.Defaults()
		err := a.Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: got %v, want %q", c.svcs, err, c.want)
		}
	}
	// "/" is no path; strip_prefix without a path is dropped.
	sv := ok
	sv.Path, sv.StripPrefix = " / ", true
	a := &app.App{ID: "shop--prod--x", Name: "x", Project: "shop", Environment: "prod", Image: "acme/x:1", Services: []app.Service{sv}}
	a.Defaults()
	if err := a.Validate(); err != nil || a.Services[0].Path != "" || a.Services[0].StripPrefix {
		t.Fatalf("root: %v %+v", err, a.Services[0])
	}
	if m := edgeMeta(&a.Services[0]); m != nil {
		t.Fatalf("meta %v", m)
	}
	a.Services[0].Path, a.Services[0].StripPrefix = "/api.v1", true
	if m := edgeMeta(&a.Services[0]); m["flotila_path"] != "/api.v1" || m["flotila_strip"] != "on" || len(m) != 2 {
		t.Fatalf("meta %v", m)
	}
}
