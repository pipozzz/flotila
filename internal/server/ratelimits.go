package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// API rate limits: a token bucket per credential (a browser session, an
// API token, a CI trust rule's tokens, a deploy hook) and class of
// request, and one per client address for the routes without sign-in
// (login, hooks, badges, status pages, pings). The limits are requests
// per minute per class in flotila/rate-limits (admin; missing = the
// default, 0 = no limit); a bucket holds one minute's worth, so a client
// may burst up to the limit and then gets limit/60 requests a second.
// Buckets are per replica, in memory: with N replicas behind the edge a
// client may get up to N times the limit. The root token, dev mode and
// in-process calls (s.internal, environment copies, IaC) are never
// limited; MCP tool calls count as the caller's requests. A refusal is a
// 429 with Retry-After, counted in flotila_api_rate_limited_total and
// written to the audit log once a minute per credential and class.

const (
	rateLimitPath     = "flotila/rate-limits"
	rateLimitTTL      = 30 * time.Second
	rateLimitMin      = 10
	rateLimitMax      = 100000
	rateLimitLogEvery = time.Minute
	rateBucketsMax    = 20000 // bound memory under a spray of addresses
	rateRecentMax     = 20
)

// rateClasses: read (GET), write (other methods), exec (terminals, file
// copy, proxies, the SQL console) and auth (routes without sign-in, per
// client address; also failed authentication).
var rateClasses = []string{"read", "write", "exec", "auth"}

var rateDefaults = map[string]int{"read": 1200, "write": 300, "exec": 300, "auth": 300}

// rateLimits: requests per minute by class (0 = no limit).
type rateLimits map[string]int

func readRateLimits(items map[string]string) rateLimits {
	out := rateLimits{}
	for _, c := range rateClasses {
		out[c] = rateDefaults[c]
		if v, ok := items[c]; ok {
			if n, err := strconv.Atoi(v); err == nil && validRate(n) {
				out[c] = n
			}
		}
	}
	return out
}

func validRate(n int) bool { return n == 0 || (n >= rateLimitMin && n <= rateLimitMax) }

type rateBucket struct {
	tokens float64
	at     time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
	logged  map[string]time.Time // credential/class -> last audit entry
	recent  []rateRefusal        // the latest refusals on this replica

	polMu sync.Mutex
	polAt time.Time
	pol   rateLimits
	// now: the clock (tests).
	now func() time.Time
}

// rateRefusal is one refused credential, shown on the Users page.
type rateRefusal struct {
	Credential string    `json:"credential"`
	Class      string    `json:"class"`
	At         time.Time `json:"at"`
	Count      int       `json:"count"`
}

func (l *rateLimiter) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

// take spends one request of key's bucket under limit per minute. When
// none is left it returns how long until one is.
func (l *rateLimiter) take(key string, limit int) (bool, time.Duration) {
	if limit <= 0 {
		return true, 0
	}
	now := l.clock()
	perSec := float64(limit) / 60
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = map[string]*rateBucket{}
	}
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= rateBucketsMax {
			l.pruneLocked(now)
		}
		b = &rateBucket{tokens: float64(limit), at: now}
		l.buckets[key] = b
	} else {
		b.tokens = math.Min(float64(limit), b.tokens+now.Sub(b.at).Seconds()*perSec)
		b.at = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	return false, time.Duration((1 - b.tokens) / perSec * float64(time.Second))
}

// pruneLocked drops buckets idle for a minute or more (full again at any
// limit); if that frees nothing, all of them.
func (l *rateLimiter) pruneLocked(now time.Time) {
	for k, b := range l.buckets {
		if now.Sub(b.at) >= time.Minute {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) >= rateBucketsMax {
		l.buckets = map[string]*rateBucket{}
	}
}

// refused records a refusal; it reports whether to write an audit entry
// (once per rateLimitLogEvery per credential and class).
func (l *rateLimiter) refused(cred, class string) bool {
	now := l.clock()
	l.mu.Lock()
	defer l.mu.Unlock()
	i := slices.IndexFunc(l.recent, func(e rateRefusal) bool { return e.Credential == cred && e.Class == class })
	if i >= 0 {
		e := l.recent[i]
		e.At, e.Count = now, e.Count+1
		l.recent = append(slices.Delete(l.recent, i, i+1), e)
	} else {
		l.recent = append(l.recent, rateRefusal{Credential: cred, Class: class, At: now, Count: 1})
		if len(l.recent) > rateRecentMax {
			l.recent = l.recent[len(l.recent)-rateRecentMax:]
		}
	}
	if l.logged == nil {
		l.logged = map[string]time.Time{}
	}
	k := cred + "\x00" + class
	if last, ok := l.logged[k]; ok && now.Sub(last) < rateLimitLogEvery {
		return false
	}
	if len(l.logged) > rateBucketsMax {
		l.logged = map[string]time.Time{}
	}
	l.logged[k] = now
	return true
}

func (l *rateLimiter) recentRefusals() []rateRefusal {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := append([]rateRefusal{}, l.recent...) // [] in JSON, never null
	slices.Reverse(out)
	return out
}

// rateLimits: the policy, cached rateLimitTTL per replica.
func (s *Server) rateLimits() rateLimits {
	l := &s.rates
	l.polMu.Lock()
	defer l.polMu.Unlock()
	if l.pol != nil && time.Since(l.polAt) < rateLimitTTL {
		return l.pol
	}
	if s.store == nil {
		l.pol = readRateLimits(nil)
		return l.pol
	}
	l.polAt = time.Now()
	v, err := s.store.GetVar("default", rateLimitPath)
	if err != nil {
		if l.pol == nil {
			l.pol = readRateLimits(nil) // the defaults until it can be read
		}
		return l.pol
	}
	l.pol = readRateLimits(v)
	return l.pol
}

// internalCtx marks a request made in-process (s.internal): not limited.
type internalCtx struct{}

// rateClass is the class of an authenticated request.
func rateClass(r *http.Request) string {
	p := r.URL.Path
	if isWebsocket(r) {
		return "exec"
	}
	if strings.HasPrefix(p, "/api/apps/") || strings.HasPrefix(p, "/api/addons/") {
		for _, suf := range []string{"/exec", "/files", "/files/stat", "/proxy"} {
			if strings.HasSuffix(p, suf) {
				return "exec"
			}
		}
		if strings.HasPrefix(p, "/api/addons/") && strings.HasSuffix(p, "/query") { // the SQL console
			return "exec"
		}
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return "read"
	}
	return "write"
}

// credential names what a request's bucket belongs to ("" = exempt).
func (id identity) credential() string {
	switch id.Via {
	case "root", "open", "":
		return ""
	}
	if id.cred != "" {
		return id.cred
	}
	if strings.Contains(id.Name, ":") { // ci:<project>/<rule>, hook:<app>/<name>
		return id.Name
	}
	return id.Via + ":" + id.Name
}

// limitIdentity checks an authenticated request against its credential's
// bucket. false: answered 429.
func (s *Server) limitIdentity(w http.ResponseWriter, r *http.Request, id identity) bool {
	if r.Context().Value(internalCtx{}) != nil {
		return true
	}
	cred := id.credential()
	if cred == "" {
		return true
	}
	return s.limit(w, r, id.Name, cred, rateClass(r))
}

// limitAddr checks a request of a route without sign-in against its
// client address's bucket.
func (s *Server) limitAddr(w http.ResponseWriter, r *http.Request) bool {
	if r.Context().Value(internalCtx{}) != nil {
		return true
	}
	a := s.requestAddr(r)
	addr := "unknown"
	if a.IsValid() {
		addr = a.String()
	}
	return s.limit(w, r, "", "ip:"+addr, "auth")
}

// open wraps a route without sign-in in the address blocks and the
// per-address limit.
func (s *Server) open(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.refuseBlocked(w, r) || !s.limitAddr(w, r) {
			return
		}
		h(w, r)
	}
}

func (s *Server) limit(w http.ResponseWriter, r *http.Request, user, cred, class string) bool {
	lim := s.rateLimits()[class]
	ok, wait := s.rates.take(class+"\x00"+cred, lim)
	if ok {
		return true
	}
	secs := max(1, int(math.Ceil(wait.Seconds())))
	cp.rateLimited.Inc(class)
	if s.rates.refused(cred, class) {
		who := cmp.Or(user, cred)
		slog.Warn("audit", "user", who, "method", "RATE-LIMIT", "credential", cred, "class", class, "path", r.URL.Path)
		s.audit(who, "RATE-LIMIT", r, http.StatusTooManyRequests,
			fmt.Sprintf("%s over the %s limit of %d requests a minute (this replica)", cred, class, lim))
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	httpErr(w, http.StatusTooManyRequests, fmt.Errorf("rate limit: more than %d %s requests a minute; retry in %d s", lim, class, secs))
	return false
}

// withInternal marks a context as an in-process call.
func withInternal(ctx context.Context) context.Context {
	return context.WithValue(ctx, internalCtx{}, true)
}

// ---- API ----

type rateLimitsView struct {
	Limits   rateLimits    `json:"limits"`
	Defaults rateLimits    `json:"defaults"`
	Custom   []string      `json:"custom"`
	Recent   []rateRefusal `json:"recent"`
}

func (s *Server) rateLimitsView(items map[string]string) rateLimitsView {
	v := rateLimitsView{Limits: readRateLimits(items), Defaults: readRateLimits(nil), Custom: []string{}, Recent: s.rates.recentRefusals()}
	for _, c := range rateClasses {
		if _, ok := items[c]; ok {
			v.Custom = append(v.Custom, c)
		}
	}
	return v
}

// GET /api/rate-limits (admin): the limits, the defaults, which are set,
// and this replica's latest refusals.
func (s *Server) getRateLimits(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.GetVar("default", rateLimitPath)
	if err != nil {
		items = nil // not set yet: the defaults
	}
	writeJSON(w, s.rateLimitsView(items))
}

// PUT /api/rate-limits {"read","write","exec","auth"} (admin): requests
// per minute; a class left out takes the default, 0 = no limit.
func (s *Server) putRateLimits(w http.ResponseWriter, r *http.Request) {
	var body map[string]*int
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	items := map[string]string{}
	var errs []error
	for k, v := range body {
		if !slices.Contains(rateClasses, k) {
			errs = append(errs, fmt.Errorf("%s: not a class (read, write, exec, auth)", k))
			continue
		}
		if v == nil {
			continue
		}
		if !validRate(*v) {
			errs = append(errs, fmt.Errorf("%s: 0 (no limit) or %d-%d requests a minute", k, rateLimitMin, rateLimitMax))
			continue
		}
		items[k] = strconv.Itoa(*v)
	}
	if err := errors.Join(errs...); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutVar("default", rateLimitPath, items); err != nil {
		httpErr(w, 500, err)
		return
	}
	pol := readRateLimits(items)
	s.rates.polMu.Lock()
	s.rates.pol, s.rates.polAt = pol, time.Now()
	s.rates.polMu.Unlock()
	addAuditNote(r, fmt.Sprintf("read %d, write %d, exec %d, auth %d a minute", pol["read"], pol["write"], pol["exec"], pol["auth"]))
	writeJSON(w, s.rateLimitsView(items))
}
