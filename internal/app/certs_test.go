package app

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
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

type testCert struct {
	cert *x509.Certificate
	key  crypto.Signer
	pem  string
	kpem string
}

// mkCert issues a certificate for names (parent nil: self-signed).
func mkCert(t *testing.T, cn string, names []string, ca bool, key crypto.Signer, parent *testCert, notAfter time.Time) *testCert {
	t.Helper()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter, IsCA: ca, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
	pc, pk := tmpl, key
	if parent != nil {
		pc, pk = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, pc, key.Public(), pk)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	kder, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return &testCert{c, key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder}))}
}

func ecKey(t *testing.T) crypto.Signer {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestParseCertificate(t *testing.T) {
	now := time.Now()
	year := now.Add(365 * 24 * time.Hour)
	root := mkCert(t, "Acme Root", nil, true, ecKey(t), nil, year)
	inter := mkCert(t, "Acme Intermediate", nil, true, ecKey(t), root, year)
	leaf := mkCert(t, "shop.example.com", []string{"shop.example.com", "*.Example.com"}, false, ecKey(t), inter, year)
	chain := leaf.pem + inter.pem

	c, bundle, err := ParseCertificate(chain, leaf.kpem, nil, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.Domains, ",") != "*.example.com,shop.example.com" || c.Chain != 2 || c.KeyType != "ecdsa-p256" ||
		c.Issuer != "Acme Intermediate" || c.Subject != "shop.example.com" || len(c.Fingerprint) != 64 || c.Trusted || c.SelfSigned {
		t.Fatalf("facts: %+v", c)
	}
	if strings.Count(string(bundle), "BEGIN CERTIFICATE") != 2 || !strings.HasSuffix(string(bundle), "-----END PRIVATE KEY-----\n") {
		t.Fatalf("bundle:\n%s", bundle)
	}
	// Trusted with the root among the roots.
	pool := x509.NewCertPool()
	pool.AddCert(root.cert)
	if c, _, err := ParseCertificate(chain, leaf.kpem, []string{"A.example.com."}, pool, now); err != nil || !c.Trusted ||
		strings.Join(c.Domains, ",") != "a.example.com" {
		t.Fatalf("trusted: %+v %v", c, err)
	}

	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	_, edKey, _ := ed25519.GenerateKey(rand.Reader)
	for _, k := range []struct {
		key  crypto.Signer
		want string
	}{{rsaKey, "rsa-2048"}, {edKey, "ed25519"}} {
		self := mkCert(t, "self", []string{"self.example.com"}, false, k.key, nil, year)
		c, _, err := ParseCertificate(self.pem, self.kpem, nil, nil, now)
		if err != nil || c.KeyType != k.want || !c.SelfSigned {
			t.Fatalf("%s: %+v %v", k.want, c, err)
		}
	}

	other := mkCert(t, "other", []string{"shop.example.com"}, false, ecKey(t), inter, year)
	expired := mkCert(t, "old", []string{"shop.example.com"}, false, ecKey(t), inter, now.Add(-time.Minute))
	noSAN := mkCert(t, "shop.example.com", nil, false, ecKey(t), inter, year)
	for name, tc := range map[string]struct {
		cert, key string
		domains   []string
		want      string
	}{
		"mismatched key":   {chain, other.kpem, nil, "does not match"},
		"wrong name":       {chain, leaf.kpem, []string{"shop.example.org"}, "not valid for shop.example.org"},
		"two labels":       {chain, leaf.kpem, []string{"a.b.example.com"}, "not valid for a.b.example.com"},
		"wildcard apex":    {chain, leaf.kpem, []string{"*.shop.example.com"}, "not valid for"},
		"expired":          {expired.pem + inter.pem, expired.kpem, nil, "expired on"},
		"out of order":     {inter.pem + leaf.pem, leaf.kpem, nil, ""}, // the key matches neither the first
		"chain order":      {leaf.pem + root.pem + inter.pem, leaf.kpem, nil, "out of order"},
		"no SAN":           {noSAN.pem + inter.pem, noSAN.kpem, nil, "no DNS names"},
		"key in cert":      {chain + leaf.kpem, leaf.kpem, nil, "PRIVATE KEY block"},
		"no certificate":   {"hello", leaf.kpem, nil, "no PEM certificate"},
		"no key":           {chain, "", nil, "no PEM private key"},
		"two keys":         {chain, leaf.kpem + other.kpem, nil, "exactly one"},
		"invalid domain":   {chain, leaf.kpem, []string{"shop..example.com"}, "invalid domain"},
		"too big":          {chain + strings.Repeat(" ", CertMaxBytes), leaf.kpem, nil, "at most"},
		"encrypted":        {chain, "-----BEGIN ENCRYPTED PRIVATE KEY-----\nAAAA\n-----END ENCRYPTED PRIVATE KEY-----\n", nil, "encrypted"},
		"trailing garbage": {chain + "junk", leaf.kpem, nil, "after the last"},
	} {
		if _, _, err := ParseCertificate(tc.cert, tc.key, tc.domains, nil, now); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestCertSites(t *testing.T) {
	t0 := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	old := &Certificate{ID: "old", Slot: 0, Domains: []string{"a.example.com", "*.example.com"}, NotAfter: t0}
	renewed := &Certificate{ID: "new", Slot: 1, Domains: []string{"a.example.com"}, NotAfter: t0.AddDate(1, 0, 0)}
	sites := CertSites([]*Certificate{renewed, old})
	if sites["a.example.com"] != renewed || sites["*.example.com"] != old {
		t.Fatalf("sites: %v", sites)
	}
	for d, want := range map[string]*Certificate{"a.example.com": renewed, "b.example.com": old, "*.example.com": old,
		"example.com": nil, "x.b.example.com": nil, "*.b.example.com": nil} {
		if got := CertFor(sites, d); got != want {
			t.Errorf("CertFor(%s) = %v", d, got)
		}
	}
	if !SANCovers([]string{"*.example.com"}, "*.example.com") || SANCovers([]string{"*.example.com"}, "example.com") ||
		SANCovers([]string{"*.example.com"}, "*.a.example.com") || !SANCovers([]string{"A.example.com"}, "a.example.com") {
		t.Fatal("SANCovers")
	}
}
