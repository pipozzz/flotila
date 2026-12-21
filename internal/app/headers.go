package app

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Headers are response headers the edge sets on or removes from a
// service's responses (deploy/jobs/edge.nomad.hcl, Caddy's header
// directive, applied as the response is written so the app's own values
// are replaced). Security adds a preset of common security headers, which
// the app's own headers and Set override and Remove drops.
type Headers struct {
	Set      map[string]string `json:"set,omitempty"`
	Remove   []string          `json:"remove,omitempty"`
	Security *SecurityHeaders  `json:"security,omitempty"`
}

// SecurityHeaders is the security preset: Strict-Transport-Security with
// HSTSMaxAge (seconds, default a year), X-Content-Type-Options: nosniff,
// Referrer-Policy and X-Frame-Options. The edge sets each only when the
// app did not send it. An empty preset ({}) takes the defaults.
type SecurityHeaders struct {
	HSTSMaxAge        int    `json:"hsts_max_age,omitempty"`
	IncludeSubdomains bool   `json:"include_subdomains,omitempty"`
	FrameOptions      string `json:"frame_options,omitempty"`   // DENY | SAMEORIGIN (default)
	ReferrerPolicy    string `json:"referrer_policy,omitempty"` // default strict-origin-when-cross-origin
}

// Header limits. Every set header goes into its own Consul service meta
// value (512 bytes at most, 64 keys per service), the removed names into
// one.
const (
	MaxHeaders          = 20
	maxHeaderValue      = 400
	maxHeaderRemoveLen  = 500
	DefaultHSTSMaxAge   = 31536000
	maxHSTSMaxAge       = 2 * DefaultHSTSMaxAge
	defaultFrameOptions = "SAMEORIGIN"
	defaultReferrer     = "strict-origin-when-cross-origin"
)

// respHeaderRe: letters, digits and dashes (a subset of the RFC's token
// characters that cannot be Caddyfile syntax).
var respHeaderRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

// headerValueRe: printable ASCII without what a quoted Caddyfile string
// would read as syntax (" and \) or as a placeholder ({ and }, which
// could expand the edge's environment).
var headerValueRe = regexp.MustCompile(`^[ !#-\[\]-z|~]*$`)

// hopHeaders cannot be set or removed: hop-by-hop headers and the ones
// the edge itself owns for the response to be correct.
var hopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection",
	"Te", "Trailer", "Transfer-Encoding", "Upgrade", "Content-Length", "Content-Encoding", "Date"}

// ReferrerPolicies are the values Referrer-Policy takes.
var ReferrerPolicies = []string{"no-referrer", "no-referrer-when-downgrade", "origin", "origin-when-cross-origin",
	"same-origin", "strict-origin", "strict-origin-when-cross-origin", "unsafe-url"}

// Preset is the security preset's headers (nil without one).
func (h *Headers) Preset() map[string]string {
	s := h.Security
	if s == nil {
		return nil
	}
	age := s.HSTSMaxAge
	if age == 0 {
		age = DefaultHSTSMaxAge
	}
	hsts := "max-age=" + strconv.Itoa(age)
	if s.IncludeSubdomains {
		hsts += "; includeSubDomains"
	}
	fo, rp := s.FrameOptions, s.ReferrerPolicy
	if fo == "" {
		fo = defaultFrameOptions
	}
	if rp == "" {
		rp = defaultReferrer
	}
	return map[string]string{"Strict-Transport-Security": hsts, "X-Content-Type-Options": "nosniff",
		"Referrer-Policy": rp, "X-Frame-Options": fo}
}

// HeaderOp is one header operation of the edge: Op "" sets Name to Value,
// "?" sets it only when the response has none (the preset), "-" removes it.
type HeaderOp struct {
	Op, Name, Value string
}

// Ops are the edge's operations for the headers, sorted by name: Set,
// then the preset's headers that Set and Remove leave, then Remove.
func (h *Headers) Ops() []HeaderOp {
	if h == nil {
		return nil
	}
	var ops []HeaderOp
	for _, k := range slices.Sorted(maps.Keys(h.Set)) {
		ops = append(ops, HeaderOp{Name: k, Value: h.Set[k]})
	}
	pre := h.Preset()
	for _, k := range slices.Sorted(maps.Keys(pre)) {
		if _, ok := h.Set[k]; !ok && !slices.Contains(h.Remove, k) {
			ops = append(ops, HeaderOp{Op: "?", Name: k, Value: pre[k]})
		}
	}
	for _, k := range h.Remove {
		ops = append(ops, HeaderOp{Op: "-", Name: k})
	}
	return ops
}

func (sv *Service) normalizeHeaders() {
	h := sv.Headers
	if h == nil {
		return
	}
	if len(h.Set) > 0 {
		set := make(map[string]string, len(h.Set))
		for k, v := range h.Set {
			k = strings.TrimSpace(k)
			if respHeaderRe.MatchString(k) {
				k = http.CanonicalHeaderKey(k)
			}
			set[k] = strings.TrimSpace(v)
		}
		h.Set = set
	} else {
		h.Set = nil
	}
	for i, k := range h.Remove {
		if k = strings.TrimSpace(k); respHeaderRe.MatchString(k) {
			k = http.CanonicalHeaderKey(k)
		}
		h.Remove[i] = k
	}
	slices.Sort(h.Remove)
	h.Remove = slices.Compact(h.Remove)
	if len(h.Remove) == 0 {
		h.Remove = nil
	}
	if s := h.Security; s != nil {
		s.FrameOptions = strings.ToUpper(strings.TrimSpace(s.FrameOptions))
		s.ReferrerPolicy = strings.ToLower(strings.TrimSpace(s.ReferrerPolicy))
	}
	if h.Set == nil && h.Remove == nil && h.Security == nil {
		sv.Headers = nil
	}
}

func (sv *Service) validateHeaders(pre string) []error {
	h := sv.Headers
	if h == nil {
		return nil
	}
	pre += "headers: "
	var errs []error
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0 {
		errs = append(errs, errors.New(pre+"needs a web service with a domain"))
	}
	if n := len(h.Set) + len(h.Remove); n > MaxHeaders {
		errs = append(errs, fmt.Errorf(pre+"at most %d headers set and removed together", MaxHeaders))
	}
	name := func(what, k string) bool {
		switch {
		case !respHeaderRe.MatchString(k):
			errs = append(errs, fmt.Errorf(pre+"%s: %q is not a header name (letters, digits and dashes, at most 64)", what, k))
		case slices.Contains(hopHeaders, k):
			errs = append(errs, fmt.Errorf(pre+"%s: %s cannot be changed at the edge", what, k))
		case strings.HasPrefix(k, "X-Flotila-"):
			errs = append(errs, fmt.Errorf(pre+"%s: X-Flotila- headers are flotila's own", what))
		default:
			return true
		}
		return false
	}
	for _, k := range slices.Sorted(maps.Keys(h.Set)) {
		v := h.Set[k]
		if !name("set", k) {
			continue
		}
		switch {
		case k == "Set-Cookie":
			errs = append(errs, errors.New(pre+"set: Set-Cookie cannot be set at the edge (remove is allowed)"))
		case v == "":
			errs = append(errs, fmt.Errorf(pre+"set: %s: a value is required (use remove to drop a header)", k))
		case len(v) > maxHeaderValue:
			errs = append(errs, fmt.Errorf(pre+"set: %s: the value is too long (%d bytes, at most %d)", k, len(v), maxHeaderValue))
		case !headerValueRe.MatchString(v):
			errs = append(errs, fmt.Errorf(pre+"set: %s: the value may only have printable ASCII characters without \" \\ { }", k))
		}
		if slices.Contains(h.Remove, k) {
			errs = append(errs, fmt.Errorf(pre+"%s is both set and removed", k))
		}
	}
	for _, k := range h.Remove {
		name("remove", k)
	}
	if n := len(strings.Join(h.Remove, " ")); n > maxHeaderRemoveLen {
		errs = append(errs, fmt.Errorf(pre+"remove: too long (%d characters, at most %d)", n, maxHeaderRemoveLen))
	}
	if s := h.Security; s != nil {
		if s.HSTSMaxAge < 0 || s.HSTSMaxAge > maxHSTSMaxAge {
			errs = append(errs, fmt.Errorf(pre+"security: hsts_max_age: 0-%d seconds (0: a year)", maxHSTSMaxAge))
		}
		if s.FrameOptions != "" && s.FrameOptions != "DENY" && s.FrameOptions != "SAMEORIGIN" {
			errs = append(errs, errors.New(pre+"security: frame_options: DENY or SAMEORIGIN"))
		}
		if s.ReferrerPolicy != "" && !slices.Contains(ReferrerPolicies, s.ReferrerPolicy) {
			errs = append(errs, fmt.Errorf(pre+"security: referrer_policy: one of %s", strings.Join(ReferrerPolicies, ", ")))
		}
	}
	return errs
}
