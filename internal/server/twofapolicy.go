package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
)

// The two-factor policy (flotila/2fa-policy, admin): require a second
// factor (TOTP or a passkey) of every user or of users whose highest role
// is one of Roles. A user under it without one has GraceDays from the
// later of the policy's start and the account's creation; after that their
// browser sessions may only enroll (twoFactorAllowed): every other call is
// 403 with code 2fa_required, and the UI sends them to the Account page.
// API tokens, CI tokens and the root token are not sessions and are not
// affected. With ExemptSSO, accounts that can only sign in through single
// sign-on (an SSO link and no password) are left to the identity
// provider's own MFA.

const (
	twoFactorPolicyPath = "flotila/2fa-policy"
	maxGraceDays        = 90
	codeTwoFactor       = "2fa_required"
)

type twoFactorPolicy struct {
	Enabled bool `json:"enabled"`
	// Roles: users whose highest role (account, bindings, teams) is one of
	// these (empty: every user).
	Roles     []auth.Role `json:"roles"`
	GraceDays int         `json:"grace_days"`
	ExemptSSO bool        `json:"exempt_sso"`
	// Since: when the policy was turned on (set by the server).
	Since time.Time `json:"since,omitzero"`
}

func (p twoFactorPolicy) validate() error {
	var errs []error
	for _, r := range p.Roles {
		if !r.Valid() {
			errs = append(errs, fmt.Errorf("roles: %q is not admin, deployer or viewer", r))
		}
	}
	if p.GraceDays < 0 || p.GraceDays > maxGraceDays {
		errs = append(errs, fmt.Errorf("grace_days: 0-%d", maxGraceDays))
	}
	return errors.Join(errs...)
}

// twoFactorState is where a user stands under the policy.
type twoFactorState struct {
	// Status: "" (not covered), "exempt" (SSO only), "ok" (has a second
	// factor), "grace" (none yet, before Deadline), "blocked" (none, after
	// it: sessions limited to enrolling).
	Status   string    `json:"status"`
	Deadline time.Time `json:"deadline,omitzero"`
}

// state: the policy's verdict on a user whose highest role is role.
func (p twoFactorPolicy) state(u *auth.User, role auth.Role, now time.Time) twoFactorState {
	if !p.Enabled || u == nil || u.Disabled {
		return twoFactorState{}
	}
	if len(p.Roles) > 0 && !slices.Contains(p.Roles, role) {
		return twoFactorState{}
	}
	if u.Hash == "" && len(u.SSO) == 0 && len(u.Passkeys) == 0 {
		return twoFactorState{} // token-only account: no browser sessions
	}
	if p.ExemptSSO && u.Hash == "" && len(u.SSO) > 0 {
		return twoFactorState{Status: "exempt"}
	}
	if u.TOTP != "" || len(u.Passkeys) > 0 {
		return twoFactorState{Status: "ok"}
	}
	start := p.Since
	if u.Created.After(start) {
		start = u.Created
	}
	st := twoFactorState{Status: "grace", Deadline: start.Add(time.Duration(p.GraceDays) * 24 * time.Hour)}
	if !now.Before(st.Deadline) {
		st.Status = "blocked"
	}
	return st
}

// topRole: a user's highest role anywhere (account role, own bindings,
// their teams' bindings), without just-in-time elevations.
func topRole(u *auth.User, teams []auth.Team) auth.Role {
	r := u.Role
	for _, b := range u.Bindings {
		r = auth.Max(r, b.Role)
	}
	for _, b := range ssoBindings(u) {
		r = auth.Max(r, b.Role)
	}
	for _, t := range teams {
		if slices.Contains(t.Members, u.Name) {
			for _, b := range t.Bindings {
				r = auth.Max(r, b.Role)
			}
		}
	}
	return r
}

// identityTop: the same from a built identity (identityFor read the teams).
func (id identity) identityTop() auth.Role {
	r := id.base
	for _, b := range id.bound {
		r = auth.Max(r, b)
	}
	return r
}

func readTwoFactorPolicy(items map[string]string) twoFactorPolicy {
	var p twoFactorPolicy
	p.Enabled = items["enabled"] == "true"
	for r := range strings.SplitSeq(items["roles"], ",") {
		if r != "" {
			p.Roles = append(p.Roles, auth.Role(r))
		}
	}
	p.GraceDays, _ = strconv.Atoi(items["grace_days"])
	p.ExemptSSO = items["exempt_sso"] == "true"
	p.Since, _ = time.Parse(time.RFC3339, items["since"])
	if p.validate() != nil {
		return twoFactorPolicy{} // unreadable: off rather than lock everyone out
	}
	return p
}

func (p twoFactorPolicy) items() map[string]string {
	items := map[string]string{}
	if p.Enabled {
		items["enabled"] = "true"
	}
	if len(p.Roles) > 0 {
		rs := make([]string, len(p.Roles))
		for i, r := range p.Roles {
			rs[i] = string(r)
		}
		items["roles"] = strings.Join(rs, ",")
	}
	if p.GraceDays > 0 {
		items["grace_days"] = strconv.Itoa(p.GraceDays)
	}
	if p.ExemptSSO {
		items["exempt_sso"] = "true"
	}
	if !p.Since.IsZero() {
		items["since"] = p.Since.UTC().Format(time.RFC3339)
	}
	return items
}

type twoFactorPolicyCache struct {
	mu  sync.Mutex
	at  time.Time
	pol twoFactorPolicy
}

// twoFactorPolicy: the policy, cached sessionPolicyTTL per replica.
func (s *Server) twoFactorPolicy() twoFactorPolicy {
	c := &s.tfPol
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < sessionPolicyTTL {
		return c.pol
	}
	v, err := s.store.GetVar("default", twoFactorPolicyPath)
	c.at = time.Now()
	if err != nil {
		return c.pol // keep the last one known
	}
	c.pol = readTwoFactorPolicy(v)
	return c.pol
}

// twoFactorAllowed: what a session limited to enrolling may still call.
func twoFactorAllowed(r *http.Request) bool {
	p := r.URL.Path
	switch {
	case p == "/api/me" && r.Method == http.MethodGet,
		p == "/api/two-factor/policy" && r.Method == http.MethodGet:
		return true
	}
	for _, pre := range []string{"/api/me/totp", "/api/me/passkeys", "/api/me/sessions", "/api/me/reauth"} {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
}

// twoFactorBlocked: the identity is a session limited to enrolling.
func (id identity) twoFactorBlocked() bool {
	return id.TwoFactor != nil && id.TwoFactor.Status == "blocked"
}

// refuseTwoFactor answers 403 with the code the UI looks for.
func refuseTwoFactor(w http.ResponseWriter, st *twoFactorState) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	json.NewEncoder(w).Encode(map[string]string{
		"error": "the cluster's two-factor policy requires a second factor since " + st.Deadline.UTC().Format(time.RFC3339) +
			": set up an authenticator app or a passkey on the Account page",
		"code": codeTwoFactor,
	})
}

// GET /api/two-factor/policy (anyone signed in: the Account page shows it)
func (s *Server) getTwoFactorPolicy(w http.ResponseWriter, r *http.Request) {
	p := s.twoFactorPolicy()
	if p.Roles == nil {
		p.Roles = []auth.Role{}
	}
	writeJSON(w, p)
}

// PUT /api/two-factor/policy {"enabled","roles","grace_days","exempt_sso"} (admin)
func (s *Server) putTwoFactorPolicy(w http.ResponseWriter, r *http.Request) {
	var p twoFactorPolicy
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := p.validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	slices.Sort(p.Roles)
	p.Roles = slices.Compact(p.Roles)
	// The grace period runs from when the policy was turned on; editing
	// it while on keeps that start.
	old, err := s.store.GetVar("default", twoFactorPolicyPath)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	prev := readTwoFactorPolicy(old)
	p.Since = time.Time{}
	if p.Enabled {
		p.Since = prev.Since
		if !prev.Enabled || p.Since.IsZero() {
			p.Since = time.Now().UTC().Truncate(time.Second)
		}
	}
	if err := s.store.PutVar("default", twoFactorPolicyPath, p.items()); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.tfPol.mu.Lock()
	s.tfPol.pol, s.tfPol.at = p, time.Now()
	s.tfPol.mu.Unlock()
	who := "all users"
	if len(p.Roles) > 0 {
		who = fmt.Sprint(p.Roles)
	}
	if p.Enabled {
		addAuditNote(r, fmt.Sprintf("required of %s, grace %d d, exempt SSO %v", who, p.GraceDays, p.ExemptSSO))
	} else {
		addAuditNote(r, "off")
	}
	if p.Roles == nil {
		p.Roles = []auth.Role{}
	}
	writeJSON(w, p)
}
