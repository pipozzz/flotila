package render

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/app"
)

func testClientCA(t *testing.T, cn string) string {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// Client certificates: the site's tls block asks for and verifies them
// against the CAs of the variable; the app gets the verified
// certificate's facts and never a client's own X-Client-Cert-* headers.
func TestEdgeClientAuth(t *testing.T) {
	caA := &app.ClientAuth{CA: testClientCA(t, "Clients Root")}
	caB := &app.ClientAuth{Mode: "verify_if_given", CA: testClientCA(t, "Partners CA")}
	cat := &edgeCatalog{}
	// a: two apps of a project share the domain, both require caA.
	front := pathApp(t, "front", app.Service{Name: "web", Domains: []string{"a.example.com"}, ClientAuth: caA})
	api := pathApp(t, "api", app.Service{Name: "web", Domains: []string{"a.example.com"}, Path: "/api", ClientAuth: caA})
	// b: verify_if_given with an uploaded certificate; c: DNS-01 zone; d:
	// none; e: names a set the edge lacks; f: its two apps disagree.
	b := pathApp(t, "b", app.Service{Name: "web", Domains: []string{"b.example.com"}, ClientAuth: caB})
	c := pathApp(t, "c", app.Service{Name: "web", Domains: []string{"c.example.org"}, ClientAuth: caA})
	d := pathApp(t, "d", app.Service{Name: "web", Domains: []string{"d.example.com"}})
	e := pathApp(t, "e", app.Service{Name: "web", Domains: []string{"e.example.com"}, ClientAuth: &app.ClientAuth{CA: testClientCA(t, "Gone")}})
	f1 := pathApp(t, "f1", app.Service{Name: "web", Domains: []string{"f.example.com"}, ClientAuth: caA})
	f2 := pathApp(t, "f2", app.Service{Name: "web", Domains: []string{"f.example.com"}, Path: "/x"})
	for i, a := range []*app.App{front, api, b, c, d, e, f1, f2} {
		edgeInsts(t, cat, a, "10.0.0."+string(rune('1'+i)))
	}
	vars := map[string]string{"STORAGE": "storage file_system /tmp/x", "DNS_ZONES": "example.org=route53"}
	certs := map[string]string{"sites": "b.example.com=2", "cert_2": "x", "meta_2": "{}"}
	cas := map[string]string{
		"ca_" + caA.Hash(): caA.DER(), "refs_" + caA.Hash(): "shop--prod--front",
		"ca_" + caB.Hash():    caB.DER(),
		"ca_0123456789abcdef": "not base64 {}", // ignored
	}
	out := renderEdgeAll(t, cat, vars, certs, cas)

	site := "\n" + edgeSite(t, out, "a.example.com")
	want := "\n  tls {\n    client_auth {\n      mode require_and_verify\n      trust_pool inline {\n        trust_der " + caA.DER() + "\n      }\n    }\n  }\n"
	if !strings.Contains(site, want) || strings.Count(site, "client_auth") != 1 {
		t.Fatalf("a: want %q in:\n%s", want, site)
	}
	// Each route strips what a client sent, then sets the verified facts
	// only for a request with a certificate, before the proxy; in a route
	// block, so in this order.
	// (Underscore spellings too: CGI-style servers read X_Client_Cert_Subject
	// as the same header.)
	for _, h := range []string{"Subject", "Issuer", "Fingerprint"} {
		set := "X-Client-Cert-" + h + ` "{http.request.tls.client.` + strings.ToLower(h) + `}"`
		for _, strip := range []string{"request_header -*cert-" + strings.ToLower(h) + "*\n", "request_header -*cert_" + strings.ToLower(h) + "*\n"} {
			if strings.Count(site, strip) != 2 || strings.Count(site, set) != 2 {
				t.Fatalf("a: %s headers:\n%s", h, site)
			}
			if strings.Index(site, strip) > strings.Index(site, set) {
				t.Fatalf("a: %s set before the strip:\n%s", h, site)
			}
		}
	}
	if !strings.Contains(site, "@flotila_cc0 {\n") ||
		!strings.Contains(site, "vars_regexp {http.request.tls.client.fingerprint} ^[0-9a-f]+$") ||
		!strings.Contains(site, "not vars {http.request.tls.client.fingerprint} e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855") ||
		!strings.Contains(site, "request_header @flotila_cc0 X-Client-Cert-Subject") {
		t.Fatalf("a: header only with a verified certificate:\n%s", site)
	}
	for _, rt := range strings.Split(site, "route {")[1:] {
		if strings.Index(rt, "X-Client-Cert-Subject") > strings.Index(rt, "reverse_proxy") {
			t.Fatalf("a: headers after the proxy:\n%s", rt)
		}
	}
	// The whole answer: a bare 503 can be in a random certificate's base64.
	refusedRe := regexp.MustCompile(`vars flotila_route r[0-9]+\n +# Client certificates: this route's settings differ from the\n +# site's, or its CAs are missing; never without them\.\n +respond "client certificate settings unavailable" 503\n`)
	refused := func(rt string) bool { return refusedRe.MatchString(rt) }
	if refused(site) {
		t.Fatalf("a: agreeing routes refused:\n%s", site)
	}

	site = "\n" + edgeSite(t, out, "b.example.com")
	if !strings.Contains(site, "\n  tls /secrets/certs/2.pem /secrets/certs/2.pem {\n    client_auth {\n      mode verify_if_given\n") ||
		strings.Count(site, "tls ") != 1 || !strings.Contains(site, "trust_der "+caB.DER()+"\n") {
		t.Fatalf("b: uploaded certificate with client_auth:\n%s", site)
	}
	site = "\n" + edgeSite(t, out, "c.example.org")
	if !strings.Contains(site, "\n  tls {\n    dns route53\n    client_auth {\n") || strings.Count(site, "tls ") != 1 {
		t.Fatalf("c: DNS-01 and client_auth in one tls block:\n%s", site)
	}
	site = "\n" + edgeSite(t, out, "d.example.com")
	if strings.Contains(site, "client_auth") || strings.Contains(site, "X-Client-Cert") || strings.Contains(site, "tls") {
		t.Fatalf("d: no client certificates:\n%s", site)
	}
	// Missing CAs: no client_auth (an empty trust pool is invalid), and
	// each route of the site answers 503 first thing (a route block runs
	// in order; respond ends it), so nothing reaches the app.
	site = "\n" + edgeSite(t, out, "e.example.com")
	if strings.Contains(site, "client_auth") || strings.Contains(site, "X-Client-Cert") || !refused(site) {
		t.Fatalf("e: missing CAs:\n%s", site)
	}
	// Disagreeing routes: the site takes the first; the other answers 503.
	site = "\n" + edgeSite(t, out, "f.example.com")
	routes := strings.Split(site, "route {")[1:]
	if !strings.Contains(site, "client_auth") || len(routes) != 2 || refused(routes[0]) == refused(routes[1]) {
		t.Fatalf("f: disagreeing routes:\n%s", site)
	}

	// Without the variable: e's case for every site with client_auth.
	out = renderEdgeAll(t, cat, vars, certs, nil)
	if strings.Contains(out, "client_auth") || !refused(edgeSite(t, out, "a.example.com")) || refused(edgeSite(t, out, "d.example.com")) {
		t.Fatalf("without CAs:\n%s", out)
	}
	// The job's meta.
	m := AppJob(b).TaskGroups[0].Services[0].Meta
	if m["flotila_mtls"] != "verify_if_given "+caB.Hash() {
		t.Fatalf("meta %v", m)
	}
}
