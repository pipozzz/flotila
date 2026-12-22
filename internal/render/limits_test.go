package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestLimitsMeta(t *testing.T) {
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Limits: &app.Limits{MaxBody: "10MB", ReadTimeout: "2m"}}
	if m := edgeMeta(&sv); len(m) != 1 || m["flotila_limits"] != "10MB - 2m - "+app.LargerThan(10_000_000) {
		t.Fatalf("meta %v", m)
	}
	sv.Limits = &app.Limits{DialTimeout: "3s"}
	if m := edgeMeta(&sv); m["flotila_limits"] != "- 3s - - -" {
		t.Fatalf("meta %v", m)
	}
}

// TestLimitsTemplate renders the edge template (edgetmpl_test.go) for a
// domain shared by two apps: limits apply inside the limited service's
// path handle only, to its proxy and its canary's, never to the
// control plane's proxies or the other service.
func TestLimitsTemplate(t *testing.T) {
	cat := &edgeCatalog{}
	front := pathApp(t, "front", app.Service{Name: "web", Domains: []string{"shop.example.com"}, SignIn: &app.SignIn{}})
	api := pathApp(t, "api", app.Service{Name: "web", Domains: []string{"shop.example.com"}, Path: "/api", StripPrefix: true,
		WAF: &app.WAF{Mode: "block"}, Limits: &app.Limits{MaxBody: "10MiB", DialTimeout: "3s", ReadTimeout: "5m", WriteTimeout: "30s"}})
	edgeInsts(t, cat, api, "10.0.0.2")
	edgeInsts(t, cat, front, "10.0.0.1")
	cat.add("flotila", edgeInst{Address: "10.0.0.9", Port: 8080, Status: "passing", Tags: []string{"flotila"}})
	// A canary of /api at 10 %.
	c := cat.svcs[api.ConsulName("web")][0]
	c.Address, c.Tags = "10.0.0.5", append(c.Tags, "flotila.canary")
	cat.svcs[api.ConsulName("web")] = append(cat.svcs[api.ConsulName("web")], c)
	site := edgeSite(t, renderEdge(t, cat, nil), "shop.example.com")
	iapi, irest := strings.Index(site, "@flotila_p0 path /api /api/*"), strings.Index(site, "the rest of the domain.")
	if iapi < 0 || irest < iapi {
		t.Fatalf("routes:\n%s", site)
	}
	apiRt, rest := site[iapi:irest], site[irest:]
	transport := "transport http {\n          dial_timeout 3s\n          read_timeout 5m\n          write_timeout 30s\n        }"
	if n := strings.Count(apiRt, transport); n != 2 {
		t.Errorf("%d proxies with the timeouts (the version and the canary):\n%s", n, apiRt)
	}
	body := "@flotila_big0 header_regexp Content-Length `" + app.LargerThan(10<<20) + "`\n" +
		"      respond @flotila_big0 \"request body too large\" 413\n" +
		"      request_body {\n        max_size 10MiB\n      }\n"
	ib, iw, ic := strings.Index(apiRt, body), strings.Index(apiRt, "coraza_waf"), strings.Index(apiRt, "@flotila_canary0")
	if ib < 0 || iw < ib || ic < iw {
		t.Errorf("body limit before the WAF and the proxies (%d %d %d):\n%s", ib, iw, ic, apiRt)
	}
	if strings.Contains(rest, "request_body") || strings.Contains(rest, "read_timeout") || strings.Contains(rest, "dial_timeout 3s") ||
		!strings.Contains(rest, "reverse_proxy 10.0.0.1:20000 {") {
		t.Errorf("front route:\n%s", rest)
	}
	// The control plane's proxies (sign-in) keep their own dial timeout.
	if !strings.Contains(rest, "forward_auth 10.0.0.9:8080 {") || strings.Count(rest, "dial_timeout 1s") != 3 {
		t.Errorf("sign-in proxies:\n%s", rest)
	}
	// Bad meta (not from the control plane) changes nothing.
	t.Run("bad meta", func(t *testing.T) {
		m := cat.svcs[api.ConsulName("web")][0].ServiceMeta
		m["flotila_limits"] = "1MB }"
		site := edgeSite(t, renderEdge(t, cat, nil), "shop.example.com")
		if strings.Contains(site, "request_body") || strings.Contains(site, "read_timeout") {
			t.Errorf("bad meta:\n%s", site)
		}
	})
}
