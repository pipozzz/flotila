package app

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestParseClientCAs(t *testing.T) {
	now := time.Now()
	year := now.Add(365 * 24 * time.Hour)
	root := mkCert(t, "Clients Root", nil, true, ecKey(t), nil, year)
	other := mkCert(t, "Partners CA", nil, true, ecKey(t), nil, year)
	leaf := mkCert(t, "alice", nil, false, ecKey(t), root, year)
	old := mkCert(t, "Old CA", nil, true, ecKey(t), nil, now.Add(-time.Hour))

	cs, err := ParseClientCAs(other.pem+"\n"+root.pem+root.pem, now)
	if err != nil || len(cs) != 2 {
		t.Fatalf("two CAs, one twice: %v %d", err, len(cs))
	}
	if certFingerprint(cs[0]) > certFingerprint(cs[1]) {
		t.Fatal("sorted by fingerprint")
	}
	// The same set in another order is the same bundle.
	a := &ClientAuth{CA: root.pem + other.pem}
	b := &ClientAuth{CA: other.pem + "\n\n" + root.pem}
	a.normalize()
	b.normalize()
	if a.CA != b.CA || a.Hash() != b.Hash() || len(a.Hash()) != 32 || a.Mode != ClientAuthRequire {
		t.Fatalf("canonical bundle: %q %q", a.Hash(), b.Hash())
	}
	if a.Edge() != "require "+a.Hash() || strings.Count(a.DER(), " ") != 1 || strings.ContainsAny(a.DER(), "\n-{}\"") {
		t.Fatalf("edge %q der %q", a.Edge(), a.DER())
	}
	var nilCA *ClientAuth
	if nilCA.Edge() != "" || nilCA.Certificates() != nil {
		t.Fatal("nil client_auth")
	}

	// An expired CA: refused when now is given, read when not (an
	// existing record stays readable).
	if _, err := ParseClientCAs(old.pem, now); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired: %v", err)
	}
	if _, err := ParseClientCAs(old.pem, time.Time{}); err != nil {
		t.Fatal(err)
	}

	weak := func() string {
		k, err := rsa.GenerateKey(rand.Reader, 1024)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "weak"}, NotBefore: now.Add(-time.Hour), NotAfter: year,
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, k.Public(), k)
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	}()
	noSign := func() string {
		k := ecKey(t)
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "nosign"}, NotBefore: now.Add(-time.Hour), NotAfter: year,
			IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, k.Public(), k)
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	}()
	var many strings.Builder
	for range ClientAuthMaxCAs + 1 {
		many.WriteString(mkCert(t, "CA", nil, true, ecKey(t), nil, year).pem)
	}
	for name, c := range map[string]struct{ pem, want string }{
		"empty":       {"", "no PEM certificate"},
		"garbage":     {"hello", "no PEM certificate"},
		"leaf":        {leaf.pem, "not a CA certificate"},
		"key":         {root.pem + root.kpem, "never a key"},
		"trailing":    {root.pem + "junk", "text after"},
		"weak":        {weak, "at least 2048"},
		"no certsign": {noSign, "keyCertSign"},
		"too many":    {many.String(), "at most 10"},
		"too large":   {strings.Repeat(root.pem, ClientAuthMaxBytes/len(root.pem)+1), "KiB"},
		"bad der":     {"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n", "certificate 1"},
	} {
		if _, err := ParseClientCAs(c.pem, now); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}

	facts := ClientCAFacts(cs, now)
	if len(facts) != 2 || facts[0].DaysLeft < 360 || !facts[0].SelfSigned || len(facts[0].Fingerprint) != 64 || !strings.Contains(facts[0].Subject+facts[1].Subject, "CN=Clients Root") {
		t.Fatalf("facts %+v", facts)
	}
}

func TestClientAuthValidate(t *testing.T) {
	year := time.Now().Add(365 * 24 * time.Hour)
	root := mkCert(t, "Clients Root", nil, true, ecKey(t), nil, year)
	other := mkCert(t, "Partners CA", nil, true, ecKey(t), nil, year)
	mk := func(svcs ...Service) error {
		for i := range svcs {
			svcs[i].Count, svcs[i].CPU, svcs[i].MemoryMB = 1, 100, 64
			if svcs[i].Port == 0 && svcs[i].TCPPort == 0 {
				svcs[i].Port = 8080
			}
		}
		a := &App{ID: MakeID("shop", "prod", "web"), Name: "web", Project: "shop", Environment: "prod", Image: "acme/web:1", Services: svcs}
		a.Defaults()
		return a.Validate()
	}
	ok := &ClientAuth{CA: root.pem}
	if err := mk(Service{Name: "web", Domains: []string{"a.example.com"}, ClientAuth: ok}); err != nil {
		t.Fatal(err)
	}
	if err := mk(Service{Name: "web", Domains: []string{"a.example.com"}, ClientAuth: &ClientAuth{Mode: " Verify_If_Given ", CA: root.pem}}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		svcs []Service
		want string
	}{
		"no domain": {[]Service{{Name: "web", ClientAuth: &ClientAuth{CA: root.pem}}}, "needs a web service with a domain"},
		"tcp":       {[]Service{{Name: "web", Port: 22, TCPPort: 10022, ClientAuth: &ClientAuth{CA: root.pem}}}, "needs a web service"},
		"mode":      {[]Service{{Name: "web", Domains: []string{"a.example.com"}, ClientAuth: &ClientAuth{Mode: "request", CA: root.pem}}}, `mode "request"`},
		"ca":        {[]Service{{Name: "web", Domains: []string{"a.example.com"}, ClientAuth: &ClientAuth{CA: "x"}}}, "client_auth: ca: no PEM"},
		// Services sharing a domain (paths) agree: none vs some, other CAs, other mode.
		"shared none": {[]Service{{Name: "web", Domains: []string{"a.example.com"}, ClientAuth: &ClientAuth{CA: root.pem}},
			{Name: "api", Domains: []string{"a.example.com"}, Path: "/api"}}, "shared with service web"},
		"shared ca": {[]Service{{Name: "web", Domains: []string{"a.example.com"}, ClientAuth: &ClientAuth{CA: root.pem}},
			{Name: "api", Domains: []string{"a.example.com"}, Path: "/api", ClientAuth: &ClientAuth{CA: other.pem}}}, "same client_auth"},
		"shared mode": {[]Service{{Name: "web", Domains: []string{"a.example.com"}, ClientAuth: &ClientAuth{CA: root.pem}},
			{Name: "api", Domains: []string{"a.example.com"}, Path: "/api", ClientAuth: &ClientAuth{Mode: "verify_if_given", CA: root.pem}}}, "client_auth require"},
	} {
		if err := mk(c.svcs...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	// The same settings on a shared domain: fine.
	if err := mk(Service{Name: "web", Domains: []string{"a.example.com"}, ClientAuth: &ClientAuth{CA: root.pem + other.pem}},
		Service{Name: "api", Domains: []string{"a.example.com"}, Path: "/api", ClientAuth: &ClientAuth{CA: other.pem + root.pem}}); err != nil {
		t.Fatal(err)
	}
	sv := Service{Name: "web", ClientAuth: ok}
	if got := sv.DropDomainSettings(); len(got) != 1 || got[0] != "client_auth" || sv.ClientAuth != nil {
		t.Fatalf("drop %v", got)
	}
}
