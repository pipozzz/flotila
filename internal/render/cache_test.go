package render

import (
	"regexp"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func cacheMeta(t *testing.T, a *app.App, svc string) map[string]string {
	t.Helper()
	for _, tg := range AppJob(a).TaskGroups {
		for _, s := range tg.Services {
			if s.Name == a.ConsulName(svc) {
				return s.Meta
			}
		}
	}
	t.Fatalf("no service %s", svc)
	return nil
}

// TestCacheMeta: the cache's meta carries the ttl and a version of the
// rendered job, which a deploy changes and scaling or rendering again
// does not.
func TestCacheMeta(t *testing.T) {
	a := pathApp(t, "web", app.Service{Name: "web", Domains: []string{"a.example.com"},
		Cache: &app.Cache{Enabled: true, TTL: "10m", Exclude: []string{"/api/*", "*.json"}}},
		app.Service{Name: "worker", Port: 0})
	m := cacheMeta(t, a, "web")
	if !regexp.MustCompile(`^10m [0-9a-f]{12}$`).MatchString(m["flotila_cache"]) || m["flotila_cache_exclude"] != "/api/* *.json" {
		t.Fatalf("meta %v", m)
	}
	if w := cacheMeta(t, a, "worker"); w["flotila_cache"] != "" {
		t.Errorf("worker meta %v", w)
	}
	v := m["flotila_cache"]
	if again := cacheMeta(t, a, "web")["flotila_cache"]; again != v {
		t.Errorf("rendered again: %s, was %s", again, v)
	}
	a.Services[0].Count = 5
	if scaled := cacheMeta(t, a, "web")["flotila_cache"]; scaled != v {
		t.Errorf("scaled: %s, was %s", scaled, v)
	}
	a.Image = "acme/web:2"
	if deployed := cacheMeta(t, a, "web")["flotila_cache"]; deployed == v {
		t.Errorf("a new image keeps the version %s", v)
	}
	a.Restarted = "2026-12-26T10:00:00Z"
	if re := cacheMeta(t, a, "web")["flotila_cache"]; re == v {
		t.Errorf("a redeploy keeps the version %s", v)
	}
	// Off: no meta (and no cache at all without the setting).
	a.Services[0].Cache.Enabled = false
	if m := cacheMeta(t, a, "web"); m["flotila_cache"] != "" || m["flotila_cache_exclude"] != "" {
		t.Errorf("off: %v", m)
	}
}

// TestCacheTemplate renders the whole edge template (edgetmpl_test.go): the
// cache is inside the cached service's path handle, after the access
// rules and before the proxy, with the global store only while a service
// has one; never during a canary or with bad meta.
func TestCacheTemplate(t *testing.T) {
	cat := &edgeCatalog{}
	front := pathApp(t, "front", app.Service{Name: "web", Domains: []string{"shop.example.com"}, AllowIPs: []string{"10.0.0.0/8"}})
	api := pathApp(t, "api", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api", StripPrefix: true,
		Cache: &app.Cache{Enabled: true, TTL: "2m", Exclude: []string{"/api/me"}}})
	edgeInsts(t, cat, api, "10.0.0.2")
	edgeInsts(t, cat, front, "10.0.0.1")
	out := renderEdge(t, cat, nil)
	if !strings.Contains(out, "  cache {\n    otter {\n      configuration {\n        size 1024\n        max_kib 131072\n") ||
		!strings.Contains(out, "max_cacheable_body_bytes 1048576") {
		t.Fatalf("global cache store:\n%s", out)
	}
	site := edgeSite(t, out, "shop.example.com")
	iapi, irest := strings.Index(site, "@flotila_p0 path /api /api/*"), strings.Index(site, "the rest of the domain.")
	if iapi < 0 || irest < iapi {
		t.Fatalf("routes:\n%s", site)
	}
	apiRt, rest := site[iapi:irest], site[irest:]
	v := strings.Fields(cacheMeta(t, api, "web")["flotila_cache"])[1]
	for _, want := range []string{
		"@flotila_cache0 {\n        method GET HEAD\n        not header Cookie *\n        not header Authorization *",
		"not path /api/me\n",
		"header @flotila_nocache0 >X-Flotila-Cache BYPASS",
		"cache @flotila_cache0 {\n        ttl 2m\n        key {\n          template {http.request.method}-{http.request.host}-{http.request.uri}-" + v + "\n          hide\n",
		"Souin-Cache-Control \"private, no-store\"",
		"header @flotila_cache0 -X-Flotila-Cache",
	} {
		if !strings.Contains(apiRt, want) {
			t.Errorf("no %q in:\n%s", want, apiRt)
		}
	}
	ic, is, ip := strings.Index(apiRt, "cache @flotila_cache0"), strings.Index(apiRt, "uri strip_prefix /api"), strings.Index(apiRt, "reverse_proxy 10.0.0.2")
	if ic < 0 || is < ic || ip < is {
		t.Errorf("cache before the prefix strip and the proxy (%d %d %d):\n%s", ic, is, ip, apiRt)
	}
	// The HIT/MISS headers wrap the cache; the strip of the app's own
	// header and the Set-Cookie mark are inside it.
	if ih, im := strings.Index(apiRt, "X-Flotila-Cache HIT"), strings.Index(apiRt, "Souin-Cache-Control \"private"); ih > ic || im < ic {
		t.Errorf("header order:\n%s", apiRt)
	}
	if strings.Contains(rest, "cache @") || strings.Contains(rest, "X-Flotila-Cache") {
		t.Errorf("front route:\n%s", rest)
	}

	t.Run("canary", func(t *testing.T) {
		cat := &edgeCatalog{}
		edgeInsts(t, cat, api, "10.0.0.2")
		c := cat.svcs[api.ConsulName("web")][0]
		c.Address, c.Tags = "10.0.0.5", append(c.Tags, "flotila.canary")
		cat.svcs[api.ConsulName("web")] = append(cat.svcs[api.ConsulName("web")], c)
		if site := edgeSite(t, renderEdge(t, cat, nil), "shop.example.com"); strings.Contains(site, "cache @") {
			t.Errorf("cache during a canary:\n%s", site)
		}
	})
	t.Run("no healthy instance", func(t *testing.T) {
		cat := &edgeCatalog{}
		edgeInsts(t, cat, api, "10.0.0.2")
		cat.svcs[api.ConsulName("web")][0].Status = "critical"
		if site := edgeSite(t, renderEdge(t, cat, nil), "shop.example.com"); strings.Contains(site, "cache @") {
			t.Errorf("cache without instances:\n%s", site)
		}
	})
	t.Run("bad meta", func(t *testing.T) {
		for _, bad := range [][2]string{{"flotila_cache", "2m }"}, {"flotila_cache_exclude", "/a {"}} {
			cat := &edgeCatalog{}
			edgeInsts(t, cat, api, "10.0.0.2")
			m := cat.svcs[api.ConsulName("web")][0].ServiceMeta
			m[bad[0]] = bad[1]
			out := renderEdge(t, cat, nil)
			if strings.Contains(edgeSite(t, out, "shop.example.com"), "cache @") {
				t.Errorf("%s=%q:\n%s", bad[0], bad[1], out)
			}
		}
	})
	t.Run("no cache anywhere", func(t *testing.T) {
		cat := &edgeCatalog{}
		edgeInsts(t, cat, front, "10.0.0.1")
		if out := renderEdge(t, cat, nil); strings.Contains(out, "otter") || strings.Contains(out, "cache @") {
			t.Errorf("cache without a service that has one:\n%s", out)
		}
	})
}
