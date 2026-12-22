package app

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Limits are the edge's limits for a web service's requests
// (deploy/jobs/edge.nomad.hcl): MaxBody caps a request's body (Caddy's
// request_body max_size: 413 above it), and the proxy's timeouts toward
// the service's instances (reverse_proxy transport http): DialTimeout to
// connect, ReadTimeout the longest wait for the next read from the
// service (its response headers or the next part of the body), and
// WriteTimeout the longest wait for the next write to it (the request's
// body). Empty values keep Caddy's defaults (no body limit, no read or
// write timeout) and the edge's own dial timeout (1s).
type Limits struct {
	MaxBody      string `json:"max_body,omitempty"`
	DialTimeout  string `json:"dial_timeout,omitempty"`
	ReadTimeout  string `json:"read_timeout,omitempty"`
	WriteTimeout string `json:"write_timeout,omitempty"`
}

// Bounds of the limits.
const (
	MinMaxBody      = 1 << 10  // 1 KiB
	MaxMaxBody      = 10 << 30 // 10 GiB
	MinDialTimeout  = 100 * time.Millisecond
	MaxDialTimeout  = time.Minute
	MinProxyTimeout = time.Second
	MaxProxyTimeout = 24 * time.Hour
	// DefaultDialTimeout is the edge's dial timeout without one: a dead
	// node black-holes TCP, so the edge gives up fast and retries another
	// instance.
	DefaultDialTimeout = "1s"
)

// sizeRe: a number and a unit; the units Caddy reads (go-humanize), SI
// (KB = 1000) or binary (KiB = 1024).
var sizeRe = regexp.MustCompile(`^([0-9]{1,12})\s*([kmgt]i?b|b)?$`)

var sizeUnits = map[string]struct {
	name string
	mult int64
}{
	"": {"B", 1}, "b": {"B", 1},
	"kb": {"KB", 1000}, "mb": {"MB", 1000 * 1000}, "gb": {"GB", 1000 * 1000 * 1000}, "tb": {"TB", 1000 * 1000 * 1000 * 1000},
	"kib": {"KiB", 1 << 10}, "mib": {"MiB", 1 << 20}, "gib": {"GiB", 1 << 30}, "tib": {"TiB", 1 << 40},
}

// ParseSize reads a size like 10MB or 512KiB: the bytes and the canonical
// spelling (the unit as Caddy writes it).
func ParseSize(s string) (int64, string, error) {
	m := sizeRe.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
	if m == nil {
		return 0, "", fmt.Errorf("%q is not a size (a number and KB, MB, GB, KiB, MiB or GiB)", s)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	u := sizeUnits[m[2]]
	if err != nil || n > MaxMaxBody/u.mult+1 {
		return 0, "", fmt.Errorf("%q is too large", s)
	}
	return n * u.mult, strconv.FormatInt(n, 10) + u.name, nil
}

// MaxBodyBytes is the body limit in bytes (0: none or invalid).
func (l *Limits) MaxBodyBytes() int64 {
	if l == nil || l.MaxBody == "" {
		return 0
	}
	n, _, _ := ParseSize(l.MaxBody)
	return n
}

// limitDuration parses a timeout (0 when empty or invalid).
func limitDuration(s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0
	}
	return d
}

// Edge is the limits as the edge gets them: "<max_body> <dial> <read>
// <write> <content-length>", each "-" when unset (one Consul meta value,
// flotila_limits), empty without limits; <content-length> is a regular
// expression matching a Content-Length above max_body (LargerThan).
// Every part is re-printed from its parsed value, so nothing of the input
// reaches the Caddyfile.
func (l *Limits) Edge() string {
	if l == nil {
		return ""
	}
	parts := []string{"-", "-", "-", "-", "-"}
	if n, s, err := ParseSize(l.MaxBody); err == nil && n > 0 {
		parts[0], parts[4] = s, LargerThan(n)
	}
	for i, v := range []string{l.DialTimeout, l.ReadTimeout, l.WriteTimeout} {
		if d := limitDuration(v); d > 0 {
			parts[i+1] = shortDuration(d)
		}
	}
	out := strings.Join(parts, " ")
	if out == "- - - - -" {
		return ""
	}
	return out
}

func (sv *Service) normalizeLimits() {
	l := sv.Limits
	if l == nil {
		return
	}
	l.MaxBody = strings.TrimSpace(l.MaxBody)
	if _, s, err := ParseSize(l.MaxBody); err == nil {
		l.MaxBody = s
	}
	for _, p := range []*string{&l.DialTimeout, &l.ReadTimeout, &l.WriteTimeout} {
		*p = strings.TrimSpace(*p)
		if d, err := time.ParseDuration(*p); err == nil && d > 0 {
			*p = shortDuration(d)
		}
	}
	if *l == (Limits{}) {
		sv.Limits = nil
	}
}

func (sv *Service) validateLimits(pre string) []error {
	l := sv.Limits
	if l == nil {
		return nil
	}
	pre += "limits: "
	var errs []error
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0 {
		errs = append(errs, errors.New(pre+"needs a web service with a domain"))
	}
	if l.MaxBody != "" {
		n, _, err := ParseSize(l.MaxBody)
		switch {
		case err != nil:
			errs = append(errs, errors.New(pre+"max_body: "+err.Error()))
		case n < MinMaxBody || n > MaxMaxBody:
			errs = append(errs, errors.New(pre+"max_body: 1KiB-10GiB"))
		}
	}
	check := func(name, v string, lo, hi time.Duration) {
		if v == "" {
			return
		}
		d, err := time.ParseDuration(v)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf(pre+"%s: %q is not a duration (e.g. 30s, 5m)", name, v))
		case d < lo || d > hi:
			errs = append(errs, fmt.Errorf(pre+"%s: %s-%s", name, shortDuration(lo), shortDuration(hi)))
		}
	}
	check("dial_timeout", l.DialTimeout, MinDialTimeout, MaxDialTimeout)
	check("read_timeout", l.ReadTimeout, MinProxyTimeout, MaxProxyTimeout)
	check("write_timeout", l.WriteTimeout, MinProxyTimeout, MaxProxyTimeout)
	return errs
}

// LargerThan is a regular expression matching the decimal numbers above
// n (leading zeros allowed, as Go's server reads a Content-Length): more
// digits, or as many with a higher digit after a common prefix. Only
// digits, \d, classes and groups: no braces or spaces for the Caddyfile.
func LargerThan(n int64) string {
	ds := strconv.FormatInt(n, 10)
	k := len(ds)
	alts := []string{"[1-9]" + strings.Repeat(`\d`, k) + `\d*`}
	for i := range k {
		c := ds[i]
		if c == '9' {
			continue
		}
		cls := "[" + string(c+1) + "-9]"
		if c == '8' {
			cls = "9"
		}
		alts = append(alts, ds[:i]+cls+strings.Repeat(`\d`, k-i-1))
	}
	return "^0*(?:" + strings.Join(alts, "|") + ")$"
}
