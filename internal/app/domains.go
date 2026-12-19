package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Custom domain verification: with DomainSettings.Require on, an app's
// domains (and redirect_from, and a project's previews.domain) must be
// covered by a verified DomainClaim of its project, proven by a DNS TXT
// record, or lie under one of the cluster's FreeSuffixes. Domains an app
// already has are kept (grandfathered), so turning it on breaks nothing.

// ChallengePrefix is the label of the TXT record that proves a claim:
// _flotila-challenge.<domain> (for *.<domain> too: wildcards are proven
// at their apex).
const ChallengePrefix = "_flotila-challenge."

// ChallengeValuePrefix starts the TXT record's value.
const ChallengeValuePrefix = "flotila-verification="

// Claim states.
const (
	ClaimPending  = "pending"
	ClaimVerified = "verified"
)

// DomainSettings is the cluster's policy (flotila/domain-settings).
type DomainSettings struct {
	Require      bool      `json:"require"`
	FreeSuffixes []string  `json:"free_suffixes,omitempty"` // domains equal to or under these need no claim
	Since        time.Time `json:"since,omitzero"`          // when Require was turned on
	By           string    `json:"by,omitempty"`
}

// Normalize lowercases and sorts the suffixes.
func (s *DomainSettings) Normalize() {
	for i, x := range s.FreeSuffixes {
		s.FreeSuffixes[i] = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(x)), ".")
	}
	slices.Sort(s.FreeSuffixes)
	s.FreeSuffixes = slices.Compact(s.FreeSuffixes)
}

// Validate checks the suffixes.
func (s *DomainSettings) Validate() error {
	if len(s.FreeSuffixes) > 20 {
		return errors.New("free_suffixes: at most 20")
	}
	for _, x := range s.FreeSuffixes {
		if !domainRe.MatchString(x) {
			return fmt.Errorf("free_suffixes: invalid domain %q", x)
		}
	}
	return nil
}

// Free: d (a domain or *.domain) needs no claim.
func (s *DomainSettings) Free(d string) bool {
	base := strings.TrimPrefix(d, "*.")
	for _, x := range s.FreeSuffixes {
		if base == x || strings.HasSuffix(base, "."+x) {
			return true
		}
	}
	return false
}

// DomainClaim is a project's claim on a domain (example.com covers just
// that name) or on a wildcard (*.example.com covers every name below
// example.com, not example.com itself).
type DomainClaim struct {
	Domain        string    `json:"domain"`
	Token         string    `json:"token,omitempty"` // the TXT value is ChallengeValuePrefix + Token
	Status        string    `json:"status"`
	Grandfathered bool      `json:"grandfathered,omitempty"` // in use when verification was turned on
	Created       time.Time `json:"created"`
	CreatedBy     string    `json:"created_by,omitempty"`
	Verified      time.Time `json:"verified,omitzero"`
	Checked       time.Time `json:"checked,omitzero"` // the last lookup
	Error         string    `json:"error,omitempty"`  // what the last lookup found instead
}

// NormalizeClaimDomain lowercases and trims a claim's domain.
func NormalizeClaimDomain(d string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
}

// ValidClaimDomain: a domain or *.domain.
func ValidClaimDomain(d string) bool {
	return domainRe.MatchString(strings.TrimPrefix(d, "*."))
}

// ChallengeName is the TXT record that proves a claim on d.
func ChallengeName(d string) string {
	return ChallengePrefix + strings.TrimPrefix(d, "*.")
}

// ChallengeValue is the value the record must have.
func (c *DomainClaim) ChallengeValue() string {
	if c.Token == "" {
		return ""
	}
	return ChallengeValuePrefix + c.Token
}

// specificity of c for d: 0 when c does not cover d; an exact claim
// beats any wildcard, a longer wildcard beats a shorter one.
func (c *DomainClaim) specificity(d string) int {
	if c.Status != ClaimVerified {
		return 0
	}
	if c.Domain == d {
		return 1 << 20
	}
	base, ok := strings.CutPrefix(c.Domain, "*.")
	if !ok {
		return 0
	}
	t := strings.TrimPrefix(d, "*.")
	if strings.HasSuffix(t, "."+base) || (strings.HasPrefix(d, "*.") && t == base) {
		return len(base)
	}
	return 0
}

// Covers: c is verified and covers d.
func (c *DomainClaim) Covers(d string) bool { return c.specificity(d) > 0 }

// DomainOwners are the projects whose verified claims cover d most
// specifically (none: no claim covers it; more than one: grandfathered
// duplicates). A project's wildcard yields to another's narrower claim.
func DomainOwners(claims map[string][]DomainClaim, d string) []string {
	best, owners := 0, []string(nil)
	for p, cs := range claims {
		for i := range cs {
			switch sp := cs[i].specificity(d); {
			case sp == 0 || sp < best:
			case sp > best:
				best, owners = sp, []string{p}
			case !slices.Contains(owners, p):
				owners = append(owners, p)
			}
		}
	}
	slices.Sort(owners)
	return owners
}

// AppDomains are the names an app asks the edge to serve: its services'
// domains and redirect_from.
func (a *App) AppDomains() []string {
	var out []string
	for _, sv := range a.Services {
		out = append(out, sv.Domains...)
		out = append(out, sv.RedirectFrom...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// UnverifiedDomains lists the names in want that project may not use:
// not free, not kept from had, and not owned by project.
func UnverifiedDomains(s *DomainSettings, claims map[string][]DomainClaim, project string, want, had []string) []string {
	if s == nil || !s.Require {
		return nil
	}
	var out []string
	for _, d := range want {
		if s.Free(d) || slices.Contains(had, d) || slices.Contains(DomainOwners(claims, d), project) {
			continue
		}
		out = append(out, d)
	}
	return out
}
