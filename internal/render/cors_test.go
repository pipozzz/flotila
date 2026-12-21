package render

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestCORSMeta(t *testing.T) {
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, CORS: &app.CORS{
		Origins: []string{"https://app.example.com", "https://*.example.org"}, Headers: []string{"Content-Type", "X-Api-Key"},
		Expose: []string{"X-Request-Id"}, Credentials: true, MaxAge: 3600}}
	want := map[string]string{
		"flotila_cors":             "3600",
		"flotila_cors_origins_0":   `https://app\.example\.com|https://[a-z0-9-]+\.example\.org`,
		"flotila_cors_methods":     "GET, HEAD, POST, PUT, PATCH, DELETE",
		"flotila_cors_headers":     "Content-Type, X-Api-Key",
		"flotila_cors_expose":      "X-Request-Id",
		"flotila_cors_credentials": "on",
	}
	if m := edgeMeta(&sv); !maps.Equal(m, want) {
		t.Fatalf("meta %v", m)
	}
	sv.CORS = &app.CORS{Origins: []string{"*"}, Methods: []string{"GET"}}
	want = map[string]string{"flotila_cors": "600", "flotila_cors_any": "on", "flotila_cors_methods": "GET"}
	if m := edgeMeta(&sv); !maps.Equal(m, want) {
		t.Fatalf("meta %v", m)
	}
}

// TestEdgeMetaBudget: a service with every edge rule at its limits stays
// within Consul's 64 meta keys and 512 bytes a value.
func TestEdgeMetaBudget(t *testing.T) {
	set := map[string]string{}
	for i := range app.MaxHeaders {
		set[fmt.Sprintf("X-H%d", i)] = "1"
	}
	var origins []string
	for i := range app.MaxCORSOrigins {
		origins = append(origins, fmt.Sprintf("https://*.%s%d.example.com", strings.Repeat("a", 20), i))
	}
	var users []app.BasicAuth
	for i := range app.MaxAuthUsers {
		users = append(users, app.BasicAuth{User: fmt.Sprintf("u%d", i), PasswordHash: strings.Repeat("h", 60)})
	}
	hs := make([]string, app.MaxCORSHeaders)
	for i := range hs {
		hs[i] = fmt.Sprintf("X-Header-%d", i)
	}
	// A path (flotila_path, flotila_strip) rules out sign_in and
	// sleep_after (flotila_sso, flotila_sleep), as basic auth does sign_in.
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, Path: "/api", StripPrefix: true,
		AllowIPs: []string{"10.0.0.0/8"}, BasicAuth: users,
		Maintenance: &app.Maintenance{Enabled: true, AllowIPs: []string{"10.0.0.1"}},
		ErrorPages:  map[string]string{"502": "x", "503": "x", "504": "x"},
		RateLimit:   &app.RateLimit{Requests: 10, Per: "1m", Paths: []string{"/a"}},
		WAF:         &app.WAF{Mode: "block", Exclude: []int{920350}},
		Headers:     &app.Headers{Set: set, Security: &app.SecurityHeaders{}},
		CORS:        &app.CORS{Origins: origins, Headers: hs, Expose: hs, Credentials: true},
		Limits:      &app.Limits{MaxBody: "10GiB", DialTimeout: "1m", ReadTimeout: "23h59m59s", WriteTimeout: "23h59m59s"}}
	// Redirects and rewrites filling their keys (validate refuses more).
	for i := range 60 {
		sv.Redirects = append(sv.Redirects, app.EdgeRedirect{From: fmt.Sprintf("/api/%s%d/*", strings.Repeat("o", 25), i), To: "/api/n/{path}", Code: 301})
	}
	for i := range 40 {
		sv.Rewrites = append(sv.Rewrites, app.EdgeRewrite{From: fmt.Sprintf("/api/%s%d/*", strings.Repeat("r", 25), i), To: "/api/s/{path}"})
	}
	rd, rw := sv.RouteRuleChunks()
	for len(rd)+len(rw) > 6 {
		sv.Redirects = sv.Redirects[:len(sv.Redirects)-1]
		rd, rw = sv.RouteRuleChunks()
	}
	if errs := (&app.App{Name: "shop", Image: "nginx", Services: []app.Service{sv}}).Validate(); errs != nil && strings.Contains(errs.Error(), "redirects and rewrites") {
		t.Fatal(errs)
	}
	m := edgeMeta(&sv)
	m["flotila_weight"] = "10"     // a staged deploy's
	m["external-source"] = "nomad" // Nomad's own
	if len(m) > 64 {
		t.Fatalf("%d meta keys: %v", len(m), slices.Sorted(maps.Keys(m)))
	}
	for k, v := range m {
		if len(v) > 512 {
			t.Errorf("%s: %d bytes", k, len(v))
		}
	}
	if m["flotila_cors_origins_1"] == "" {
		t.Fatalf("origins in one value: %v", m)
	}
}

// TestCORSTemplate renders the edge template's CORS block over the meta
// (edgetmpl_test.go).
func TestCORSTemplate(t *testing.T) {
	render := func(m map[string]string) string {
		cat := &edgeCatalog{}
		cat.add("web", edgeInst{Address: "10.0.0.1", Port: 80, Status: "passing", Tags: []string{"flotila", "flotila.domain=a.example.com"}, ServiceMeta: m})
		cat.add("api", edgeInst{Address: "10.0.0.2", Port: 80, Status: "passing", Tags: []string{"flotila", "flotila.domain=a.example.com"},
			ServiceMeta: map[string]string{"flotila_path": "/api"}})
		return edgeSite(t, renderEdge(t, cat, nil), "a.example.com")
	}
	sv := app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, CORS: &app.CORS{
		Origins: []string{"https://app.example.com", "https://*.example.org"}, Expose: []string{"X-Request-Id"}, Credentials: true}}
	m := edgeMeta(&sv)
	m["flotila_path"] = "/v1"
	site := render(m)
	// Inside the service's own handle (path routing): the /api service of
	// the same domain has none.
	_, web, ok := strings.Cut(site, "@flotila_p1 path /v1 /v1/*\n")
	if !ok {
		t.Fatalf("no /v1 handle:\n%s", site)
	}
	web, _, _ = strings.Cut(web, "      reverse_proxy")
	if api, _, _ := strings.Cut(site, "@flotila_p1 path"); strings.Contains(api, "cors") {
		t.Fatalf("cors outside its handle:\n%s", site)
	}
	re := "header_regexp Origin `^(?:https://app\\.example\\.com|https://[a-z0-9-]+\\.example\\.org)$`"
	for _, want := range []string{
		"@flotila_cors1 " + re + "\n",
		"@flotila_corsx1 not " + re + "\n",
		"header {\n        defer\n        +Vary Origin\n      }",
		"header @flotila_corsx1 {\n        defer\n        -Access-Control-Allow-Origin\n        -Access-Control-Allow-Credentials\n        -Access-Control-Expose-Headers\n      }",
		"header @flotila_cors1 {\n        defer\n        Access-Control-Allow-Origin \"{http.request.header.Origin}\"\n        Access-Control-Allow-Credentials \"true\"\n        Access-Control-Expose-Headers \"X-Request-Id\"\n      }",
		"@flotila_corsok1 {\n        method OPTIONS\n        header Access-Control-Request-Method *\n        " + re + "\n      }",
		"Access-Control-Allow-Methods \"GET, HEAD, POST, PUT, PATCH, DELETE\"\n        Access-Control-Allow-Headers \"{http.request.header.Access-Control-Request-Headers}\"\n        Access-Control-Max-Age \"600\"",
		"respond @flotila_corspf1 204\n",
	} {
		if !strings.Contains(web, want) {
			t.Errorf("missing %q in:\n%s", want, web)
		}
	}
	// The preflight is answered before maintenance, the allowlist and
	// sign-in (browsers send no credentials with it).
	m = edgeMeta(&app.Service{Name: "web", Port: 80, Domains: []string{"a.example.com"}, CORS: &app.CORS{Origins: []string{"*"}, Headers: []string{"Content-Type"}}})
	m["flotila_allow"], m["flotila_sso"] = "10.0.0.0/8", "on"
	site = render(m)
	for _, want := range []string{"@flotila_cors1 header Origin *\n", "@flotila_corsx1 not header Origin *\n", `Access-Control-Allow-Origin "*"`,
		"-Access-Control-Allow-Credentials\n        -Access-Control-Expose-Headers\n      }\n      @flotila_corspf1", `Access-Control-Allow-Headers "Content-Type"`} {
		if !strings.Contains(site, want) {
			t.Errorf("any: missing %q in:\n%s", want, site)
		}
	}
	if i, j := strings.Index(site, "respond @flotila_corspf1 204"), strings.Index(site, "@flotila_denied1"); i < 0 || j < i {
		t.Fatalf("preflight after the allowlist:\n%s", site)
	}
	if site := render(nil); strings.Contains(site, "Access-Control") || strings.Contains(site, "Vary") {
		t.Fatalf("without cors:\n%s", site)
	}
}
