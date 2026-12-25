package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// API token expiry and the unused token report.
//
// A token may get an expiry at creation (expires_in or expires_at); after
// it, the token is refused with 401 like a revoked one. The cluster's
// maximum lifetime (flotila/token-policy: max_days) makes an expiry
// required for new tokens and caps it; tokens made before it was set keep
// theirs (or none). The notify loop announces token_expiring 7 days and 1
// day before and token_expired, to the owner and to channels.
//
// Each use records last_used on the token's record at most once an hour
// (per replica, check-and-set so a revoked token is not written back);
// admins list tokens idle for a number of days (created, if never used).

const (
	tokenPolicyPath  = "flotila/token-policy"
	tokenTouchEvery  = time.Hour
	tokenMinLifetime = time.Hour
	tokenMaxDaysCap  = 3650
)

// tokenMaxDays is the cluster's maximum token lifetime in days (0: none).
func (s *Server) tokenMaxDays() int {
	v, err := s.store.GetVar("default", tokenPolicyPath)
	if err != nil || v == nil {
		return 0
	}
	n, err := strconv.Atoi(v["max_days"])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// GET /api/tokens/settings (anyone signed in: the create form shows it)
func (s *Server) getTokenSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"max_days": s.tokenMaxDays()})
}

// PUT /api/tokens/settings {"max_days"} (admin; 0 removes the maximum)
func (s *Server) putTokenSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		MaxDays int `json:"max_days"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.MaxDays < 0 || body.MaxDays > tokenMaxDaysCap {
		httpErr(w, 422, fmt.Errorf("max_days: 0 (no maximum) to %d", tokenMaxDaysCap))
		return
	}
	items := map[string]string{}
	if body.MaxDays > 0 {
		items["max_days"] = strconv.Itoa(body.MaxDays)
	}
	if err := s.store.PutVar("default", tokenPolicyPath, items); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.getTokenSettings(w, r)
}

// tokenExpiry turns a create request's expires_in / expires_at into the
// token's expiry, checked against the cluster's maximum (maxDays > 0:
// required, at most that far).
func tokenExpiry(in string, at time.Time, maxDays int, now time.Time) (time.Time, error) {
	var exp time.Time
	switch {
	case in != "" && !at.IsZero():
		return time.Time{}, errors.New("expires_in or expires_at, not both")
	case in != "":
		d, err := auth.ParseLifetime(in)
		if err != nil {
			return time.Time{}, fmt.Errorf("expires_in: %w", err)
		}
		exp = now.Add(d)
	case !at.IsZero():
		exp = at.UTC()
	}
	if exp.IsZero() {
		if maxDays > 0 {
			return time.Time{}, fmt.Errorf("an expiry is required (expires_in, at most %dd): the cluster limits tokens to %d days", maxDays, maxDays)
		}
		return time.Time{}, nil
	}
	if exp.Sub(now) < tokenMinLifetime {
		return time.Time{}, errors.New("the expiry must be at least an hour from now")
	}
	if maxDays > 0 && exp.Sub(now) > time.Duration(maxDays)*24*time.Hour+time.Minute {
		return time.Time{}, fmt.Errorf("the expiry is past the cluster's maximum token lifetime of %d days", maxDays)
	}
	return exp.Truncate(time.Second), nil
}

// expiryWithin: a token made by an expiring token expires no later than
// it (none given inherits the caller's expiry).
func expiryWithin(exp, parent time.Time) (time.Time, error) {
	if parent.IsZero() {
		return exp, nil
	}
	if exp.IsZero() {
		return parent, nil
	}
	if exp.After(parent) {
		return time.Time{}, fmt.Errorf("the expiry is past the calling token's own (%s); a token it makes must not outlive it", parent.UTC().Format(time.RFC3339))
	}
	return exp, nil
}

// touchToken records a token's use, at most once an hour per token and
// replica, in the background.
func (s *Server) touchToken(user string, rec *auth.Token, now time.Time) {
	if now.Sub(rec.LastUsed) < tokenTouchEvery {
		return
	}
	k := user + "/" + rec.ID
	if last, ok := s.tokenUse.Load(k); ok && now.Sub(last.(time.Time)) < tokenTouchEvery {
		return
	}
	s.tokenUse.Store(k, now)
	go func() {
		if s.writable() != nil {
			return
		}
		if err := s.store.TouchToken(user, rec.ID, now.UTC().Truncate(time.Second)); err != nil {
			slog.Debug("token: last use not recorded", "user", user, "token", rec.ID, "err", err)
		}
	}()
}

type unusedToken struct {
	store.UserToken
	IdleDays int  `json:"idle_days"`
	Expired  bool `json:"expired,omitempty"`
}

// GET /api/tokens/unused?days=30 (admin): every user's tokens not used for
// that many days (counted from creation when never used).
func (s *Server) unusedTokens(w http.ResponseWriter, r *http.Request) {
	days := 30
	if q := r.URL.Query().Get("days"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 0 || n > 3650 {
			httpErr(w, 422, errors.New("days: 0-3650"))
			return
		}
		days = n
	}
	all, err := s.store.AllTokens()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, unusedOf(all, days, time.Now()))
}

func unusedOf(all []store.UserToken, days int, now time.Time) []unusedToken {
	out := []unusedToken{}
	for _, t := range all {
		idle := now.Sub(t.IdleSince())
		if idle < time.Duration(days)*24*time.Hour {
			continue
		}
		out = append(out, unusedToken{UserToken: t, IdleDays: int(idle / (24 * time.Hour)), Expired: t.Expired(now)})
	}
	return out
}

// Warnings before a token expires: the key suffix and how long before.
var tokenWarnings = []struct {
	key    string
	before time.Duration
	text   string
}{
	{"expiring-7d", 7 * 24 * time.Hour, "in 7 days"},
	{"expiring-1d", 24 * time.Hour, "in a day"},
}

// tokenEvents: token_expiring when a warning time passed since from,
// token_expired when the expiry did. Keyed per token and step, so each
// fires once.
func (s *Server) tokenEvents(from time.Time) []event {
	all, err := s.store.AllTokens()
	if err != nil {
		return nil
	}
	return tokenEventsOf(all, from, time.Now())
}

func tokenEventsOf(all []store.UserToken, from, now time.Time) []event {
	var out []event
	for _, t := range all {
		if t.ExpiresAt.IsZero() {
			continue
		}
		exp := t.ExpiresAt
		if !exp.After(now) {
			if !exp.Before(from) {
				out = append(out, event{Key: "token/" + t.ID + "/expired", Event: "token_expired", Name: t.User, Time: exp, owner: t.User,
					Detail: fmt.Sprintf("API token %q of %s expired at %s and is refused now; create a new one if it is still needed.", t.Name, t.User, exp.Format(time.RFC3339))})
			}
			continue
		}
		for _, wn := range tokenWarnings {
			at := exp.Add(-wn.before)
			// Not for a token made inside the window (a 3-day token gets
			// only the 1-day notice), nor twice.
			if at.After(now) || at.Before(from) || at.Before(t.Created) {
				continue
			}
			out = append(out, event{Key: "token/" + t.ID + "/" + wn.key, Event: "token_expiring", Name: t.User, Time: at, owner: t.User,
				Detail: fmt.Sprintf("API token %q of %s expires %s (%s); create a new one and revoke this one.", t.Name, t.User, wn.text, exp.Format(time.RFC3339))})
		}
	}
	return out
}

// nilTime: a zero time as JSON null.
func nilTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

// tokenAllowIPs checks a new allowlist. A token with an allowlist only
// makes tokens inside it: none given inherits the caller's.
func (s *Server) tokenAllowIPs(r *http.Request, in []string) ([]string, error) {
	allow, err := normalizeAllowIPs(in)
	if err != nil {
		return nil, err
	}
	parent := who(r).allowIPs
	if len(parent) == 0 {
		return allow, nil
	}
	if len(allow) == 0 {
		return parent, nil
	}
	if !allowWithin(allow, parent) {
		return nil, fmt.Errorf("allow_ips: the calling token is limited to %s; a token it makes must stay inside", strings.Join(parent, ", "))
	}
	return allow, nil
}

// allowWithin: every range of child lies inside a range of parent.
func allowWithin(child, parent []string) bool {
	ps := parsePrefixes(strings.Join(parent, " "))
	for _, c := range parsePrefixes(strings.Join(child, " ")) {
		if !slices.ContainsFunc(ps, func(p netip.Prefix) bool {
			return p.Addr().BitLen() == c.Addr().BitLen() && p.Bits() <= c.Bits() && p.Contains(c.Addr())
		}) {
			return false
		}
	}
	return true
}

// PATCH /api/me/tokens/{id} and /api/users/{name}/tokens/{id}
// {"allow_ips": [...]} changes a token's allowlist ([] removes it);
// {"scopes": [...], "projects": [...]} narrows what it may do, never
// widening it (tokenusage.go).
func (s *Server) patchToken(w http.ResponseWriter, r *http.Request) {
	user, ok := s.tokenOwner(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !auth.ValidTokenID(id) {
		httpErr(w, 404, errors.New("no such token"))
		return
	}
	var body struct {
		AllowIPs *[]string `json:"allow_ips"`
		Scopes   *[]string `json:"scopes"`
		Projects *[]string `json:"projects"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if body.AllowIPs == nil && body.Scopes == nil && body.Projects == nil {
		httpErr(w, 422, errors.New(`want {"allow_ips": ["203.0.113.0/24", ...]} ([] for anywhere), or {"scopes": [...]} / {"projects": [...]} to narrow the token`))
		return
	}
	me := who(r)
	limited := me.tokenLimited || me.tokenCapped || len(me.allowIPs) > 0
	if body.AllowIPs != nil && limited {
		httpErr(w, 403, errors.New("a token limited to projects, a role or addresses cannot change allowlists"))
		return
	}
	// A limited or scoped token may narrow itself, not the owner's others
	// (the route's admin scope applies first, as for every token change).
	if (body.Scopes != nil || body.Projects != nil) && (limited || len(me.Scopes) > 0) && me.cred != "token:"+user+"/"+id {
		httpErr(w, 403, errors.New("a token limited to projects, a role, addresses or scopes may narrow only itself"))
		return
	}
	var allow []string
	if body.AllowIPs != nil {
		var err error
		if allow, err = normalizeAllowIPs(*body.AllowIPs); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	var note string
	var nerr error
	t, err := s.store.UpdateToken(user, id, func(t *auth.Token) {
		c := *t // all or nothing: a refused narrowing writes the record back unchanged
		if note, nerr = narrowToken(&c, body.Scopes, body.Projects); nerr != nil {
			return
		}
		if body.AllowIPs != nil {
			c.AllowIPs = allow
		}
		*t = c
	})
	if nerr != nil {
		httpErr(w, 422, nerr)
		return
	}
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no such token"))
		return
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if body.AllowIPs != nil {
		note = strings.TrimSpace(fmt.Sprintf("allow_ips %s %s", cmpOr(strings.Join(allow, " "), "anywhere"), note))
	}
	addAuditNote(r, fmt.Sprintf("token %q %s", t.Name, note))
	t.Hash = ""
	writeJSON(w, t)
}
