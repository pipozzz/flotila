package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pipozzz/flotila/internal/store"
)

// selfSigned makes a certificate for names (DNS names or IP addresses)
// valid from notBefore to notAfter.
func selfSigned(t *testing.T, notBefore, notAfter time.Time, names ...string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: names[0]},
		Issuer: pkix.Name{CommonName: names[0]}, NotBefore: notBefore, NotAfter: notAfter,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(der)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func tlsServer(t *testing.T, cert tls.Certificate) *httptest.Server {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func TestValidCertFields(t *testing.T) {
	c := &store.Check{Target: "https://example.com/"}
	if err := validCheck(c); err != nil || c.CertExpiryDays == nil || *c.CertExpiryDays != 14 {
		t.Fatalf("default: %v %+v", err, c.CertExpiryDays)
	}
	zero := 0
	c = &store.Check{Target: "https://example.com/", CertExpiryDays: &zero, IgnoreTLS: true}
	if err := validCheck(c); err != nil || *c.CertExpiryDays != 0 || certExpiryDays(c) != 0 {
		t.Fatalf("off: %v", err)
	}
	c = &store.Check{Target: "http://example.com/", CertExpiryDays: &zero}
	if err := validCheck(c); err != nil || c.CertExpiryDays != nil {
		t.Fatalf("http with 0: %v %+v", err, c.CertExpiryDays)
	}
	if certExpiryDays(&store.Check{Type: "http", Target: "https://old.example"}) != 14 {
		t.Error("an old record without cert_expiry_days: the default")
	}
	big, neg, seven := 400, -1, 7
	for _, bad := range []store.Check{
		{Target: "http://example.com", IgnoreTLS: true},
		{Target: "http://example.com", CertExpiryDays: &seven},
		{Type: "tcp", Target: "db:5432", IgnoreTLS: true},
		{Target: "https://example.com", CertExpiryDays: &big},
		{Target: "https://example.com", CertExpiryDays: &neg},
	} {
		if err := validCheck(&bad); err == nil {
			t.Errorf("%+v: accepted", bad)
		}
	}
}

func TestRunCheckCert(t *testing.T) {
	now := time.Now()
	soon := selfSigned(t, now.Add(-time.Hour), now.Add(3*24*time.Hour+time.Hour), "127.0.0.1", "localhost")
	srv := tlsServer(t, soon)
	roots := x509.NewCertPool()
	roots.AddCert(soon.Leaf)
	ctx := context.Background()
	c := &store.Check{ID: "p--c", Name: "c", Project: "p", Type: "http", Target: srv.URL + "/", Timeout: 5}

	// Trusted: up, the certificate recorded.
	res, ci := runCheck(ctx, c, roots)
	if !res.OK || ci == nil || ci.Error != "" || ci.Issuer != "127.0.0.1" || len(ci.Names) != 2 || len(ci.Fingerprint) != 64 {
		t.Fatalf("trusted: %+v %+v", res, ci)
	}
	if d := certDaysLeft(ci, now); d != 3 {
		t.Errorf("days left %d", d)
	}
	// Untrusted (not in the roots): down with the reason, still recorded.
	res, ci = runCheck(ctx, c, x509.NewCertPool())
	if res.OK || !strings.HasPrefix(res.Error, "certificate signed by an unknown authority") || ci == nil || ci.Error == "" {
		t.Fatalf("untrusted: %+v %+v", res, ci)
	}
	// ignore_tls: up, the error kept on the certificate.
	c.IgnoreTLS = true
	res, ci = runCheck(ctx, c, x509.NewCertPool())
	if !res.OK || ci == nil || ci.Error == "" {
		t.Fatalf("ignore_tls: %+v %+v", res, ci)
	}
	v := newCheckCert(c, ci, now)
	if !v.Expiring || v.Valid || v.DaysLeft != 3 {
		t.Errorf("view %+v", v)
	}

	// Expired; another name.
	old := selfSigned(t, now.Add(-48*time.Hour), now.Add(-24*time.Hour), "127.0.0.1")
	other := selfSigned(t, now.Add(-time.Hour), now.Add(90*24*time.Hour), "example.test")
	for _, tc := range []struct {
		cert tls.Certificate
		want string
	}{{old, "certificate expired on "}, {other, "certificate is not valid for 127.0.0.1 (it is for example.test)"}} {
		s := tlsServer(t, tc.cert)
		rs := x509.NewCertPool()
		rs.AddCert(tc.cert.Leaf)
		res, ci := runCheck(ctx, &store.Check{Type: "http", Target: s.URL, Timeout: 5}, rs)
		if res.OK || !strings.HasPrefix(res.Error, tc.want) || ci == nil {
			t.Errorf("%s: %+v", tc.want, res)
		}
	}
	// Plain http: no certificate.
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer plain.Close()
	if res, ci := runCheck(ctx, &store.Check{Type: "http", Target: plain.URL, Timeout: 5}, nil); !res.OK || ci != nil {
		t.Errorf("http: %+v %+v", res, ci)
	}
}

func TestCertAlertDedup(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	c := &store.Check{ID: "p--web", Project: "p", Name: "web", Type: "http", Target: "https://web.example"}
	st := &store.CheckState{Cert: &store.CertInfo{Issuer: "R3", NotAfter: now.Add(5 * 24 * time.Hour), Fingerprint: strings.Repeat("a", 64)}}
	rules := builtinRules()
	ns := &store.NotifyState{}
	eval := func(at time.Time) []event {
		o, ok := certObservation(c, st, at)
		var obs []observation
		if ok {
			obs = append(obs, o)
		}
		_, out := evalAlerts(ns, conditions(rules, obs), nil, at, nil)
		return out
	}
	out := eval(now)
	if len(out) != 1 || out[0].Event != "cert_expiring" || out[0].Resolved || !strings.Contains(out[0].Detail, "in 5 days") ||
		out[0].alertKey != "cert_expiring/p--web/aaaaaaaaaaaaaaaa" {
		t.Fatalf("first: %+v", out)
	}
	if out := eval(now.Add(time.Hour)); len(out) != 0 { // the same certificate: once
		t.Fatalf("again: %+v", out)
	}
	// Renewed, still within the window (a short-lived certificate): the
	// old one resolves, the new one fires.
	st.Cert = &store.CertInfo{Issuer: "R3", NotAfter: now.Add(10 * 24 * time.Hour), Fingerprint: strings.Repeat("b", 64)}
	out = eval(now.Add(2 * time.Hour))
	if len(out) != 2 {
		t.Fatalf("renewed: %+v", out)
	}
	// Renewed for 90 days: resolved.
	st.Cert = &store.CertInfo{Issuer: "R3", NotAfter: now.Add(90 * 24 * time.Hour), Fingerprint: strings.Repeat("c", 64)}
	if out := eval(now.Add(3 * time.Hour)); len(out) != 1 || !out[0].Resolved {
		t.Fatalf("resolved: %+v", out)
	}
	// Off; expired.
	zero := 0
	c.CertExpiryDays = &zero
	st.Cert.NotAfter = now.Add(-time.Hour)
	if _, ok := certObservation(c, st, now); ok {
		t.Error("cert_expiry_days 0")
	}
	c.CertExpiryDays = nil
	if o, ok := certObservation(c, st, now); !ok || !strings.Contains(o.detail(0), "expired on 2026-12-21, 1 days ago") {
		t.Errorf("expired: %+v", o)
	}
}

func TestEdgeCertResult(t *testing.T) {
	p, _ := parseProbeLine("c 60 000 0.01 0.02 - curl: (60) SSL certificate problem: self-signed certificate")
	if r := edgeResult(&store.Check{Type: "http"}, p, time.Now()); r.OK || r.Error != "certificate: SSL certificate problem: self-signed certificate" {
		t.Errorf("%+v", r)
	}
	cs := []*store.Check{{ID: "p--k", Type: "http", Interval: 30, Timeout: 5, Target: "https://k.example", Locations: []string{"edge"}, IgnoreTLS: true}}
	if got := probeList(cs, "n1", nil); got != "p--k http-insecure 30 5 - https://k.example\n" {
		t.Errorf("list %q", got)
	}
}
