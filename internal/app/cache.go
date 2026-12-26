package app

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Cache is a web service's HTTP cache at the edge (deploy/jobs/edge.nomad.hcl,
// the cache-handler module): GET and HEAD responses kept in memory on each
// edge node and answered without the service. Only requests without a
// Cookie, Authorization, Range or Upgrade header (and not asking for an
// event stream) use it, outside the Exclude paths; a response is kept as
// long as its Cache-Control allows (s-maxage, max-age, Expires), TTL when
// it says nothing, and never with no-store, private or Set-Cookie. Each
// deploy starts with an empty cache (the key carries a version of the
// rendered job, render.AppJob).
type Cache struct {
	Enabled bool `json:"enabled"`
	// TTL is how long a response without its own freshness is kept
	// (1s-7d, default 5m).
	TTL string `json:"ttl,omitempty"`
	// Exclude: path patterns never cached (an exact path, or * at the
	// start or end: /api/*, *.json), matched on the request's path.
	Exclude []string `json:"exclude,omitempty"`
}

// Bounds of the cache.
const (
	DefaultCacheTTL = "5m"
	MinCacheTTL     = time.Second
	MaxCacheTTL     = 7 * 24 * time.Hour
	maxCacheExclude = 10
	// CacheMaxObject is the largest response the edge keeps (bigger ones
	// pass through uncached); the edge's store holds a fixed number of
	// entries (the edge job's cache_mb x 8), so this bounds its memory.
	CacheMaxObject = 128 << 10
)

// On: the cache is turned on.
func (c *Cache) On() bool { return c != nil && c.Enabled }

// TTLDuration is the default time to live (DefaultCacheTTL when unset or
// invalid).
func (c *Cache) TTLDuration() time.Duration {
	if c != nil && c.TTL != "" {
		if d, err := parseCacheTTL(c.TTL); err == nil && d > 0 {
			return d
		}
	}
	d, _ := time.ParseDuration(DefaultCacheTTL)
	return d
}

// parseCacheTTL reads a Go duration or a number of days ("7d").
func parseCacheTTL(s string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok && n != "" && !strings.ContainsAny(n, "hms") {
		d, err := time.ParseDuration(n + "h")
		return d * 24, err
	}
	return time.ParseDuration(s)
}

// Edge is the cache as the edge gets it in the service meta flotila_cache:
// "<ttl> <version>" (the ttl re-printed from its parsed value, version a
// hex digest of the rendered job), empty while off.
func (c *Cache) Edge(version string) string {
	if !c.On() {
		return ""
	}
	return shortDuration(c.TTLDuration()) + " " + version
}

// ExcludeList is the excluded paths as the edge gets them
// (flotila_cache_exclude, space-separated).
func (c *Cache) ExcludeList() string {
	if !c.On() {
		return ""
	}
	return strings.Join(c.Exclude, " ")
}

func (sv *Service) normalizeCache() {
	c := sv.Cache
	if c == nil {
		return
	}
	c.TTL = strings.TrimSpace(c.TTL)
	if d, err := parseCacheTTL(c.TTL); err == nil && d > 0 {
		c.TTL = shortDuration(d)
	}
	var ex []string
	for _, p := range c.Exclude {
		if p = strings.TrimSpace(p); p != "" {
			ex = append(ex, p)
		}
	}
	c.Exclude = ex
	if !c.Enabled && c.TTL == "" && len(c.Exclude) == 0 {
		sv.Cache = nil
	}
}

func (sv *Service) validateCache(pre string) []error {
	c := sv.Cache
	if c == nil {
		return nil
	}
	pre += "cache: "
	var errs []error
	if c.Enabled && (sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0) {
		errs = append(errs, errors.New(pre+"needs a web service with a domain"))
	}
	if c.Enabled && sv.ClientAuth != nil {
		// Responses may depend on the client's certificate, which the key
		// does not carry.
		errs = append(errs, errors.New(pre+"not with client_auth: responses may depend on the client certificate"))
	}
	if c.TTL != "" {
		d, err := parseCacheTTL(c.TTL)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf(pre+"ttl: %q is not a duration (e.g. 30s, 5m, 1h, 7d)", c.TTL))
		case d < MinCacheTTL || d > MaxCacheTTL || d != d.Truncate(time.Second):
			errs = append(errs, errors.New(pre+"ttl: whole seconds, 1s-7d"))
		}
	}
	if len(c.Exclude) > maxCacheExclude {
		errs = append(errs, fmt.Errorf(pre+"exclude: at most %d", maxCacheExclude))
	}
	if len(strings.Join(c.Exclude, " ")) > 500 {
		errs = append(errs, errors.New(pre+"exclude: at most 500 characters together"))
	}
	for _, p := range c.Exclude {
		if !ratePathRe.MatchString(p) || strings.Contains(strings.Trim(p, "*"), "*") {
			errs = append(errs, fmt.Errorf(pre+"exclude: %q is not a path pattern (/api/*, /login, *.json)", p))
		}
	}
	return errs
}
