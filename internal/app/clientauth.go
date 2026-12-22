package app

import (
	"bytes"
	"cmp"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// ClientAuth has the edge ask a web service's clients for a TLS client
// certificate (mutual TLS) and verify it against the service's CAs
// (deploy/jobs/edge.nomad.hcl: the site's tls client_auth). The app gets
// the verified certificate's subject, issuer and SHA-256 fingerprint as
// X-Client-Cert-Subject, X-Client-Cert-Issuer and X-Client-Cert-Fingerprint;
// the edge removes whatever a client sent under those names.
//
// Client certificates are negotiated in the TLS handshake, before the
// request's path is known, so they are per domain: every service on a
// domain (path routing) has the same ClientAuth (Validate within an app,
// server/clientauth.go across apps).
type ClientAuth struct {
	// Mode: require (default: no verified certificate, no connection) or
	// verify_if_given (a certificate is verified when the client sends
	// one; without one the request goes through with no X-Client-Cert-*
	// headers, so the app must check them).
	Mode string `json:"mode,omitempty"`
	// CA: the PEM certificates of the CAs whose client certificates are
	// accepted (one or more CERTIFICATE blocks, CA certificates only).
	CA string `json:"ca"`
}

// Client certificate modes.
const (
	ClientAuthRequire       = "require"
	ClientAuthVerifyIfGiven = "verify_if_given"
)

// Limits of a service's CAs. They go to the edge in one Nomad variable
// shared by every service (store/clientcas.go), so the cluster's distinct
// CA sets together have ClientCAsMaxBytes.
const (
	ClientAuthMaxCAs   = 10
	ClientAuthMaxBytes = 32 << 10 // the PEM text
	ClientCAsMaxBytes  = 60 << 10 // base64 DER in the edge's variable
)

// ClientCA is a CA certificate of a ClientAuth as the API shows it.
type ClientCA struct {
	Subject     string    `json:"subject"`
	Issuer      string    `json:"issuer"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	Fingerprint string    `json:"fingerprint"` // SHA-256 of the DER, hex
	SelfSigned  bool      `json:"self_signed,omitempty"`
	DaysLeft    int       `json:"days_left"`
}

// ParseClientCAs reads a PEM bundle of CA certificates: only CERTIFICATE
// blocks and nothing else, 1-ClientAuthMaxCAs of them, each a CA (basic
// constraints CA:TRUE and, with a key usage, certificate signing), RSA
// keys of at least 2048 bits, and none expired at now (zero: not
// checked). Duplicates count once. The certificates come back sorted by
// fingerprint, so the same set is the same bundle.
func ParseClientCAs(bundle string, now time.Time) ([]*x509.Certificate, error) {
	if len(bundle) > ClientAuthMaxBytes {
		return nil, fmt.Errorf("at most %d KiB of PEM", ClientAuthMaxBytes>>10)
	}
	var out []*x509.Certificate
	rest := []byte(bundle)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		n := len(out) + 1
		if b.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("a %s block: only CA certificates (-----BEGIN CERTIFICATE-----) belong here, never a key", b.Type)
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, fmt.Errorf("certificate %d: %w", n, err)
		}
		if !c.BasicConstraintsValid || !c.IsCA {
			return nil, fmt.Errorf("certificate %d (%s) is not a CA certificate (basic constraints CA:TRUE): give the CA that issues the client certificates, not a client certificate", n, certName(c))
		}
		if c.KeyUsage != 0 && c.KeyUsage&x509.KeyUsageCertSign == 0 {
			return nil, fmt.Errorf("certificate %d (%s) may not sign certificates (its key usage has no keyCertSign)", n, certName(c))
		}
		if k, ok := c.PublicKey.(*rsa.PublicKey); ok && k.N.BitLen() < 2048 {
			return nil, fmt.Errorf("certificate %d (%s): RSA %d bits (at least 2048)", n, certName(c), k.N.BitLen())
		}
		if !now.IsZero() && now.After(c.NotAfter) {
			return nil, fmt.Errorf("certificate %d (%s) expired on %s", n, certName(c), c.NotAfter.UTC().Format(time.DateOnly))
		}
		if !slices.ContainsFunc(out, func(o *x509.Certificate) bool { return bytes.Equal(o.Raw, c.Raw) }) {
			out = append(out, c)
		}
		if len(out) > ClientAuthMaxCAs {
			return nil, fmt.Errorf("at most %d CA certificates", ClientAuthMaxCAs)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no PEM certificate (-----BEGIN CERTIFICATE-----)")
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return nil, errors.New("text after the last PEM certificate")
	}
	slices.SortFunc(out, func(a, b *x509.Certificate) int { return cmp.Compare(certFingerprint(a), certFingerprint(b)) })
	return out, nil
}

func certFingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

// ClientCAFacts describes the certificates for the API.
func ClientCAFacts(cs []*x509.Certificate, now time.Time) []ClientCA {
	out := make([]ClientCA, 0, len(cs))
	for _, c := range cs {
		out = append(out, ClientCA{
			Subject:     c.Subject.String(),
			Issuer:      c.Issuer.String(),
			NotBefore:   c.NotBefore.UTC(),
			NotAfter:    c.NotAfter.UTC(),
			Fingerprint: certFingerprint(c),
			SelfSigned:  bytes.Equal(c.RawIssuer, c.RawSubject) && c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) == nil,
			DaysLeft:    int(c.NotAfter.Sub(now).Hours() / 24),
		})
	}
	return out
}

func (ca *ClientAuth) normalize() {
	ca.Mode = strings.ToLower(strings.TrimSpace(ca.Mode))
	if ca.Mode == "" {
		ca.Mode = ClientAuthRequire
	}
	// The canonical bundle: each certificate once, sorted, no headers or
	// text around them (a bundle that does not parse stays for Validate).
	if cs, err := ParseClientCAs(ca.CA, time.Time{}); err == nil {
		var b strings.Builder
		for _, c := range cs {
			pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
		}
		ca.CA = b.String()
	}
}

// Certificates parses the (validated) bundle.
func (ca *ClientAuth) Certificates() []*x509.Certificate {
	if ca == nil {
		return nil
	}
	cs, _ := ParseClientCAs(ca.CA, time.Time{})
	return cs
}

// Hash names the CA set: the first 32 hex digits (128 bits) of the SHA-256 over the
// certificates' fingerprints in order ("" without CAs).
func (ca *ClientAuth) Hash() string {
	cs := ca.Certificates()
	if len(cs) == 0 {
		return ""
	}
	h := sha256.New()
	for _, c := range cs {
		h.Write([]byte(certFingerprint(c)))
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// DER is the CAs as the edge reads them: base64 DER certificates
// separated by spaces (Caddy's trust_pool inline trust_der).
func (ca *ClientAuth) DER() string {
	var out []string
	for _, c := range ca.Certificates() {
		out = append(out, base64.StdEncoding.EncodeToString(c.Raw))
	}
	return strings.Join(out, " ")
}

// Edge is the service meta flotila_mtls: "<mode> <hash>", "" without
// client certificates. Services on one domain must have the same.
func (ca *ClientAuth) Edge() string {
	if ca == nil {
		return ""
	}
	h := ca.Hash()
	if h == "" {
		return ""
	}
	return ca.Mode + " " + h
}

func (sv *Service) validateClientAuth(pre string) []error {
	ca := sv.ClientAuth
	if ca == nil {
		return nil
	}
	pre += "client_auth: "
	var errs []error
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.Layer4() {
		errs = append(errs, errors.New(pre+"needs a web service with a domain (client certificates are checked by the edge's HTTPS sites)"))
	}
	if ca.Mode != ClientAuthRequire && ca.Mode != ClientAuthVerifyIfGiven {
		errs = append(errs, fmt.Errorf(pre+"mode %q: require or verify_if_given", ca.Mode))
	}
	if _, err := ParseClientCAs(ca.CA, time.Time{}); err != nil {
		errs = append(errs, errors.New(pre+"ca: "+err.Error()))
	}
	return errs
}

// validateClientAuthDomains: within the app, the services that share a
// domain have the same client certificate settings (they are the TLS
// site's, not a path's).
func (a *App) validateClientAuthDomains() []error {
	type owner struct{ svc, edge string }
	seen := map[string]owner{}
	var errs []error
	for _, sv := range a.Services {
		e := sv.ClientAuth.Edge()
		for _, d := range sv.Domains {
			if o, ok := seen[d]; ok && o.edge != e {
				errs = append(errs, fmt.Errorf("service %s: client_auth: %s is shared with service %s, which has %s; client certificates are per domain, so give both the same client_auth",
					sv.Name, d, o.svc, DescribeClientAuth(o.edge)))
				continue
			}
			seen[d] = owner{sv.Name, e}
		}
	}
	return errs
}

// DescribeClientAuth words an Edge() value for messages.
func DescribeClientAuth(edge string) string {
	if edge == "" {
		return "no client_auth"
	}
	mode, h, _ := strings.Cut(edge, " ")
	return fmt.Sprintf("client_auth %s with the CA set %s", mode, h)
}
