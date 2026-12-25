package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
)

// The session policy (flotila/session-policy, admin): an idle timeout and
// an absolute lifetime for browser sessions, under the cookie's own 12
// hours. Checked whenever a replica re-reads a session's record (every
// sessionRecheck): idle against the record's last-seen time, which
// sessionLive moves at most every sessionSeenStep (check-and-set), so the
// idle timeout is at least three of those steps; the lifetime against
// the record's creation (or the cookie's expiry for a session without a
// record). API tokens are not sessions and are not affected. The policy
// also sets the step-up window of sensitive routes (reauth_minutes,
// reauth.go).

const (
	sessionPolicyPath = "flotila/session-policy"
	sessionPolicyTTL  = 30 * time.Second
	minIdleMinutes    = 15
)

type sessionPolicy struct {
	// IdleMinutes: a session unused this long ends (0: only the lifetime).
	IdleMinutes int `json:"idle_minutes"`
	// MaxHours: a session ends this long after sign-in (0: the cookie's
	// 12 hours).
	MaxHours int `json:"max_hours"`
	// ReauthMinutes: sensitive routes need a sign-in or confirmation
	// this recent (reauth.go; 0: off, unset: 10).
	ReauthMinutes int `json:"reauth_minutes"`
}

func (p sessionPolicy) validate() error {
	maxIdle := int(auth.SessionTTL / time.Minute)
	var errs []error
	if p.IdleMinutes != 0 && (p.IdleMinutes < minIdleMinutes || p.IdleMinutes > maxIdle) {
		errs = append(errs, fmt.Errorf("idle_minutes: 0 (none) or %d-%d", minIdleMinutes, maxIdle))
	}
	if maxH := int(auth.SessionTTL / time.Hour); p.MaxHours < 0 || p.MaxHours > maxH {
		errs = append(errs, fmt.Errorf("max_hours: 0 (the default %d) or 1-%d", maxH, maxH))
	}
	if p.ReauthMinutes < 0 || p.ReauthMinutes > maxReauthMinutes {
		errs = append(errs, fmt.Errorf("reauth_minutes: 0 (off) or 1-%d", maxReauthMinutes))
	}
	return errors.Join(errs...)
}

// ends is when a session ends under the policy (and its cookie's expiry).
func (p sessionPolicy) ends(created, lastSeen, expires time.Time) time.Time {
	end := expires
	if p.MaxHours > 0 && !created.IsZero() {
		if t := created.Add(time.Duration(p.MaxHours) * time.Hour); t.Before(end) {
			end = t
		}
	}
	if p.IdleMinutes > 0 && !lastSeen.IsZero() {
		if t := lastSeen.Add(time.Duration(p.IdleMinutes) * time.Minute); t.Before(end) {
			end = t
		}
	}
	return end
}

// refuses says why the policy ends a session now ("" = it does not).
func (p sessionPolicy) refuses(created, lastSeen time.Time, now time.Time) string {
	if p.MaxHours > 0 && !created.IsZero() && !now.Before(created.Add(time.Duration(p.MaxHours)*time.Hour)) {
		return fmt.Sprintf("the session is older than the cluster's session lifetime (%dh); sign in again", p.MaxHours)
	}
	if p.IdleMinutes > 0 && !lastSeen.IsZero() && !now.Before(lastSeen.Add(time.Duration(p.IdleMinutes)*time.Minute)) {
		return fmt.Sprintf("the session was idle for more than %d minutes; sign in again", p.IdleMinutes)
	}
	return ""
}

type sessionPolicyCache struct {
	mu  sync.Mutex
	at  time.Time
	pol sessionPolicy
	// read: pol came from the store once (else the defaults).
	read bool
}

func readSessionPolicy(items map[string]string) sessionPolicy {
	var p sessionPolicy
	p.IdleMinutes, _ = strconv.Atoi(items["idle_minutes"])
	p.MaxHours, _ = strconv.Atoi(items["max_hours"])
	p.ReauthMinutes = defaultReauthMinutes
	if v, ok := items["reauth_minutes"]; ok {
		p.ReauthMinutes, _ = strconv.Atoi(v)
	}
	if p.validate() != nil {
		return sessionPolicy{ReauthMinutes: defaultReauthMinutes}
	}
	return p
}

// sessionPolicy: the policy, cached sessionPolicyTTL per replica (a stale
// read is fine: it changes rarely).
func (s *Server) sessionPolicy() sessionPolicy {
	c := &s.sessPol
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < sessionPolicyTTL {
		return c.pol
	}
	v, err := s.store.GetVar("default", sessionPolicyPath)
	c.at = time.Now()
	if err != nil {
		if !c.read {
			c.pol = readSessionPolicy(nil) // the defaults until a read works
		}
		return c.pol // keep the last one known (no quorum: sessions go on)
	}
	c.pol, c.read = readSessionPolicy(v), true
	return c.pol
}

// GET /api/sessions/policy (anyone signed in: the sessions list shows it)
func (s *Server) getSessionPolicy(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.sessionPolicy())
}

// PUT /api/sessions/policy {"idle_minutes","max_hours","reauth_minutes"}
// (admin; 0 = none; an omitted reauth_minutes keeps the current one)
func (s *Server) putSessionPolicy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IdleMinutes   int  `json:"idle_minutes"`
		MaxHours      int  `json:"max_hours"`
		ReauthMinutes *int `json:"reauth_minutes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	p := sessionPolicy{IdleMinutes: body.IdleMinutes, MaxHours: body.MaxHours, ReauthMinutes: s.sessionPolicy().ReauthMinutes}
	if body.ReauthMinutes != nil {
		p.ReauthMinutes = *body.ReauthMinutes
	}
	if err := p.validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	items := map[string]string{}
	if p.IdleMinutes > 0 {
		items["idle_minutes"] = strconv.Itoa(p.IdleMinutes)
	}
	if p.MaxHours > 0 {
		items["max_hours"] = strconv.Itoa(p.MaxHours)
	}
	items["reauth_minutes"] = strconv.Itoa(p.ReauthMinutes)
	if err := s.store.PutVar("default", sessionPolicyPath, items); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.sessPol.mu.Lock()
	s.sessPol.pol, s.sessPol.at, s.sessPol.read = p, time.Now(), true
	s.sessPol.mu.Unlock()
	addAuditNote(r, fmt.Sprintf("idle %d min, lifetime %d h, reauth %d min", p.IdleMinutes, p.MaxHours, p.ReauthMinutes))
	writeJSON(w, p)
}

// sessionEnded: a session's refusal under the policy (401).
type sessionEnded struct{ msg string }

func (e sessionEnded) Error() string { return e.msg }
