package server

import (
	"cmp"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/store"
)

// TLS certificates of https uptime checks. The control plane's runs
// verify the server's certificate themselves (the handshake skips Go's
// check and VerifyConnection does it), so a certificate that does not
// verify is still seen and recorded: on the check's state (not on every
// result), with its expiry, issuer, names and why it does not verify.
// A check that does not ignore TLS is down with that reason; the
// cert_expiring alert fires once per certificate (its fingerprint is in
// the alert's key) when it expires within the check's cert_expiry_days.
// The edge probes (curl) verify too and report a certificate failure as
// the reason, but record no certificate details.

const (
	certExpiryDefault = 14
	certExpiryMax     = 365
	certNamesMax      = 20
)

// checkRoots are the roots the uptime checks trust: nil = the system's
// (tests set their own).
var checkRoots *x509.CertPool

// checkHTTPS: an http check of an https URL.
func checkHTTPS(c *store.Check) bool {
	return (c.Type == "http" || c.Type == "http-steps") && strings.HasPrefix(strings.ToLower(c.Target), "https://")
}

// certExpiryDays is the check's cert_expiry_days (old records: the default).
func certExpiryDays(c *store.Check) int {
	if !checkHTTPS(c) {
		return 0
	}
	if c.CertExpiryDays == nil {
		return certExpiryDefault
	}
	return *c.CertExpiryDays
}

// validCertFields checks ignore_tls and cert_expiry_days (https checks
// only) and fills the default.
func validCertFields(c *store.Check) error {
	if d := c.CertExpiryDays; d != nil && (*d < 0 || *d > certExpiryMax) {
		return fmt.Errorf("cert_expiry_days: 0 (off) to %d", certExpiryMax)
	}
	https := false
	if c.Type == "http" || c.Type == "http-steps" { // http-steps: the first step's URL
		u, err := url.Parse(strings.TrimSpace(c.Target))
		https = err == nil && u.Scheme == "https"
	}
	if !https {
		if c.IgnoreTLS || (c.CertExpiryDays != nil && *c.CertExpiryDays != 0) {
			return errors.New("ignore_tls and cert_expiry_days are for http checks of an https:// URL")
		}
		c.CertExpiryDays = nil
		return nil
	}
	if c.CertExpiryDays == nil {
		d := certExpiryDefault
		c.CertExpiryDays = &d
	}
	return nil
}

// certError is a certificate that does not verify, as a check's reason.
type certError struct{ msg string }

func (e *certError) Error() string { return e.msg }

// checkClient is the HTTP client of one run: no kept connections (each run
// measures a fresh request); certificates verified by verifyCert against
// the host of the request being made (redirects follow one another), the
// first one seen (the target's server) put into *seen.
func checkClient(c *store.Check, roots *x509.CertPool, seen **store.CertInfo) *http.Client {
	var host string
	t := &http.Transport{
		// Private networks only when an admin allows "checks" (outbound.go).
		DialContext:       optIn(outChecks).Dialer(10 * time.Second),
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				now := time.Now().UTC()
				verr := verifyCert(cs, cmp.Or(cs.ServerName, host), roots, now)
				if *seen == nil && len(cs.PeerCertificates) > 0 {
					*seen = certInfoOf(cs.PeerCertificates[0], verr, now)
				}
				if verr != nil && !c.IgnoreTLS {
					return verr
				}
				return nil
			}}}
	return &http.Client{CheckRedirect: netguard.CheckRedirect, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		host = r.URL.Hostname() // an IP address has no SNI: ServerName is empty
		return t.RoundTrip(r)
	})}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// verifyCert verifies the server's chain and name like Go's default
// (roots nil: the system's), with a reason that starts with "certificate".
func verifyCert(cs tls.ConnectionState, host string, roots *x509.CertPool, now time.Time) error {
	if len(cs.PeerCertificates) == 0 {
		return &certError{"certificate: the server sent none"}
	}
	leaf := cs.PeerCertificates[0]
	inter := x509.NewCertPool()
	for _, c := range cs.PeerCertificates[1:] {
		inter.AddCert(c)
	}
	_, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, Intermediates: inter, CurrentTime: now})
	if err == nil {
		return nil
	}
	return &certError{certReason(err, leaf, host, now)}
}

// certReason says why a certificate does not verify.
func certReason(err error, leaf *x509.Certificate, host string, now time.Time) string {
	var inv x509.CertificateInvalidError
	var hn x509.HostnameError
	var ua x509.UnknownAuthorityError
	switch {
	case errors.As(err, &inv) && inv.Reason == x509.Expired && now.After(leaf.NotAfter):
		return "certificate expired on " + leaf.NotAfter.UTC().Format(time.DateOnly)
	case errors.As(err, &inv) && inv.Reason == x509.Expired:
		return "certificate not valid before " + leaf.NotBefore.UTC().Format(time.DateOnly)
	case errors.As(err, &hn):
		return fmt.Sprintf("certificate is not valid for %s (it is for %s)", host, strings.Join(certNames(leaf), ", "))
	case errors.As(err, &ua):
		return "certificate signed by an unknown authority (" + certIssuer(leaf) + ")"
	}
	return "certificate: " + strings.TrimPrefix(err.Error(), "x509: ")
}

func certIssuer(c *x509.Certificate) string {
	return cmp.Or(c.Issuer.CommonName, strings.Join(c.Issuer.Organization, ", "), c.Issuer.String())
}

// certNames: the DNS names and IP addresses, the subject's name when none.
func certNames(c *x509.Certificate) []string {
	out := slices.Clone(c.DNSNames)
	for _, ip := range c.IPAddresses {
		out = append(out, ip.String())
	}
	if len(out) == 0 && c.Subject.CommonName != "" {
		out = []string{c.Subject.CommonName}
	}
	if len(out) > certNamesMax {
		out = append(out[:certNamesMax], fmt.Sprintf("(%d more)", len(out)-certNamesMax))
	}
	return out
}

// certInfoOf is what a check keeps of the leaf certificate.
func certInfoOf(c *x509.Certificate, verr error, now time.Time) *store.CertInfo {
	sum := sha256.Sum256(c.Raw)
	ci := &store.CertInfo{
		Subject:     cmp.Or(c.Subject.CommonName, c.Subject.String()),
		Issuer:      certIssuer(c),
		Names:       certNames(c),
		NotBefore:   c.NotBefore.UTC(),
		NotAfter:    c.NotAfter.UTC(),
		Fingerprint: hex.EncodeToString(sum[:]),
		Checked:     now,
	}
	if verr != nil {
		ci.Error = truncate(verr.Error(), checkErrMax)
	}
	return ci
}

// certDaysLeft: whole days until the certificate expires (negative: ago).
func certDaysLeft(ci *store.CertInfo, now time.Time) int {
	d := ci.NotAfter.Sub(now).Hours() / 24
	if d < 0 {
		return -int(-d) - 1
	}
	return int(d)
}

// checkCert is a check's certificate in its API view.
type checkCert struct {
	*store.CertInfo
	DaysLeft int  `json:"days_left"`
	Expiring bool `json:"expiring"` // within the check's cert_expiry_days (or expired)
	Valid    bool `json:"valid"`
}

func newCheckCert(c *store.Check, ci *store.CertInfo, now time.Time) *checkCert {
	v := &checkCert{CertInfo: ci, DaysLeft: certDaysLeft(ci, now), Valid: ci.Error == ""}
	d := certExpiryDays(c)
	v.Expiring = v.DaysLeft < 0 || (d > 0 && v.DaysLeft <= d)
	return v
}

// certObservation is the cert_expiring observation of a check, if its
// certificate expires within its cert_expiry_days. The key holds the
// certificate's fingerprint: a renewed certificate resolves the alert of
// the old one, and each certificate is announced once.
func certObservation(c *store.Check, st *store.CheckState, now time.Time) (observation, bool) {
	days := certExpiryDays(c)
	if st == nil || st.Cert == nil || days <= 0 || !checkOnControlPlane(c) {
		return observation{}, false
	}
	ci := st.Cert
	left := certDaysLeft(ci, now)
	if left > days {
		return observation{}, false
	}
	fp := ci.Fingerprint
	if len(fp) > 16 {
		fp = fp[:16]
	}
	when := fmt.Sprintf("expires on %s, in %d days", ci.NotAfter.Format(time.DateOnly), left)
	if left < 0 {
		when = fmt.Sprintf("expired on %s, %d days ago", ci.NotAfter.Format(time.DateOnly), -left)
	}
	d := fmt.Sprintf("the TLS certificate of check %s (%s, issuer %s) %s (alert at %d days)", c.Name, c.Target, ci.Issuer, when, days)
	return observation{kind: "cert_expiring", target: c.ID + "/" + fp, name: "check " + c.ID, project: c.Project, ws: c.Name,
		value: float64(left), detail: func(float64) string { return d }}, true
}

// uptimeCertProblems lists the https checks whose certificates expire
// within their cert_expiry_days or do not verify, for the certificates
// health check: status ok, warn or fail (expired).
func (s *Server) uptimeCertProblems(now time.Time) (status string, items []string, n int) {
	status = "ok"
	cs, err := s.store.ListChecks()
	if err != nil {
		return status, nil, 0
	}
	for _, c := range cs {
		if c.Paused || !checkHTTPS(c) || !checkOnControlPlane(c) {
			continue
		}
		st, err := s.store.CheckState(c.ID)
		if err != nil || st.Cert == nil {
			continue
		}
		n++
		v := newCheckCert(c, st.Cert, now)
		switch {
		case v.DaysLeft < 0:
			status = "fail"
			items = append(items, fmt.Sprintf("check %s (%s): certificate expired %d days ago", c.ID, c.Target, -v.DaysLeft))
		case v.Expiring:
			status = worse(status, "warn")
			items = append(items, fmt.Sprintf("check %s (%s): certificate expires in %d days", c.ID, c.Target, v.DaysLeft))
		case !v.Valid && !c.IgnoreTLS:
			status = worse(status, "warn")
			items = append(items, fmt.Sprintf("check %s (%s): %s", c.ID, c.Target, v.Error))
		}
	}
	return status, items, n
}
