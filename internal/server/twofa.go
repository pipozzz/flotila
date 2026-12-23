package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
)

// Two-factor sign-in (TOTP). It guards password sign-ins; API tokens are a
// second factor of their own kind and single sign-on leaves 2FA to the
// provider.

// checkSecondFactor accepts a TOTP code or an unused recovery code and
// records it as used, check-and-set on the user's record: the same code
// sent twice at once (to two replicas) passes once. On success *u is the
// record as written.
//
// While flotila is read-only (an upgrade is migrating the data) a TOTP code
// still signs in but is not recorded, so it could be replayed within its
// 90 s window; a recovery code is refused, as it could not be crossed off.
func (s *Server) checkSecondFactor(u *auth.User, code string) bool {
	ro := s.writable() != nil
	if auth.IsRecoveryCode(code) {
		if ro {
			return false
		}
		if _, ok := auth.UseRecoveryCode(u.Recovery, code); !ok {
			return false
		}
		return s.spendSecondFactor(u, func(x *auth.User) bool {
			rest, ok := auth.UseRecoveryCode(x.Recovery, code)
			x.Recovery = rest
			return ok
		})
	}
	now := time.Now()
	if _, ok := auth.CheckTOTP(u.TOTP, code, now, u.TOTPLast); !ok {
		return false
	}
	if ro {
		return true
	}
	return s.spendSecondFactor(u, func(x *auth.User) bool {
		// Checked again on the record being written: another sign-in may
		// have used this step meanwhile, or the secret changed.
		step, ok := auth.CheckTOTP(x.TOTP, code, now, x.TOTPLast)
		x.TOTPLast = step
		return ok && x.TOTP == u.TOTP
	})
}

var errFactorUsed = errors.New("the code was used meanwhile")

// spendSecondFactor applies use to the stored record check-and-set; false
// when use refuses (the code is spent) or the write fails.
func (s *Server) spendSecondFactor(u *auth.User, use func(*auth.User) bool) bool {
	fresh, err := s.store.UpdateUser(u.Name, func(x *auth.User) error {
		if !use(x) {
			return errFactorUsed
		}
		return nil
	})
	if err != nil {
		if !errors.Is(err, errFactorUsed) {
			slog.Warn("two-factor: code not recorded", "user", u.Name, "err", err)
		}
		return false
	}
	*u = *fresh
	return true
}

// sessionUser loads the caller's account for /api/me/totp: only a password
// session may change its own 2FA, not an API token.
func (s *Server) sessionUser(w http.ResponseWriter, r *http.Request) (*auth.User, bool) {
	if who(r).Via != "session" {
		httpErr(w, 403, errors.New("sign in with your password to manage two-factor sign-in"))
		return nil, false
	}
	u, err := s.store.GetUser(who(r).Name)
	if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return u, true
}

func (s *Server) totpStatus(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	if id.Via == "root" || id.Via == "open" {
		writeJSON(w, map[string]any{"enabled": false, "recovery_left": 0, "has_password": false})
		return
	}
	u, err := s.store.GetUser(id.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"enabled": u.TOTP != "", "recovery_left": len(u.Recovery), "has_password": u.Hash != ""})
}

// totpSetup starts enrolment: a new secret to scan, pending until confirmed.
func (s *Server) totpSetup(w http.ResponseWriter, r *http.Request) {
	u, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	if u.TOTP != "" {
		httpErr(w, 409, errors.New("two-factor sign-in is already on; turn it off first to use a new device"))
		return
	}
	u.TOTPPending = auth.NewTOTPSecret()
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	issuer := "flotila"
	if h := strings.Split(r.Host, ":")[0]; h != "" && h != "localhost" {
		issuer = "flotila " + h
	}
	writeJSON(w, map[string]string{"secret": u.TOTPPending, "url": auth.TOTPURL(issuer, u.Name, u.TOTPPending)})
}

func readCode(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&body); err != nil || strings.TrimSpace(body.Code) == "" {
		httpErr(w, 400, errors.New(`send {"code": "123456"}`))
		return "", false
	}
	return body.Code, true
}

// totpConfirm turns 2FA on once a code from the pending secret checks out,
// signs out the user's other sessions and returns the recovery codes (once).
func (s *Server) totpConfirm(w http.ResponseWriter, r *http.Request) {
	u, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	code, ok := readCode(w, r)
	if !ok {
		return
	}
	if u.TOTPPending == "" {
		httpErr(w, 409, errors.New("start the setup first"))
		return
	}
	if s.logins.blocked("u:"+u.Name, loginMaxUser) {
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed attempts"))
		return
	}
	step, ok := auth.CheckTOTP(u.TOTPPending, code, time.Now(), 0)
	if !ok {
		s.logins.failed("u:" + u.Name)
		httpErr(w, 422, errors.New("that code does not match; check the time on your phone and try the next one"))
		return
	}
	codes, hashes := auth.NewRecoveryCodes()
	u.TOTP, u.TOTPPending, u.TOTPLast, u.Recovery = u.TOTPPending, "", step, hashes
	u.Gen++
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.issueSession(w, r, u, "password"); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"recovery_codes": codes})
}

// totpDisable needs a current code (or a recovery code).
func (s *Server) totpDisable(w http.ResponseWriter, r *http.Request) {
	u, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	code, ok := readCode(w, r)
	if !ok {
		return
	}
	if u.TOTP == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.logins.blocked("u:"+u.Name, loginMaxUser) {
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed attempts"))
		return
	}
	if !s.checkSecondFactor(u, code) {
		s.logins.failed("u:" + u.Name)
		httpErr(w, 403, errors.New("wrong two-factor code"))
		return
	}
	u.TOTP, u.TOTPPending, u.TOTPLast, u.Recovery = "", "", 0, nil
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// totpRecovery replaces the recovery codes (needs a current code).
func (s *Server) totpRecovery(w http.ResponseWriter, r *http.Request) {
	u, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	code, ok := readCode(w, r)
	if !ok {
		return
	}
	if u.TOTP == "" {
		httpErr(w, 409, errors.New("two-factor sign-in is off"))
		return
	}
	if s.logins.blocked("u:"+u.Name, loginMaxUser) {
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed attempts"))
		return
	}
	if auth.IsRecoveryCode(code) || !s.checkSecondFactor(u, code) {
		s.logins.failed("u:" + u.Name)
		httpErr(w, 403, errors.New("enter a current code from your authenticator app"))
		return
	}
	codes, hashes := auth.NewRecoveryCodes()
	u.Recovery = hashes
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"recovery_codes": codes})
}

// resetTOTP (admin) turns off a user's 2FA, e.g. after a lost phone without
// recovery codes, and signs them out everywhere.
func (s *Server) resetTOTP(w http.ResponseWriter, r *http.Request) {
	u, err := s.store.GetUser(r.PathValue("name"))
	if err != nil {
		httpErr(w, 404, errors.New("no such user"))
		return
	}
	u.TOTP, u.TOTPPending, u.TOTPLast, u.Recovery = "", "", 0, nil
	u.Gen++
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ssoKeyFree refuses to link one identity to two accounts.
func (s *Server) ssoKeyFree(user, provider, key string) error {
	us, err := s.store.ListUsers()
	if err != nil {
		return err
	}
	for _, o := range us {
		if o.Name != user && strings.EqualFold(o.SSO[provider], key) {
			return fmt.Errorf("sso: %s %q is already linked to %s", provider, key, o.Name)
		}
	}
	return nil
}
