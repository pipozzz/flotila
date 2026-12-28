package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The apps domain (flotila/apps-domain): a domain of the cluster, for
// example apps.example.com, under which every web service without a
// domain of its own can get one, <name>-<env>-<project>.<apps domain>.
// One wildcard DNS record *.<apps domain> points at the edge; the edge
// gets a certificate per name through ACME HTTP-01 as for any domain.
// The names belong to the cluster: no TXT claim is needed, the first app
// to use a name has it, and no project may claim the apps domain.

// AutoDomain, as a service's domain in a create or update, asks for the
// generated name under the apps domain.
const AutoDomain = "auto"

// AppsDomain is the cluster's setting.
type AppsDomain struct {
	Domain string    `json:"domain"` // "" = off
	Since  time.Time `json:"since,omitzero"`
	By     string    `json:"by,omitempty"`
}

// NormalizeAppsDomain lowercases and trims a domain.
func NormalizeAppsDomain(d string) string {
	return strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), "*."), ".")
}

// ValidateAppsDomain: a domain of at least two labels with room for a
// 63-character label under it.
func ValidateAppsDomain(d string) error {
	if d == "" {
		return nil
	}
	if !domainRe.MatchString(d) || len(d) > 253-64 {
		return fmt.Errorf("apps domain %q: a domain such as apps.example.com", d)
	}
	return nil
}

// UnderAppsDomain: d (a name or *.name) is the apps domain or below it.
func UnderAppsDomain(appsDomain, d string) bool {
	if appsDomain == "" {
		return false
	}
	base := strings.TrimPrefix(d, "*.")
	return base == appsDomain || strings.HasSuffix(base, "."+appsDomain)
}

// AppsDomainName checks a name an app wants under the apps domain: one
// label directly below it (the wildcard record covers only those).
func AppsDomainName(appsDomain, d string) error {
	if !UnderAppsDomain(appsDomain, d) {
		return nil
	}
	label, ok := strings.CutSuffix(d, "."+appsDomain)
	if !ok || label == "" || strings.HasPrefix(d, "*.") || strings.Contains(label, ".") {
		return fmt.Errorf("%s: under the apps domain %s only names of one label, such as myapp.%s", d, appsDomain, appsDomain)
	}
	return nil
}

// maxLabel is DNS's limit on one label.
const maxLabel = 63

// AppsDomainLabel is the generated label of a service: <name>-<env>-<project>
// (an app without a project: its name), the service's name first when it is
// not "web". Lowercase letters, digits and dashes; longer than 63
// characters it is cut and ends with a hash of the whole.
func AppsDomainLabel(project, env, name, service string) string {
	parts := []string{}
	if service != "" && service != "web" {
		parts = append(parts, service)
	}
	parts = append(parts, name, env, project)
	var b strings.Builder
	for _, p := range parts {
		p = labelChars(p)
		if p == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteString(p)
	}
	l := b.String()
	if l == "" {
		l = "app"
	}
	if len(l) <= maxLabel {
		return l
	}
	return shortLabel(l, l)
}

// AppsDomainAlt is the label to use when AppsDomainLabel's is taken by
// another app: cut to leave room and ending with a hash of the app's ID
// and service, so it is the same on every save.
func AppsDomainAlt(label, id, service string) string {
	return shortLabel(label, id+"/"+service)
}

// shortLabel: l cut to fit with -<8 hex of seed's hash>.
func shortLabel(l, seed string) string {
	sum := sha256.Sum256([]byte(seed))
	h := hex.EncodeToString(sum[:4])
	keep := min(len(l), maxLabel-len(h)-1)
	return strings.TrimRight(l[:keep], "-") + "-" + h
}

// labelChars maps s to [a-z0-9-] with single dashes, none at the ends.
func labelChars(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			dash = true
		}
	}
	return b.String()
}

// ErrNoAppsDomain: "auto" without an apps domain.
var ErrNoAppsDomain = errors.New(`domain "auto" needs the cluster's apps domain (Edge page, or PUT /api/cluster/apps-domain)`)

// AutoDomainsNamed is the app with a stand-in name for each "auto" domain,
// to validate one whose names are not worked out yet (a plan).
func (a *App) AutoDomainsNamed() *App {
	if !a.HasAutoDomain() {
		return a
	}
	c := *a
	c.Services = slices.Clone(a.Services)
	for i := range c.Services {
		sv := &c.Services[i]
		sv.Domains = slices.Clone(sv.Domains)
		for j, d := range sv.Domains {
			if strings.EqualFold(strings.TrimSpace(d), AutoDomain) {
				sv.Domains[j] = "auto-" + sv.Name + ".example.com"
			}
		}
	}
	return &c
}

// HasAutoDomain: some service asks for the generated name.
func (a *App) HasAutoDomain() bool {
	for _, sv := range a.Services {
		for _, d := range sv.Domains {
			if strings.EqualFold(strings.TrimSpace(d), AutoDomain) {
				return true
			}
		}
	}
	return false
}
