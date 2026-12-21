package app

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Path redirects and rewrites at the edge (deploy/jobs/edge.nomad.hcl):
// a web service's Redirects answer matching requests with a redirect
// before they reach the app, its Rewrites change the path the app gets.
// Both run inside the service's route (path routing aware: a request
// only meets the rules of the service its domain and path go to), after
// the access rules (IP allowlist, rate limit, WAF, sign-in, basic auth)
// and before strip_prefix and the proxy: redirects first (the first
// matching one answers), then the rewrites in order (each one sees the
// path the ones before it left). From and To are paths as the client
// sends them, the service's path prefix included.
//
// The shape is the one of a static site's redirects (source.static,
// StaticRedirect: from, to, code), served by the site's own Caddy inside
// the container; these run at the edge for any web service and may carry
// the rest a prefix matched into the target ({path}).

// EdgeRedirect sends requests for a path (or below a prefix ending in *)
// elsewhere: To is a path or an http(s) URL; {path} in it is what the *
// matched. Code: 301 (default), 302, 307 or 308.
type EdgeRedirect struct {
	From string `json:"from"`
	To   string `json:"to"`
	Code int    `json:"code,omitempty"`
}

// EdgeRewrite changes a request's path (From as in EdgeRedirect) to To,
// a path ({path} as in EdgeRedirect), before the app gets it. The query
// string is kept.
type EdgeRewrite struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Limits. The rules go into the edge's service meta as space-separated
// tokens packed into values of routeRuleValue bytes, at most routeRuleKeys
// values for redirects and rewrites together (Consul: 64 keys a service,
// 512 bytes a value).
const (
	MaxRouteRules  = 100
	maxRuleFrom    = 200
	maxRuleTo      = 300
	routeRuleValue = 500
	routeRuleKeys  = 6
	// PathPlaceholder in a rule's To is the rest a prefix matched.
	PathPlaceholder = "{path}"
)

var (
	// ruleFromRe: a path of URL path characters without % (the edge
	// matches the decoded path), quotes, backslashes, braces or spaces;
	// an optional * at the end makes it a prefix.
	ruleFromRe = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()+,;=:@/-]*\*?$`)
	// redirectToRe: a path or an http(s) URL (host and port), then URL
	// characters without quotes, backslashes, braces, spaces or > (the
	// meta separator). {path} is taken out before the check.
	redirectToRe = regexp.MustCompile(`^(/|https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/|$))[A-Za-z0-9._~!$&'()*+,;=:@%/?#-]*$`)
	// rewriteToRe: a path without a query, % or *.
	rewriteToRe = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()+,;=:@/-]*$`)
)

// RulePattern is the regular expression the edge matches a rule's From
// with (case-insensitive like path routing): the path itself, or a
// prefix whose rest is group 1.
func RulePattern(from string) string {
	if p, ok := strings.CutSuffix(from, "*"); ok {
		return "(?i)^" + regexp.QuoteMeta(p) + "(.*)$"
	}
	return "(?i)^" + regexp.QuoteMeta(from) + "$"
}

// RouteRuleChunks are the edge's meta values: redirect tokens
// "<n>><code>><pattern>><to>" and rewrite tokens "<n>><pattern>><to>"
// (n numbers the rules for unique matcher names), space-separated in
// values of at most routeRuleValue bytes.
func (sv *Service) RouteRuleChunks() (redirects, rewrites []string) {
	var rd, rw []string
	for i, r := range sv.Redirects {
		rd = append(rd, strconv.Itoa(i)+">"+strconv.Itoa(r.Code)+">"+RulePattern(r.From)+">"+r.To)
	}
	for i, r := range sv.Rewrites {
		rw = append(rw, strconv.Itoa(i)+">"+RulePattern(r.From)+">"+r.To)
	}
	return packTokens(rd), packTokens(rw)
}

// packTokens joins tokens with spaces into values of at most
// routeRuleValue bytes (a longer token gets a value of its own; validate
// refuses those).
func packTokens(toks []string) []string {
	var out []string
	cur := ""
	for _, t := range toks {
		switch {
		case cur == "":
			cur = t
		case len(cur)+1+len(t) <= routeRuleValue:
			cur += " " + t
		default:
			out, cur = append(out, cur), t
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func (sv *Service) normalizeRouteRules() {
	for i := range sv.Redirects {
		r := &sv.Redirects[i]
		r.From, r.To = strings.TrimSpace(r.From), strings.TrimSpace(r.To)
		if r.Code == 0 {
			r.Code = 301
		}
	}
	for i := range sv.Rewrites {
		r := &sv.Rewrites[i]
		r.From, r.To = strings.TrimSpace(r.From), strings.TrimSpace(r.To)
	}
	if len(sv.Redirects) == 0 {
		sv.Redirects = nil
	}
	if len(sv.Rewrites) == 0 {
		sv.Rewrites = nil
	}
}

func (sv *Service) validateRouteRules(pre string) []error {
	if len(sv.Redirects) == 0 && len(sv.Rewrites) == 0 {
		return nil
	}
	var errs []error
	if sv.Port == 0 || len(sv.Domains) == 0 || sv.TCPPort != 0 {
		errs = append(errs, errors.New(pre+"redirects and rewrites need a web service with a domain"))
	}
	if n := len(sv.Redirects) + len(sv.Rewrites); n > MaxRouteRules {
		errs = append(errs, fmt.Errorf(pre+"at most %d redirects and rewrites together (%d)", MaxRouteRules, n))
	}
	from := func(what, f string) bool {
		var err error
		switch {
		case len(f) > maxRuleFrom:
			err = fmt.Errorf("at most %d characters", maxRuleFrom)
		case !ruleFromRe.MatchString(f):
			err = errors.New("a path like /old or a prefix like /blog/* (URL path characters, no %, quotes, braces or spaces; * only at the end)")
		case strings.HasPrefix(strings.ToLower(f+"/"), "/_flotila/"):
			err = errors.New("/_flotila is the edge's own")
		case sv.Path != "" && !underPath(f, sv.Path):
			err = fmt.Errorf("the service gets only %s and below: start from with it", sv.Path)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: from %q: %w", what, f, err))
		}
		return err == nil
	}
	to := func(what, f, t string, re *regexp.Regexp, hint string) {
		rest := strings.Replace(t, PathPlaceholder, "", 1)
		switch {
		case t == "":
			errs = append(errs, fmt.Errorf("%s: to: required", what))
		case len(t) > maxRuleTo:
			errs = append(errs, fmt.Errorf("%s: to: at most %d characters", what, maxRuleTo))
		case !re.MatchString(rest) || (rest == "" && t == PathPlaceholder):
			errs = append(errs, fmt.Errorf("%s: to %q: %s (braces only as %s, once)", what, t, hint, PathPlaceholder))
		case rest != t && !strings.HasSuffix(f, "*"):
			errs = append(errs, fmt.Errorf("%s: to: %s needs a from ending in * (it is what the * matched)", what, PathPlaceholder))
		}
	}
	seen := map[string]bool{}
	for i, r := range sv.Redirects {
		what := fmt.Sprintf("%sredirects[%d]", pre, i)
		if from(what, r.From) {
			if k := strings.ToLower(r.From); seen[k] {
				errs = append(errs, fmt.Errorf("%s: from %s is an earlier redirect's (the first one answers)", what, r.From))
			} else {
				seen[k] = true
			}
		}
		to(what, r.From, r.To, redirectToRe, "a path like /new or an http(s):// URL")
		if r.Code != 301 && r.Code != 302 && r.Code != 307 && r.Code != 308 {
			errs = append(errs, fmt.Errorf("%s: code: 301, 302, 307 or 308", what))
		}
		if !strings.HasSuffix(r.From, "*") && strings.EqualFold(r.From, r.To) {
			errs = append(errs, fmt.Errorf("%s: redirects %s to itself", what, r.From))
		}
	}
	seen = map[string]bool{}
	for i, r := range sv.Rewrites {
		what := fmt.Sprintf("%srewrites[%d]", pre, i)
		if from(what, r.From) {
			if k := strings.ToLower(r.From); seen[k] {
				errs = append(errs, fmt.Errorf("%s: from %s is an earlier rewrite's", what, r.From))
			} else {
				seen[k] = true
			}
		}
		to(what, r.From, r.To, rewriteToRe, "a path like /new (no query, % or *)")
	}
	rd, rw := sv.RouteRuleChunks()
	for _, c := range append(rd, rw...) {
		if len(c) > routeRuleValue {
			errs = append(errs, fmt.Errorf(pre+"redirects and rewrites: a rule is too long (%d bytes encoded, at most %d)", len(c), routeRuleValue))
		}
	}
	if len(rd)+len(rw) > routeRuleKeys {
		errs = append(errs, fmt.Errorf(pre+"redirects and rewrites: too long together (at most about %d characters)", routeRuleKeys*routeRuleValue))
	}
	return errs
}

// underPath reports whether a rule's From can match below the service's
// path prefix (case-insensitive, at a segment boundary).
func underPath(from, prefix string) bool {
	f, p := strings.ToLower(strings.TrimSuffix(from, "*")), strings.ToLower(prefix)
	rest, ok := strings.CutPrefix(f, p)
	return ok && (rest == "" || rest[0] == '/')
}
