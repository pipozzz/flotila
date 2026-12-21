package app

import (
	"bytes"
	"cmp"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Own TLS certificates (server/certs.go): a project's admin uploads a PEM
// chain and its key for names the project may use; the edge serves them
// with Caddy's `tls <file> <file>` instead of ACME. ParseCertificate checks
// them here, with crypto/x509 only.

// Size limits: one upload, and every certificate of the cluster together
// (they share one Nomad variable, whose limit is 64 KiB).
const (
	CertMaxBytes   = 16 << 10
	CertsMaxBytes  = 56 << 10
	CertMaxDomains = 100
)

// Certificate is an uploaded certificate as the API shows it: never the
// key, and the chain only as facts.
type Certificate struct {
	ID          string    `json:"id"`
	Project     string    `json:"project"`
	Domains     []string  `json:"domains"` // the names the edge serves it for
	Subject     string    `json:"subject"`
	Issuer      string    `json:"issuer"`
	SANs        []string  `json:"sans"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	Fingerprint string    `json:"fingerprint"` // SHA-256 of the leaf (DER), hex
	KeyType     string    `json:"key_type"`    // rsa-2048, ecdsa-p256, ed25519
	Chain       int       `json:"chain"`       // certificates in the chain, the leaf included
	SelfSigned  bool      `json:"self_signed,omitempty"`
	Trusted     bool      `json:"trusted"` // verifies against the control plane's system roots
	Slot        int       `json:"slot"`    // its file on the edge: secrets/certs/<slot>.pem
	Size        int       `json:"size"`    // bytes of chain and key
	Created     time.Time `json:"created"`
	By          string    `json:"by,omitempty"`
}

// DaysLeft until it expires (negative: expired).
func (c *Certificate) DaysLeft(now time.Time) int {
	return int(c.NotAfter.Sub(now).Hours() / 24)
}

// NormalizeCertDomains lowercases, trims, sorts and dedups names.
func NormalizeCertDomains(ds []string) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		if d = NormalizeClaimDomain(d); d != "" {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// SANCovers: a certificate with these DNS names is valid for d (a name, or
// *.<domain>, which only the same wildcard covers).
func SANCovers(sans []string, d string) bool {
	for _, s := range sans {
		s = strings.ToLower(s)
		if s == d {
			return true
		}
		if base, ok := strings.CutPrefix(s, "*."); ok && !strings.HasPrefix(d, "*.") {
			if label, ok := strings.CutSuffix(d, "."+base); ok && label != "" && !strings.Contains(label, ".") {
				return true
			}
		}
	}
	return false
}

// ParseCertificate checks a PEM chain (leaf first, each certificate
// signed by the next) and its unencrypted PEM key: the key matches the
// leaf (RSA, ECDSA or Ed25519), the leaf has DNS names that cover every
// domain (none given: its own names), and it has not expired. roots are
// for the informational Trusted (nil: the system's). It returns the
// certificate's facts and the bundle the edge loads (chain, then key).
func ParseCertificate(certPEM, keyPEM string, domains []string, roots *x509.CertPool, now time.Time) (*Certificate, []byte, error) {
	if len(certPEM)+len(keyPEM) > CertMaxBytes {
		return nil, nil, fmt.Errorf("certificate and key: at most %d KiB together", CertMaxBytes>>10)
	}
	var chain []*x509.Certificate
	var chainPEM bytes.Buffer
	rest := []byte(certPEM)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			return nil, nil, fmt.Errorf("certificate: a %s block (only CERTIFICATE blocks belong here; the key goes in key)", b.Type)
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, nil, fmt.Errorf("certificate %d: %w", len(chain)+1, err)
		}
		chain = append(chain, c)
		pem.Encode(&chainPEM, &pem.Block{Type: "CERTIFICATE", Bytes: b.Bytes})
	}
	if len(chain) == 0 {
		return nil, nil, errors.New("certificate: no PEM certificate (-----BEGIN CERTIFICATE-----)")
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return nil, nil, errors.New("certificate: text after the last PEM block")
	}
	kb, krest := pem.Decode([]byte(keyPEM))
	if kb == nil {
		return nil, nil, errors.New("key: no PEM private key (-----BEGIN PRIVATE KEY-----)")
	}
	if !strings.HasSuffix(kb.Type, "PRIVATE KEY") || len(bytes.TrimSpace(krest)) > 0 {
		return nil, nil, errors.New("key: exactly one PEM private key and nothing else")
	}
	if strings.Contains(kb.Type, "ENCRYPTED") || kb.Headers["Proc-Type"] != "" {
		return nil, nil, errors.New("key: encrypted keys are not supported (decrypt it first, e.g. openssl pkey -in key.pem)")
	}
	keyOut := pem.EncodeToMemory(&pem.Block{Type: kb.Type, Bytes: kb.Bytes})
	pair, err := tls.X509KeyPair(chainPEM.Bytes(), keyOut)
	if err != nil {
		if strings.Contains(err.Error(), "does not match") {
			return nil, nil, errors.New("key: does not match the certificate (the first certificate must be the one for the key)")
		}
		return nil, nil, fmt.Errorf("key: %w", err)
	}
	keyType := ""
	switch k := pair.PrivateKey.(type) {
	case *rsa.PrivateKey:
		if k.N.BitLen() < 2048 {
			return nil, nil, fmt.Errorf("key: RSA %d bits (at least 2048)", k.N.BitLen())
		}
		keyType = fmt.Sprintf("rsa-%d", k.N.BitLen())
	case *ecdsa.PrivateKey:
		keyType = "ecdsa-" + strings.ToLower(strings.ReplaceAll(k.Curve.Params().Name, "-", ""))
	case ed25519.PrivateKey:
		keyType = "ed25519"
	default:
		return nil, nil, fmt.Errorf("key: %T keys are not supported (RSA, ECDSA or Ed25519)", k)
	}
	for i := 0; i+1 < len(chain); i++ {
		if !bytes.Equal(chain[i].RawIssuer, chain[i+1].RawSubject) || chain[i].CheckSignatureFrom(chain[i+1]) != nil {
			return nil, nil, fmt.Errorf("certificate: the chain is out of order: certificate %d (%s) is not signed by certificate %d (%s); put the leaf first, then each issuer",
				i+1, certName(chain[i]), i+2, certName(chain[i+1]))
		}
	}
	leaf := chain[0]
	if len(leaf.DNSNames) == 0 {
		return nil, nil, errors.New("certificate: no DNS names (subject alternative names); browsers ignore the common name")
	}
	if now.After(leaf.NotAfter) {
		return nil, nil, fmt.Errorf("certificate: expired on %s", leaf.NotAfter.UTC().Format(time.DateOnly))
	}
	for i, c := range chain[1:] {
		if now.After(c.NotAfter) {
			return nil, nil, fmt.Errorf("certificate %d (%s): expired on %s", i+2, certName(c), c.NotAfter.UTC().Format(time.DateOnly))
		}
	}
	sans := make([]string, len(leaf.DNSNames))
	for i, n := range leaf.DNSNames {
		sans[i] = strings.ToLower(n)
	}
	domains = NormalizeCertDomains(domains)
	if len(domains) == 0 {
		domains = NormalizeCertDomains(sans)
	}
	if len(domains) > CertMaxDomains {
		return nil, nil, fmt.Errorf("domains: at most %d", CertMaxDomains)
	}
	var bad []string
	for _, d := range domains {
		if !ValidClaimDomain(d) {
			return nil, nil, fmt.Errorf("domains: invalid domain %q (a name or *.name)", d)
		}
		if !SANCovers(sans, d) {
			bad = append(bad, d)
		}
	}
	if len(bad) > 0 {
		return nil, nil, fmt.Errorf("the certificate is not valid for %s (it is for %s)", strings.Join(bad, ", "), strings.Join(sans, ", "))
	}
	inter := x509.NewCertPool()
	for _, c := range chain[1:] {
		inter.AddCert(c)
	}
	_, verr := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, CurrentTime: now})
	sum := sha256.Sum256(leaf.Raw)
	bundle := append(chainPEM.Bytes(), keyOut...)
	return &Certificate{
		Domains:     domains,
		Subject:     certName(leaf),
		Issuer:      cmp.Or(leaf.Issuer.CommonName, strings.Join(leaf.Issuer.Organization, ", ")),
		SANs:        sans,
		NotBefore:   leaf.NotBefore.UTC(),
		NotAfter:    leaf.NotAfter.UTC(),
		Fingerprint: hex.EncodeToString(sum[:]),
		KeyType:     keyType,
		Chain:       len(chain),
		SelfSigned:  bytes.Equal(leaf.RawIssuer, leaf.RawSubject) && leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) == nil,
		Trusted:     verr == nil,
		Size:        len(bundle),
	}, bundle, nil
}

func certName(c *x509.Certificate) string {
	return cmp.Or(c.Subject.CommonName, strings.Join(c.Subject.Organization, ", "), firstOr(c.DNSNames, "?"))
}

func firstOr(l []string, d string) string {
	if len(l) > 0 {
		return l[0]
	}
	return d
}

// CertSites maps each name to the certificate the edge serves for it:
// of the certificates declaring the name, the one that expires last (then
// the newest upload). The edge falls back from a name to the wildcard of
// its parent (a.example.com → *.example.com) when no certificate declares
// the name itself.
func CertSites(certs []*Certificate) map[string]*Certificate {
	out := map[string]*Certificate{}
	for _, c := range certs {
		for _, d := range c.Domains {
			if o := out[d]; o == nil || c.NotAfter.After(o.NotAfter) ||
				(c.NotAfter.Equal(o.NotAfter) && (c.Created.After(o.Created) || c.Created.Equal(o.Created) && c.ID > o.ID)) {
				out[d] = c
			}
		}
	}
	return out
}

// CertFor is the certificate the edge serves for a site's domain (nil:
// ACME), the way the edge's template picks it.
func CertFor(sites map[string]*Certificate, domain string) *Certificate {
	if c := sites[domain]; c != nil {
		return c
	}
	if _, rest, ok := strings.Cut(domain, "."); ok && !strings.HasPrefix(domain, "*.") {
		return sites["*."+rest]
	}
	return nil
}
