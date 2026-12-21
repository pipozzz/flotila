package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// Uploaded certificates: a site with one for its name, or for the wildcard
// of its parent, loads its file instead of ACME (and its DNS-01 zone).
func TestEdgeUploadedCertificates(t *testing.T) {
	cat := &edgeCatalog{}
	for _, d := range []string{"a.example.com", "b.example.com", "example.com", "c.d.example.com", "shop.example.org"} {
		a := pathApp(t, strings.ReplaceAll(d, ".", "-"), app.Service{Name: "web", Domains: []string{d}})
		edgeInsts(t, cat, a, "10.0.0.1")
	}
	vars := map[string]string{"STORAGE": "storage file_system /tmp/x", "WILDCARDS": "*.apps.example.org",
		"DNS_ZONES": "example.com=cloudflare {env.CF_API_TOKEN}\nexample.org=route53"}
	certs := map[string]string{"sites": "*.apps.example.org=3 *.example.com=1 a.example.com=0", "cert_0": "x", "meta_0": "{}"}
	out := renderEdgeCerts(t, cat, vars, certs)
	for d, want := range map[string]string{
		"a.example.com":      "tls /secrets/certs/0.pem /secrets/certs/0.pem", // its own beats the wildcard
		"b.example.com":      "tls /secrets/certs/1.pem /secrets/certs/1.pem",
		"*.apps.example.org": "tls /secrets/certs/3.pem /secrets/certs/3.pem",
		"example.com":        "dns cloudflare {env.CF_API_TOKEN}", // a wildcard does not cover its apex
		"c.d.example.com":    "dns cloudflare {env.CF_API_TOKEN}", // nor two labels below
		"shop.example.org":   "dns route53",
	} {
		site := "\n" + edgeSite(t, out, d)
		if !strings.Contains(site, "\n  "+want+"\n") && !strings.Contains(site, "\n    "+want+"\n") {
			t.Errorf("%s: want %q in:\n%s", d, want, site)
		}
		if strings.Contains(want, "/secrets/") && strings.Contains(site, "dns ") {
			t.Errorf("%s: ACME's DNS-01 with an uploaded certificate:\n%s", d, site)
		}
		if strings.Count(site, "tls ") != 1 {
			t.Errorf("%s: one tls directive:\n%s", d, site)
		}
	}
	// The same decisions as the control plane's (Edge page, alerts).
	sites := app.CertSites([]*app.Certificate{{ID: "a", Slot: 0, Domains: []string{"a.example.com"}},
		{ID: "w", Slot: 1, Domains: []string{"*.example.com"}}})
	for d, want := range map[string]string{"a.example.com": "a", "b.example.com": "w", "example.com": "", "c.d.example.com": ""} {
		got := ""
		if c := app.CertFor(sites, d); c != nil {
			got = c.ID
		}
		if got != want {
			t.Errorf("CertFor(%s) = %q, want %q", d, got, want)
		}
	}

	// Without the variable: ACME as before.
	out = renderEdgeCerts(t, cat, vars, nil)
	if strings.Contains(out, "/secrets/certs/") {
		t.Fatalf("uploaded certificates without any:\n%s", out)
	}
	if !strings.Contains(edgeSite(t, out, "a.example.com"), "dns cloudflare") {
		t.Fatalf("zone provider lost:\n%s", out)
	}
}
