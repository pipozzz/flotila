package app

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// CORS has the edge answer cross-origin requests for a web service
// (deploy/jobs/edge.nomad.hcl): preflight OPTIONS requests are answered
// with 204 at the edge and never reach the app, other responses to an
// allowed origin get Access-Control-Allow-Origin (the request's origin
// echoed, or * for any) and the app's own Access-Control-* headers are
// replaced. Every response varies by Origin.
type CORS struct {
	// Origins: "https://app.example.com", "https://*.example.com" (one
	// label below the domain) or "*" alone (any origin).
	Origins []string `json:"origins"`
	// Methods allowed by a preflight (default GET, HEAD, POST, PUT, PATCH, DELETE).
	Methods []string `json:"methods,omitempty"`
	// Headers a request may send (default: whatever the preflight asks for).
	Headers []string `json:"headers,omitempty"`
	// Expose: response headers scripts may read.
	Expose []string `json:"expose,omitempty"`
	// Credentials: cookies and authorization (not with "*").
	Credentials bool `json:"credentials,omitempty"`
	// MaxAge: seconds a browser caches a preflight (0: 600, at most 86400).
	MaxAge int `json:"max_age,omitempty"`
}

// CORS limits. The origins go into the edge's service meta as one regular
// expression split over at most corsOriginKeys values of corsMetaValue
// bytes (Consul: 512 bytes a value, 64 keys a service; CORS takes at most
// seven of them), the methods, headers and exposed headers into one each.
const (
	MaxCORSOrigins     = 20
	maxCORSOrigin      = 200
	MaxCORSMethods     = 10
	MaxCORSHeaders     = 20
	DefaultCORSMaxAge  = 600
	maxCORSMaxAge      = 86400
	corsMetaValue      = 500
	corsOriginKeys     = 2
	corsWildcardRegexp = `[a-z0-9-]+\.`
)

// DefaultCORSMethods are allowed when Methods is empty.
var DefaultCORSMethods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}

// corsOriginRe: a scheme, a lowercase host (an optional "*." first label)
// and an optional port, nothing a Caddyfile or a regular expression reads
// as syntax beyond the dots, which OriginRegexp escapes.
var corsOriginRe = regexp.MustCompile(`^https?://(\*\.)?([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]*[a-z0-9])?(:[0-9]{1,5})?$`)

var corsMethodRe = regexp.MustCompile(`^[A-Z]{1,20}$`)

// AnyOrigin reports whether every origin is allowed.
func (c *CORS) AnyOrigin() bool { return len(c.Origins) == 1 && c.Origins[0] == "*" }

// OriginPatterns are the origins as regular expression alternatives:
// dots escaped, "*." as one label of letters, digits and dashes.
func (c *CORS) OriginPatterns() []string {
	var out []string
	for _, o := range c.Origins {
		if o == "*" {
			continue
		}
		wild := false
		if s, h, ok := strings.Cut(o, "://*."); ok {
			o, wild = s+"://"+h, true
		}
		p := regexp.QuoteMeta(o)
		if wild {
			s, h, _ := strings.Cut(p, "://")
			p = s + "://" + corsWildcardRegexp + h
		}
		out = append(out, p)
	}
	return out
}

// OriginChunks splits the alternatives over values of at most
// corsMetaValue bytes (joined with |; the edge joins the values again).
func (c *CORS) OriginChunks() []string {
	var out []string
	cur := ""
	for _, p := range c.OriginPatterns() {
		switch {
		case cur == "":
			cur = p
		case len(cur)+1+len(p) <= corsMetaValue:
			cur += "|" + p
		default:
			out, cur = append(out, cur), p
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// AllowedMethods are the methods a preflight allows.
func (c *CORS) AllowedMethods() []string {
	if len(c.Methods) == 0 {
		return DefaultCORSMethods
	}
	return c.Methods
}

// Age is the preflight cache time in seconds.
func (c *CORS) Age() int {
	if c.MaxAge == 0 {
		return DefaultCORSMaxAge
	}
	return c.MaxAge
}

// Allows reports whether the edge echoes origin (the same matching as the
// edge's regular expression).
func (c *CORS) Allows(origin string) bool {
	if c.AnyOrigin() {
		return true
	}
	ps := c.OriginPatterns()
	if len(ps) == 0 {
		return false
	}
	return regexp.MustCompile(`^(?:` + strings.Join(ps, "|") + `)$`).MatchString(origin)
}

func (sv *Service) normalizeCORS() {
	c := sv.CORS
	if c == nil {
		return
	}
	for i, o := range c.Origins {
		c.Origins[i] = strings.TrimRight(strings.ToLower(strings.TrimSpace(o)), "/")
	}
	c.Origins = slices.DeleteFunc(c.Origins, func(o string) bool { return o == "" })
	c.Origins = compactKeepOrder(c.Origins)
	for i, m := range c.Methods {
		c.Methods[i] = strings.ToUpper(strings.TrimSpace(m))
	}
	c.Methods = compactKeepOrder(slices.DeleteFunc(c.Methods, func(s string) bool { return s == "" }))
	canon := func(l []string) []string {
		for i, h := range l {
			if h = strings.TrimSpace(h); respHeaderRe.MatchString(h) {
				h = http.CanonicalHeaderKey(h)
			}
			l[i] = h
		}
		l = compactKeepOrder(slices.DeleteFunc(l, func(s string) bool { return s == "" }))
		if len(l) == 0 {
			return nil
		}
		return l
	}
	c.Headers, c.Expose = canon(c.Headers), canon(c.Expose)
	if len(c.Methods) == 0 {
		c.Methods = nil
	}
}

// compactKeepOrder drops repeated entries, keeping the first.
func compactKeepOrder(l []string) []string {
	var out []string
	for _, s := range l {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func (sv *Service) validateCORS(pre string) []error {
	c := sv.CORS
	if c == nil {
		return nil
	}
	pre += "cors: "
	var errs []error
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0 {
		errs = append(errs, errors.New(pre+"needs a web service with a domain"))
	}
	switch {
	case len(c.Origins) == 0:
		errs = append(errs, errors.New(pre+"origins: at least one (\"*\" for any)"))
	case len(c.Origins) > MaxCORSOrigins:
		errs = append(errs, fmt.Errorf(pre+"origins: at most %d", MaxCORSOrigins))
	case slices.Contains(c.Origins, "*") && len(c.Origins) > 1:
		errs = append(errs, errors.New(pre+"origins: \"*\" allows any origin and goes alone"))
	}
	for _, o := range c.Origins {
		switch {
		case o == "*":
		case len(o) > maxCORSOrigin:
			errs = append(errs, fmt.Errorf(pre+"origin %.40q…: at most %d characters", o, maxCORSOrigin))
		case !corsOriginRe.MatchString(o):
			errs = append(errs, fmt.Errorf(pre+"origin %q: like https://app.example.com, https://*.example.com or http://localhost:3000 (scheme and host, no path)", o))
		case strings.Count(o, "*") == 1 && strings.Count(strings.SplitN(o, "://*.", 2)[1], ".") == 0:
			errs = append(errs, fmt.Errorf(pre+"origin %q: a wildcard needs a domain with a dot below it (https://*.example.com)", o))
		}
	}
	if c.Credentials && c.AnyOrigin() {
		errs = append(errs, errors.New(pre+"credentials cannot be allowed for any origin (\"*\"): list the origins"))
	}
	if len(c.OriginChunks()) > corsOriginKeys {
		errs = append(errs, fmt.Errorf(pre+"origins: too long together (at most about %d characters)", corsOriginKeys*corsMetaValue))
	}
	if len(c.Methods) > MaxCORSMethods {
		errs = append(errs, fmt.Errorf(pre+"methods: at most %d", MaxCORSMethods))
	}
	for _, m := range c.Methods {
		if !corsMethodRe.MatchString(m) {
			errs = append(errs, fmt.Errorf(pre+"method %q: a method name like GET (letters only)", m))
		}
	}
	names := func(what string, l []string) {
		if len(l) > MaxCORSHeaders {
			errs = append(errs, fmt.Errorf(pre+"%s: at most %d", what, MaxCORSHeaders))
		}
		for _, h := range l {
			if !respHeaderRe.MatchString(h) {
				errs = append(errs, fmt.Errorf(pre+"%s: %q is not a header name (letters, digits and dashes, at most 64)", what, h))
			}
		}
		if n := len(strings.Join(l, ", ")); n > corsMetaValue {
			errs = append(errs, fmt.Errorf(pre+"%s: too long (%d characters, at most %d)", what, n, corsMetaValue))
		}
	}
	names("headers", c.Headers)
	names("expose", c.Expose)
	if c.MaxAge < 0 || c.MaxAge > maxCORSMaxAge {
		errs = append(errs, fmt.Errorf(pre+"max_age: 0-%d seconds (0: %d)", maxCORSMaxAge, DefaultCORSMaxAge))
	}
	// The edge owns these headers while cors is on.
	if h := sv.Headers; h != nil {
		for _, k := range append(slices.Sorted(maps.Keys(h.Set)), h.Remove...) {
			if strings.HasPrefix(k, "Access-Control-") || k == "Vary" {
				errs = append(errs, fmt.Errorf(pre+"headers: %s is set by cors", k))
			}
		}
	}
	return errs
}
