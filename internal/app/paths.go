package app

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Path routing: a web service's Path (a prefix like /api) shares its
// domains with other services, of the same app or of other apps of the
// same project. The edge sends a request to the service with the longest
// prefix it matches (the prefix itself or below it: /api and /api/...)
// and the rest to the service without a path. StripPrefix removes the
// prefix before the request reaches the service (/api/users → /users).

// MaxPathLen bounds a service's path (it goes into Consul service meta
// and the edge's Caddyfile).
const MaxPathLen = 100

// routePathRe: segments of letters, digits and . _ ~ -, nothing the Caddyfile
// or a path matcher reads as syntax (no spaces, braces, quotes, *, %).
var routePathRe = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)

// normalizePath trims the path; "/" is the same as none.
func (sv *Service) normalizePath() {
	sv.Path = strings.TrimSpace(sv.Path)
	if sv.Path == "/" {
		sv.Path = ""
	}
	if sv.Path == "" {
		sv.StripPrefix = false
	}
}

func (sv *Service) validatePath(pre string) []error {
	if sv.Path == "" {
		return nil
	}
	var errs []error
	switch {
	case len(sv.Path) > MaxPathLen:
		errs = append(errs, fmt.Errorf(pre+"path: at most %d characters", MaxPathLen))
	case !routePathRe.MatchString(sv.Path):
		errs = append(errs, fmt.Errorf(pre+"path %q: a prefix like /api (starts with /, no trailing /; letters, digits and . _ ~ - between the slashes)", sv.Path))
	case slices.ContainsFunc(strings.Split(sv.Path, "/"), func(s string) bool { return s == "." || s == ".." }):
		errs = append(errs, fmt.Errorf(pre+"path %q: no . or .. segments", sv.Path))
	case strings.HasPrefix(strings.ToLower(sv.Path+"/"), "/_flotila/"):
		errs = append(errs, errors.New(pre+"path: /_flotila is the edge's own (sign-in)"))
	}
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0 {
		errs = append(errs, errors.New(pre+"path needs domains (a web service)"))
	}
	// Sign-in, sleeping and the edge's request metrics are per domain: on a
	// shared domain they cannot tell the services apart.
	if sv.SignIn != nil {
		errs = append(errs, errors.New(pre+"sign_in works per domain: put it on the domain's service without a path"))
	}
	if sv.SleepAfter != "" {
		errs = append(errs, errors.New(pre+"sleep_after works per domain (requests are counted and the service woken by host): not with a path"))
	}
	if sv.SLO != nil {
		errs = append(errs, errors.New(pre+"slo is measured per domain at the edge: not with a path"))
	}
	if sv.Autoscale != nil && sv.Autoscale.RPS > 0 {
		errs = append(errs, errors.New(pre+"autoscale: requests_per_second is counted per domain at the edge: not with a path"))
	}
	if len(sv.RedirectFrom) > 0 {
		errs = append(errs, errors.New(pre+"redirect_from sends a whole domain to the service's first domain: put it on the service without a path"))
	}
	return errs
}

// Route is one place the edge sends requests: a domain and a path prefix
// ("" = the rest of the domain).
type Route struct {
	Domain string
	Path   string
}

// Key identifies a route for conflicts (path matching is case-insensitive
// at the edge).
func (r Route) Key() string { return r.Domain + strings.ToLower(r.Path) }

func (r Route) String() string {
	if r.Path == "" {
		return r.Domain
	}
	return r.Domain + r.Path
}

// Routes lists the service's routes: one per domain at its path.
func (sv *Service) Routes() []Route {
	var out []Route
	for _, d := range sv.Domains {
		out = append(out, Route{d, sv.Path})
	}
	return out
}

// Routes lists every route of the app's services.
func (a *App) Routes() []Route {
	var out []Route
	for i := range a.Services {
		out = append(out, a.Services[i].Routes()...)
	}
	return out
}

// RedirectDomains lists the app's redirect_from domains (whole sites).
func (a *App) RedirectDomains() []string {
	var out []string
	for _, sv := range a.Services {
		out = append(out, sv.RedirectFrom...)
	}
	return out
}

// validateRoutes: within the app, a domain and path once, and a redirect
// domain is nobody's domain.
func (a *App) validateRoutes() []error {
	var errs []error
	seen := map[string]string{}
	domains := map[string]bool{}
	for _, sv := range a.Services {
		for _, r := range sv.Routes() {
			if o, ok := seen[r.Key()]; ok {
				errs = append(errs, fmt.Errorf("service %s: %s is service %s's already (give one of them another path)", sv.Name, r, o))
			}
			seen[r.Key()] = sv.Name
			domains[r.Domain] = true
		}
	}
	for _, sv := range a.Services {
		for _, d := range sv.RedirectFrom {
			if domains[d] {
				errs = append(errs, fmt.Errorf("service %s: redirect_from: %s is a domain of the app", sv.Name, d))
			}
		}
	}
	return errs
}
