package app

import (
	"errors"
	"fmt"
	"html"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// BasicAuth is one user the edge asks for (HTTP basic auth) before it
// proxies to a service. Password is input only: the API stores and returns
// its bcrypt hash, which is what the edge checks.
type BasicAuth struct {
	User         string `json:"user"`
	Password     string `json:"password,omitempty"`
	PasswordHash string `json:"password_hash,omitempty"`
}

// Maintenance is a service's maintenance switch: while Enabled, the edge
// answers every request with a maintenance page (503, Retry-After) showing
// Message, except for clients in AllowIPs, which still reach the service.
type Maintenance struct {
	Enabled  bool     `json:"enabled"`
	Message  string   `json:"message,omitempty"`
	AllowIPs []string `json:"allow_ips,omitempty"`
}

// DefaultMaintenanceMessage is shown when a maintenance has no message.
const DefaultMaintenanceMessage = "We are doing some maintenance. Please try again in a few minutes."

// ErrorPageCodes are the statuses a service can have its own page for:
// the edge's answers when the service cannot be reached.
var ErrorPageCodes = []string{"502", "503", "504"}

// MaxPageMessage bounds a page message (characters). The edge gets it
// escaped (PageHTML) in one Consul meta value, which holds 512 bytes.
const (
	MaxPageMessage = 300
	pageHTMLMaxLen = 500
)

// PageHTML is a page message as the edge inserts it into its page: HTML
// escaped, with braces escaped too (Caddy would expand {placeholders}),
// line breaks as <br> and no quote or backslash, so it fits in a quoted
// Caddyfile string.
func PageHTML(msg string) string {
	msg = html.EscapeString(strings.ReplaceAll(strings.TrimSpace(msg), "\r\n", "\n"))
	return strings.NewReplacer("{", "&#123;", "}", "&#125;", "\\", "&#92;", "\n", "<br>", "\r", "", "\t", " ").Replace(msg)
}

// Edge limits. allow_ips and every user go into one Consul service meta
// value each (at most 512 bytes).
const (
	MaxAuthUsers    = 10
	MaxAllowIPs     = 30
	MaxRedirectFrom = 10
	allowIPsMaxLen  = 500
	minPasswordLen  = 8
	bcryptCost      = 10
)

var authUserRe = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,64}$`)

// HasEdgeRules reports whether the edge does more than proxy to the service.
func (sv *Service) HasEdgeRules() bool {
	return len(sv.BasicAuth) > 0 || len(sv.AllowIPs) > 0 || len(sv.RedirectFrom) > 0 ||
		sv.Maintenance != nil || len(sv.ErrorPages) > 0 || sv.RateLimit != nil || sv.SignIn != nil
}

// HashPasswords turns the basic auth passwords into bcrypt hashes. A user
// without a password or hash keeps the hash it had in old; a password that
// matches the old hash keeps it too, so re-sending the same password (e.g.
// from Terraform) does not change the job.
func (sv *Service) HashPasswords(old *Service) error {
	for i := range sv.BasicAuth {
		u := &sv.BasicAuth[i]
		var prev string
		if old != nil {
			for _, o := range old.BasicAuth {
				if o.User == u.User {
					prev = o.PasswordHash
				}
			}
		}
		switch {
		case u.Password != "":
			if len(u.Password) < minPasswordLen || len(u.Password) > 72 {
				return fmt.Errorf("service %s: basic_auth %s: the password needs %d to 72 characters", sv.Name, u.User, minPasswordLen)
			}
			if prev != "" && bcrypt.CompareHashAndPassword([]byte(prev), []byte(u.Password)) == nil {
				u.PasswordHash = prev
			} else {
				h, err := bcrypt.GenerateFromPassword([]byte(u.Password), bcryptCost)
				if err != nil {
					return err
				}
				u.PasswordHash = string(h)
			}
			u.Password = ""
		case u.PasswordHash == "":
			if prev == "" {
				return fmt.Errorf("service %s: basic_auth %s: a password is required", sv.Name, u.User)
			}
			u.PasswordHash = prev
		}
	}
	return nil
}

// normalizeEdge canonicalizes allow_ips (an address becomes /32 or /128)
// and lowercases redirect domains; invalid entries are left for validate.
func (sv *Service) normalizeEdge() {
	sv.AllowIPs = normalizeIPs(sv.AllowIPs)
	for i, d := range sv.RedirectFrom {
		sv.RedirectFrom[i] = strings.ToLower(strings.TrimSpace(d))
	}
	if m := sv.Maintenance; m != nil {
		m.Message = strings.TrimSpace(m.Message)
		m.AllowIPs = normalizeIPs(m.AllowIPs)
		if !m.Enabled && m.Message == "" && len(m.AllowIPs) == 0 {
			sv.Maintenance = nil
		}
	}
	for k, v := range sv.ErrorPages {
		if v = strings.TrimSpace(v); v == "" {
			delete(sv.ErrorPages, k)
		} else {
			sv.ErrorPages[k] = v
		}
	}
	if len(sv.ErrorPages) == 0 {
		sv.ErrorPages = nil
	}
	sv.normalizeHeaders()
	sv.normalizeCORS()
	sv.normalizeLimits()
	sv.normalizeCache()
	sv.normalizeGeo()
	if sv.ClientAuth != nil {
		sv.ClientAuth.normalize()
	}
	sv.normalizeRouteRules()
	if rl := sv.RateLimit; rl != nil {
		rl.Per = strings.TrimSpace(rl.Per)
		for i, p := range rl.Paths {
			rl.Paths[i] = strings.TrimSpace(p)
		}
		if d := rl.Window(); d > 0 {
			rl.Per = shortDuration(d)
		}
	}
}

// shortDuration writes 1m0s as 1m and 1h0m0s as 1h (Caddy reads both;
// the short one is what people write).
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}

func normalizeIPs(ips []string) []string {
	for i, s := range ips {
		s = strings.TrimSpace(s)
		if a, err := netip.ParseAddr(s); err == nil {
			s = netip.PrefixFrom(a, a.BitLen()).String()
		} else if p, err := netip.ParsePrefix(s); err == nil {
			s = p.Masked().String()
		}
		ips[i] = s
	}
	return ips
}

func (sv *Service) validateEdge(pre string) []error {
	if !sv.HasEdgeRules() {
		return nil
	}
	var errs []error
	if len(sv.BasicAuth)+len(sv.AllowIPs)+len(sv.RedirectFrom) > 0 &&
		(sv.Port == 0 || len(sv.Domains) == 0 && (!sv.Layer4() || len(sv.BasicAuth)+len(sv.RedirectFrom) > 0)) {
		errs = append(errs, errors.New(pre+"basic_auth, allow_ips and redirect_from need a domain (allow_ips: or a tcp_port or udp_port)"))
	}
	if len(sv.BasicAuth) > MaxAuthUsers {
		errs = append(errs, fmt.Errorf(pre+"basic_auth: at most %d users", MaxAuthUsers))
	}
	seen := map[string]bool{}
	for _, u := range sv.BasicAuth {
		if !authUserRe.MatchString(u.User) {
			errs = append(errs, fmt.Errorf(pre+"basic_auth: invalid user %q (letters, digits, . _ @ + -)", u.User))
		} else if seen[u.User] {
			errs = append(errs, fmt.Errorf(pre+"basic_auth: user %s twice", u.User))
		}
		seen[u.User] = true
		if u.Password != "" {
			errs = append(errs, errors.New(pre+"basic_auth: password not hashed")) // HashPasswords first
		} else if _, err := bcrypt.Cost([]byte(u.PasswordHash)); err != nil {
			errs = append(errs, fmt.Errorf(pre+"basic_auth %s: password_hash must be a bcrypt hash", u.User))
		}
	}
	if (sv.Maintenance != nil || len(sv.ErrorPages) > 0) && (sv.Port == 0 || len(sv.Domains) == 0) {
		errs = append(errs, errors.New(pre+"maintenance and error_pages need a domain"))
	}
	errs = append(errs, validateIPs(pre+"allow_ips", sv.AllowIPs)...)
	if m := sv.Maintenance; m != nil {
		errs = append(errs, validateIPs(pre+"maintenance: allow_ips", m.AllowIPs)...)
		errs = append(errs, validatePage(pre+"maintenance: message", m.Message)...)
	}
	for _, k := range slices.Sorted(maps.Keys(sv.ErrorPages)) {
		if !slices.Contains(ErrorPageCodes, k) {
			errs = append(errs, fmt.Errorf(pre+"error_pages: %q is not one of %s", k, strings.Join(ErrorPageCodes, ", ")))
			continue
		}
		errs = append(errs, validatePage(pre+"error_pages: "+k, sv.ErrorPages[k])...)
	}
	if len(sv.RedirectFrom) > MaxRedirectFrom {
		errs = append(errs, fmt.Errorf(pre+"redirect_from: at most %d domains", MaxRedirectFrom))
	}
	seen = map[string]bool{}
	for _, d := range sv.RedirectFrom {
		switch {
		case !domainRe.MatchString(d) || strings.HasPrefix(d, "*."):
			errs = append(errs, fmt.Errorf(pre+"redirect_from: invalid domain %q", d))
		case slices.Contains(sv.Domains, d):
			errs = append(errs, fmt.Errorf(pre+"redirect_from: %s is one of the service's domains", d))
		case seen[d]:
			errs = append(errs, fmt.Errorf(pre+"redirect_from: %s twice", d))
		}
		seen[d] = true
	}
	return errs
}

func validateIPs(pre string, ips []string) []error {
	var errs []error
	if len(ips) > MaxAllowIPs {
		errs = append(errs, fmt.Errorf(pre+": at most %d", MaxAllowIPs))
	}
	for _, s := range ips {
		if _, err := netip.ParsePrefix(s); err != nil {
			errs = append(errs, fmt.Errorf(pre+": %q is not an IP address or CIDR range", s))
		}
	}
	if n := len(strings.Join(ips, " ")); n > allowIPsMaxLen {
		errs = append(errs, fmt.Errorf(pre+": too long (%d characters, at most %d): use wider ranges", n, allowIPsMaxLen))
	}
	return errs
}

func validatePage(pre, msg string) []error {
	if n := utf8.RuneCountInString(msg); n > MaxPageMessage {
		return []error{fmt.Errorf(pre+": too long (%d characters, at most %d)", n, MaxPageMessage)}
	}
	if n := len(PageHTML(msg)); n > pageHTMLMaxLen {
		return []error{fmt.Errorf(pre+": too long once HTML escaped (%d bytes, at most %d): fewer special characters", n, pageHTMLMaxLen)}
	}
	return nil
}
