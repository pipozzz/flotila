package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// RateLimit limits the requests of each client IP to a service's
// domains at the edge (deploy/jobs/edge.nomad.hcl, caddy-ratelimit): at
// most Requests per Per, optionally only on Paths; over it the edge
// answers 429 with Retry-After. The client IP respects TRUSTED_PROXIES.
// Each edge node counts on its own.
type RateLimit struct {
	Requests int      `json:"requests"`
	Per      string   `json:"per"` // a duration, 1s-24h
	Paths    []string `json:"paths,omitempty"`
}

const (
	maxRateRequests = 1000000
	maxRatePaths    = 10
)

// ratePathRe: a Caddy path pattern (an exact path, or * at the start or
// end), nothing the Caddyfile would read as syntax.
var ratePathRe = regexp.MustCompile(`^(\*|/)[A-Za-z0-9._~!$&'()+,;=:@%/*-]{0,199}$`)

// Window is Per as a duration (0 when invalid).
func (rl *RateLimit) Window() time.Duration {
	d, err := time.ParseDuration(rl.Per)
	if err != nil {
		return 0
	}
	return d
}

func (sv *Service) validateRateLimit(pre string) []error {
	rl := sv.RateLimit
	if rl == nil {
		return nil
	}
	pre += "rate_limit: "
	var errs []error
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0 {
		errs = append(errs, errors.New(pre+"needs a web service with a domain"))
	}
	if rl.Requests < 1 || rl.Requests > maxRateRequests {
		errs = append(errs, fmt.Errorf(pre+"requests: 1-%d", maxRateRequests))
	}
	if d := rl.Window(); d < time.Second || d > 24*time.Hour || d != d.Truncate(time.Second) {
		errs = append(errs, errors.New(pre+"per: a duration of whole seconds, 1s-24h (e.g. 10s, 1m, 1h)"))
	}
	if len(rl.Paths) > maxRatePaths {
		errs = append(errs, fmt.Errorf(pre+"paths: at most %d", maxRatePaths))
	}
	if len(strings.Join(rl.Paths, " ")) > 500 {
		errs = append(errs, errors.New(pre+"paths: at most 500 characters together"))
	}
	for _, p := range rl.Paths {
		if !ratePathRe.MatchString(p) || strings.Contains(strings.Trim(p, "*"), "*") {
			errs = append(errs, fmt.Errorf(pre+"paths: %q is not a path pattern (/api/*, /login, *.php)", p))
		}
	}
	return errs
}
