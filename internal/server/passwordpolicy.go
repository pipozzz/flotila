package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/netguard"
)

// The password policy (flotila/password-policy, admin): the minimum length
// of new passwords (auth.MinPassword-auth.MaxMinPassword) and, off by
// default, a breach check through the Have I Been Pwned range API (only the
// first 5 characters of the password's SHA-1 leave the cluster; a timeout
// or error falls back to the local rules). The local rules (the embedded
// common password list, sequences, the username) always apply; see
// auth.CheckNewPassword. Passwords are checked when set (users, own
// change, invites, the first admin), never at sign-in: a sign-in with a
// password the rules refuse marks the account (auth.User.WeakPassword) and
// the Account page asks for a new one.

const (
	passwordPolicyPath = "flotila/password-policy"
	breachTimeout      = 3 * time.Second
)

type passwordPolicy struct {
	MinLength     int  `json:"min_length"`
	CheckBreached bool `json:"check_breached"`
}

func (p passwordPolicy) validate() error {
	if p.MinLength < auth.MinPassword || p.MinLength > auth.MaxMinPassword {
		return fmt.Errorf("min_length: %d-%d", auth.MinPassword, auth.MaxMinPassword)
	}
	return nil
}

func readPasswordPolicy(items map[string]string) passwordPolicy {
	p := passwordPolicy{MinLength: auth.MinPassword}
	if n, err := strconv.Atoi(items["min_length"]); err == nil {
		p.MinLength = n
	}
	p.CheckBreached = items["check_breached"] == "true"
	if p.validate() != nil {
		p.MinLength = auth.MinPassword
	}
	return p
}

func (p passwordPolicy) items() map[string]string {
	items := map[string]string{"min_length": strconv.Itoa(p.MinLength)}
	if p.CheckBreached {
		items["check_breached"] = "true"
	}
	return items
}

type passwordPolicyCache struct {
	mu  sync.Mutex
	at  time.Time
	ok  bool
	pol passwordPolicy
}

// passwordPolicy: the policy, cached sessionPolicyTTL per replica.
func (s *Server) passwordPolicy() passwordPolicy {
	c := &s.pwPol
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ok && time.Since(c.at) < sessionPolicyTTL {
		return c.pol
	}
	v, err := s.store.GetVar("default", passwordPolicyPath)
	c.at = time.Now()
	if err != nil {
		if !c.ok {
			return passwordPolicy{MinLength: auth.MinPassword}
		}
		return c.pol // keep the last one known
	}
	c.pol, c.ok = readPasswordPolicy(v), true
	return c.pol
}

// personalTerms: what a user's password should not be made of.
func personalTerms(u *auth.User) []string {
	if u == nil {
		return nil
	}
	ts := []string{u.Name}
	for _, v := range u.SSO {
		ts = append(ts, v)
	}
	return ts
}

// checkNewPassword applies the policy to a password being set: the local
// rules, then (when on) the breach check.
func (s *Server) checkNewPassword(ctx context.Context, pw string, personal ...string) error {
	pol := s.passwordPolicy()
	if err := auth.CheckNewPassword(pw, pol.MinLength, personal...); err != nil {
		return err
	}
	if !pol.CheckBreached {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, breachTimeout)
	defer cancel()
	bc := &auth.BreachChecker{Client: netguard.Public.Client(breachTimeout), BaseURL: s.breachURL}
	n, err := bc.Count(ctx, pw)
	if err != nil {
		slog.Warn("password breach check failed; local rules only", "err", err)
		return nil
	}
	if n > 0 {
		return auth.ErrBreached
	}
	return nil
}

// markWeakPassword records at a successful password sign-in whether the
// password passes the local rules (never the breach check: no outbound
// call on every sign-in). Best effort: a failed write only skips the nudge.
func (s *Server) markWeakPassword(u *auth.User, pw string) *auth.User {
	weak := auth.CheckNewPassword(pw, s.passwordPolicy().MinLength, personalTerms(u)...) != nil
	if weak == u.WeakPassword || s.writable() != nil {
		return u
	}
	nu, err := s.store.UpdateUser(u.Name, func(x *auth.User) error {
		x.WeakPassword = weak
		return nil
	})
	if err != nil {
		slog.Warn("weak password flag not saved", "user", u.Name, "err", err)
		u.WeakPassword = weak
		return u
	}
	return nu
}

// GET /api/password-policy (anyone signed in: the password forms show it)
func (s *Server) getPasswordPolicy(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.passwordPolicy())
}

// PUT /api/password-policy {"min_length","check_breached"} (admin)
func (s *Server) putPasswordPolicy(w http.ResponseWriter, r *http.Request) {
	p := passwordPolicy{MinLength: auth.MinPassword}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := p.validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutVar("default", passwordPolicyPath, p.items()); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.pwPol.mu.Lock()
	s.pwPol.pol, s.pwPol.at, s.pwPol.ok = p, time.Now(), true
	s.pwPol.mu.Unlock()
	addAuditNote(r, fmt.Sprintf("min length %d, breach check %v", p.MinLength, p.CheckBreached))
	writeJSON(w, p)
}
