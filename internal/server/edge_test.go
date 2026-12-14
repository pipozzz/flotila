package server

import (
	"context"
	"crypto/x509"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProbeCert(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.StartTLS()
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	ctx, now := context.Background(), time.Now()
	notAfter := srv.Certificate().NotAfter

	for _, c := range []struct {
		domain string
		roots  *x509.CertPool
		now    time.Time
		want   string
	}{
		{"example.com", roots, now, "ok"},
		{"example.com", nil, now, "untrusted"}, // not a public CA
		{"other.test", roots, now, "mismatch"},
		{"example.com", roots, notAfter.Add(-5 * 24 * time.Hour), "expiring"},
		{"example.com", roots, notAfter.Add(time.Hour), "expired"},
	} {
		v := probeCert(ctx, addr, c.domain, c.roots, c.now)
		if v.Status != c.want {
			t.Errorf("%s at %s: %s (%s), want %s", c.domain, c.now.Format(time.DateOnly), v.Status, v.Error, c.want)
		}
		if c.want != "missing" && (v.NotAfter.IsZero() || v.Issuer == "") {
			t.Errorf("%s: no details: %+v", c.domain, v)
		}
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := l.Addr().String()
	l.Close()
	if v := probeCert(ctx, closed, "example.com", roots, now); v.Status != "missing" || v.Error == "" {
		t.Fatalf("closed port: %+v", v)
	}
}

func TestCaddyCertErrors(t *testing.T) {
	log := strings.Join([]string{
		`{"level":"info","ts":1765700000.1,"logger":"tls.obtain","msg":"acquiring lock","identifier":"a.example.com"}`,
		`{"level":"error","ts":1765700001.5,"logger":"tls.obtain","msg":"could not get certificate from issuer","identifier":"a.example.com","error":"HTTP 400 urn:ietf:params:acme:error:dns - NXDOMAIN"}`,
		`not json`,
		`{"level":"error","ts":1765700002,"logger":"tls.issuance.acme.acme_client","msg":"challenge failed","identifiers":["b.example.com"],"error":"timeout during connect"}`,
		`{"level":"error","ts":1765700003,"logger":"http.log.error","msg":"dial tcp: refused","identifier":"c.example.com"}`,
		`{"level":"error","ts":1765700004,"logger":"tls.obtain","msg":"will retry","identifier":"a.example.com","error":"rate limited"}`,
	}, "\n")
	got := caddyCertErrors(log)
	if len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	if e := got["a.example.com"]; e.Msg != "will retry: rate limited" || e.At.Unix() != 1765700004 {
		t.Fatalf("a: %+v", e)
	}
	if e := got["b.example.com"]; !strings.Contains(e.Msg, "timeout during connect") {
		t.Fatalf("b: %+v", e)
	}
}

func TestEdgeSettingsView(t *testing.T) {
	st := newEdgeSettings(map[string]string{
		"ACME_EMAIL": "ops@example.com", "ACME_CA": "https://acme-staging-v02.api.letsencrypt.org/directory",
		"ACME_DNS": "cloudflare {env.CF_API_TOKEN}", "DNS_ZONES": "example.com=route53\nfirma.sk = digitalocean secret-token\n",
		"WILDCARDS": "*.apps.example.com, *.x.example.com", "CF_API_TOKEN": "s3cret", "AWS_SECRET_ACCESS_KEY": "s3cret2",
		"CROWDSEC_API_KEY": "k", "STATUS_DOMAINS": "status.example.com", "TRUSTED_PROXIES": "private_ranges",
	})
	if !st.ACMEStaging || st.DNSProvider != "cloudflare" || !st.CrowdSec || len(st.Wildcards) != 2 ||
		!slices.Equal(st.DNSZones, []string{"example.com=route53", "firma.sk=digitalocean"}) ||
		!slices.Equal(st.Secrets, []string{"AWS_SECRET_ACCESS_KEY", "CF_API_TOKEN"}) {
		t.Fatalf("settings: %+v", st)
	}
}

func TestEdgeHelpers(t *testing.T) {
	for v, ok := range map[string]bool{"": true, "private_ranges": true, "10.0.0.0/8, 192.0.2.1 private_ranges": true, "10.0.0.0/33": false, "cdn": false} {
		if err := validTrustedProxies(v); (err == nil) != ok {
			t.Errorf("%q: %v", v, err)
		}
	}
	wilds := []string{"*.apps.example.com"}
	for d, want := range map[string]string{"shop.apps.example.com": "*.apps.example.com", "a.b.apps.example.com": "", "apps.example.com": "", "x.example.com": ""} {
		if got := wildcardFor(d, wilds); got != want {
			t.Errorf("%s: %q", d, got)
		}
	}
}
