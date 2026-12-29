package render

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// The admin allowlist (the edge variable's ADMIN_ALLOW, server/hardening.go)
// limits flotila's own route, never an app's, and leaves the paths that
// carry their own secret open.
func TestEdgeAdminAllow(t *testing.T) {
	cat := &edgeCatalog{}
	shop := pathApp(t, "front", app.Service{Name: "web", Domains: []string{"shop.example.com"}})
	edgeInsts(t, cat, shop, "10.0.0.1")
	cat.add("flotila", edgeInst{Address: "10.0.0.9", Port: 8080, Status: "passing", Tags: []string{"flotila", "flotila.domain=admin.example.com"}})
	open := "not path /hooks/* /ping/* /badge/* /status/* /oncall/ical/* /ack/* /api/scim/* /healthz"

	// Unset: no rule anywhere.
	if out := renderEdge(t, cat, map[string]string{}); strings.Contains(out, "@flotila_admin") {
		t.Fatalf("no allowlist, still a rule:\n%s", edgeSite(t, out, "admin.example.com"))
	}
	for _, v := range []string{"203.0.113.0/24 2001:db8::/32 198.51.100.7/32", "private_ranges"} {
		out := renderEdge(t, cat, map[string]string{"ADMIN_ALLOW": v})
		admin := edgeSite(t, out, "admin.example.com")
		for _, want := range []string{"not client_ip " + v, open, `respond @flotila_admin0 "forbidden" 403`} {
			if !strings.Contains(admin, want) {
				t.Errorf("%s: no %q in:\n%s", v, want, admin)
			}
		}
		// Before the proxy.
		if strings.Index(admin, "@flotila_admin0") > strings.Index(admin, "reverse_proxy") {
			t.Errorf("rule after the proxy:\n%s", admin)
		}
		if shop := edgeSite(t, out, "shop.example.com"); strings.Contains(shop, "flotila_admin") {
			t.Errorf("an app's site got the admin rule:\n%s", shop)
		}
	}
	// A hand-edited value that is not a list of addresses: closed to all
	// but the open paths (never injected into the Caddyfile).
	out := renderEdge(t, cat, map[string]string{"ADMIN_ALLOW": "10.0.0.0/8\n}\nevil.example.com {"})
	admin := edgeSite(t, out, "admin.example.com")
	if strings.Contains(out, "evil.example.com") || strings.Contains(admin, "not client_ip") || !strings.Contains(admin, open) {
		t.Fatalf("bad value:\n%s", admin)
	}
}

// An item of the edge's variable that only the Caddyfile reads is kept out
// of Caddy's environment: a change there restarts Caddy on every edge node
// (each app that fell asleep or woke did), a change here reloads it.
func TestEdgeEnvOnlySecrets(t *testing.T) {
	b, err := os.ReadFile("../../deploy/jobs/edge.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	m := regexp.MustCompile(`regexMatch "(\^\(ACME_EMAIL[^"]*)"`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("no list of items kept out of the environment")
	}
	out := regexp.MustCompile(m[1])
	env := map[string]bool{"CF_API_TOKEN": true, "CROWDSEC_API_KEY": true, // read as {env.…}
		"FLOTILA_PROBE_TOKEN": true, "FLOTILA_CONTROL_PLANE": true} // the probe group's own variable
	read := regexp.MustCompile(`\.([A-Z][A-Z_]+)\.Value`).FindAllStringSubmatch(src, -1)
	if len(read) < 10 {
		t.Fatalf("items read: %v", read)
	}
	for _, r := range read {
		if !env[r[1]] && !out.MatchString(r[1]) {
			t.Errorf("a change of %s restarts Caddy", r[1])
		}
	}
}
