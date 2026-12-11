package app

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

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
	return len(sv.BasicAuth) > 0 || len(sv.AllowIPs) > 0 || len(sv.RedirectFrom) > 0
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
	for i, s := range sv.AllowIPs {
		s = strings.TrimSpace(s)
		if a, err := netip.ParseAddr(s); err == nil {
			s = netip.PrefixFrom(a, a.BitLen()).String()
		} else if p, err := netip.ParsePrefix(s); err == nil {
			s = p.Masked().String()
		}
		sv.AllowIPs[i] = s
	}
	for i, d := range sv.RedirectFrom {
		sv.RedirectFrom[i] = strings.ToLower(strings.TrimSpace(d))
	}
}

func (sv *Service) validateEdge(pre string) []error {
	if !sv.HasEdgeRules() {
		return nil
	}
	var errs []error
	if sv.Port == 0 || len(sv.Domains) == 0 && (sv.TCPPort == 0 || len(sv.BasicAuth)+len(sv.RedirectFrom) > 0) {
		errs = append(errs, errors.New(pre+"basic_auth, allow_ips and redirect_from need a domain (allow_ips: or a tcp_port)"))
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
	if len(sv.AllowIPs) > MaxAllowIPs {
		errs = append(errs, fmt.Errorf(pre+"allow_ips: at most %d", MaxAllowIPs))
	}
	for _, s := range sv.AllowIPs {
		if _, err := netip.ParsePrefix(s); err != nil {
			errs = append(errs, fmt.Errorf(pre+"allow_ips: %q is not an IP address or CIDR range", s))
		}
	}
	if n := len(strings.Join(sv.AllowIPs, " ")); n > allowIPsMaxLen {
		errs = append(errs, fmt.Errorf(pre+"allow_ips: too long (%d characters, at most %d): use wider ranges", n, allowIPsMaxLen))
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
