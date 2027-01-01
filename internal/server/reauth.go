package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Step-up re-authentication ("sudo mode"): a browser session may call the
// sensitive routes below only within the session policy's reauth_minutes
// (default 10, 0 = off) of its sign-in or of a confirmation (POST
// /api/me/reauth with the password and code or a passkey, or an SSO round
// trip with ?reauth=1). The time is the session record's reauth_at
// (store.SessionRec); each replica caches it with the record and reads
// the leader before refusing, so a confirmation through another replica
// counts at once. Otherwise: 403 {"error":"reauth_required"}. API tokens,
// CI tokens, deploy hooks and the root token are not sessions and are not
// affected (tokens have scopes).

const (
	defaultReauthMinutes = 10
	maxReauthMinutes     = 12 * 60
	codeReauth           = "reauth_required"
)

// reauthRoutes: the sensitive routes (ServeMux patterns, as in
// routeScopes) and, for some, the requests among them that are (nil: all).
// TestReauthRoutes checks each is a route behind need().
var reauthRoutes = map[string]func(*http.Request) bool{
	// Credentials and the second factor of the caller (or, for admins,
	// of any user).
	"PUT /api/me/password":                           nil,
	"POST /api/me/tokens":                            nil,
	"PATCH /api/me/tokens/{id}":                      nil,
	"POST /api/users/{name}/tokens":                  nil,
	"PATCH /api/users/{name}/tokens/{id}":            nil,
	"POST /api/me/totp":                              nil,
	"POST /api/me/totp/confirm":                      nil,
	"POST /api/me/totp/recovery":                     nil,
	"DELETE /api/me/totp":                            nil,
	"DELETE /api/users/{name}/totp":                  nil,
	"POST /api/me/passkeys/options":                  nil,
	"POST /api/me/passkeys":                          nil,
	"DELETE /api/me/passkeys/{id}":                   nil,
	"POST /api/me/slack/code":                        nil, // a Slack account acting as the caller
	"DELETE /api/users/{name}/passkeys":              nil,
	"PUT /api/projects/{project}/ci-trust/{name}":    nil,
	"DELETE /api/projects/{project}/ci-trust/{name}": nil,
	// Secrets replaced by generated ones (envrotate.go).
	"POST /api/apps/{name}/env/rotate":                       nil,
	"POST /api/projects/{project}/env-groups/{group}/rotate": nil,
	// Cluster sign-in and API policies.
	"PUT /api/two-factor/policy":         nil,
	"PUT /api/sessions/policy":           nil,
	"PUT /api/password-policy":           nil,
	"PUT /api/tokens/settings":           nil,
	"PUT /api/dormancy/policy":           nil,
	"PUT /api/security/anomalies/policy": nil,
	"PUT /api/rate-limits":               nil,
	"PUT /api/hardening":                 nil,
	"POST /api/hardening/lockdown":       nil,
	"DELETE /api/hardening/lockdown":     nil,
	// The two-person rule: its setting and approving a held request.
	"PUT /api/admin-approval":                nil,
	"POST /api/admin-approvals/{id}/approve": nil,
	// Responses to suspicious activity and address blocks.
	"POST /api/security/anomalies/{id}/respond":          nil,
	"POST /api/security/anomalies/{id}/actions/{n}/undo": nil,
	"POST /api/security/blocks":                          nil,
	"DELETE /api/security/blocks/{id}":                   nil,
	// Users, roles and who gets in.
	"PUT /api/users/{name}":                 nil,
	"DELETE /api/users/{name}":              nil,
	"PUT /api/teams/{team}":                 nil,
	"DELETE /api/teams/{team}":              nil,
	"POST /api/invites":                     nil,
	"PUT /api/sso/providers/{name}":         nil,
	"DELETE /api/sso/providers/{name}":      nil,
	"POST /api/sso/providers/{name}/scim":   nil,
	"DELETE /api/sso/providers/{name}/scim": nil,
	// Deleting what cannot come back.
	"DELETE /api/projects/{project}":                    nil,
	"POST /api/projects/{project}/archive":              nil,
	"POST /api/projects/{project}/unarchive":            nil,
	"DELETE /api/projects/{project}/environments/{env}": nil,
	"DELETE /api/apps/{name}":                           purgeRequest,
	"DELETE /api/addons/{name}":                         purgeRequest,
	// Database secrets.
	"GET /api/addons/{name}/credentials":             nil,
	"POST /api/addons/{name}/temp-credentials":       nil,
	"DELETE /api/addons/{name}/databases/{database}": nil,
	// Backups.
	"PUT /api/backups/repository":                      nil,
	"PUT /api/shared-storage":                          nil,
	"DELETE /api/shared-storage":                       nil,
	"POST /api/cluster/nodes":                          nil,
	"DELETE /api/cluster/nodes/{id}":                   nil,
	"DELETE /api/cluster/machines/{name}":              nil,
	"POST /api/shared-storage/servers":                 nil,
	"DELETE /api/shared-storage/servers/{name}":        nil,
	"POST /api/shared-storage/volumes/{name}/detach":   nil,
	"POST /api/shared-storage/restore":                 nil,
	"POST /api/shared-storage/copy/restore":            nil,
	"DELETE /api/shared-storage/volumes/{name}":        nil,
	"POST /api/backups/repositories/{repo}/rotate-key": nil,
	// Keeping a job someone changed outside flotila (jobdrift.go).
	"POST /api/job-drift/{id}/accept": nil,
}

// purgeRequest: a delete that skips the trash or removes the data too.
func purgeRequest(r *http.Request) bool {
	q := r.URL.Query()
	return q.Get("purge") == "true" || q.Get("purge_data") == "true"
}

// needsReauth: the request is one of reauthRoutes.
func needsReauth(r *http.Request) bool {
	if isDryRun(r) {
		return false // a preview changes nothing (dryrun.go)
	}
	when, ok := reauthRoutes[r.Pattern]
	return ok && (when == nil || when(r))
}

// reauthWindow: how long a confirmation lasts (0: step-up is off).
func (s *Server) reauthWindow() time.Duration {
	return time.Duration(s.sessionPolicy().ReauthMinutes) * time.Minute
}

// reauthRecent: the identity's session confirmed who it is within the
// window. A stale answer from this replica's cache is checked against
// the leader before it refuses.
func (s *Server) reauthRecent(id identity, window time.Duration) bool {
	now := time.Now()
	if now.Sub(id.reauthAt) < window {
		return true
	}
	if id.session == "" {
		return false
	}
	recs, err := s.store.SessionsLeader(id.Name)
	if err != nil {
		slog.Warn("reauth: read session", "user", id.Name, "err", err)
		return false
	}
	i := slices.IndexFunc(recs, func(x store.SessionRec) bool { return x.ID == id.session })
	if i < 0 {
		return false
	}
	at := recs[i].Reauthed()
	s.sessCache.set(id.Name+"/"+id.session, true, at)
	return now.Sub(at) < window
}

// refuseReauth answers 403 reauth_required.
func refuseReauth(w http.ResponseWriter, window time.Duration) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	json.NewEncoder(w).Encode(map[string]any{
		"error":   codeReauth,
		"code":    codeReauth,
		"message": fmt.Sprintf("confirm who you are to continue: this needs a sign-in or confirmation within the last %d minutes", int(window/time.Minute)),
		"minutes": int(window / time.Minute),
	})
}

// markReauth records a confirmation now on the caller's session (or, for
// a session without a record, a new session with a cookie).
func (s *Server) markReauth(w http.ResponseWriter, r *http.Request, u *auth.User, sid, method string) (time.Time, error) {
	now := time.Now()
	if sid == "" {
		return now, s.issueSession(w, r, u, method)
	}
	found := false
	err := s.store.UpdateSessions(u.Name, func(recs []store.SessionRec) []store.SessionRec {
		found = false
		for j := range recs {
			if recs[j].ID == sid {
				recs[j].ReauthAt, found = now, true
			}
		}
		return recs
	})
	if err != nil {
		return now, err
	}
	if !found {
		return now, errUnauth
	}
	s.sessCache.set(u.Name+"/"+sid, true, now)
	return now, nil
}

type reauthStatus struct {
	// Minutes: the window (0: step-up is off).
	Minutes  int       `json:"minutes"`
	ReauthAt time.Time `json:"reauth_at,omitzero"`
	Until    time.Time `json:"until,omitzero"`
	// Methods the caller can confirm with.
	Password bool     `json:"password"`
	TOTP     bool     `json:"totp"`
	Passkey  bool     `json:"passkey"`
	SSO      []ssoRef `json:"sso"`
}

type ssoRef struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

// GET /api/me/reauth: the window, the session's last confirmation and
// how the caller can confirm.
func (s *Server) getReauth(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	win := s.reauthWindow()
	out := reauthStatus{Minutes: int(win / time.Minute), SSO: []ssoRef{}}
	if id.Via != "session" {
		writeJSON(w, out)
		return
	}
	u, err := s.store.GetUser(id.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	at := id.reauthAt
	if id.session != "" {
		if recs, err := s.store.Sessions(id.Name, id.session); err == nil {
			if i := slices.IndexFunc(recs, func(x store.SessionRec) bool { return x.ID == id.session }); i >= 0 {
				at = recs[i].Reauthed()
			}
		}
	}
	out.ReauthAt = at
	if win > 0 && !at.IsZero() {
		out.Until = at.Add(win)
	}
	out.Password, out.TOTP, out.Passkey = u.Hash != "", u.TOTP != "", len(u.Passkeys) > 0
	names := map[string]bool{}
	for n := range u.SSO {
		names[n] = true
	}
	for n := range u.SSOSubject {
		names[n] = true
	}
	for n := range names {
		p, err := s.store.GetSSO(n)
		if err != nil {
			continue
		}
		out.SSO = append(out.SSO, ssoRef{Name: p.Name, Title: cmp.Or(p.Title, p.Name)})
	}
	sort.Slice(out.SSO, func(i, j int) bool { return out.SSO[i].Name < out.SSO[j].Name })
	writeJSON(w, out)
}

// POST /api/me/reauth/passkey/options: a passkey request to confirm with.
func (s *Server) reauthPasskeyOptions(w http.ResponseWriter, r *http.Request) {
	u, ok := s.reauthUser(w, r)
	if !ok {
		return
	}
	if len(u.Passkeys) == 0 {
		httpErr(w, 422, errors.New("you have no passkeys; confirm with your password"))
		return
	}
	st, ch := newState("reauth", u.Name)
	tok, err := s.signState(st)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"state": tok, "options": requestOptions(rpFor(r), ch, credList(u), "required")})
}

func (s *Server) reauthUser(w http.ResponseWriter, r *http.Request) (*auth.User, bool) {
	if who(r).Via != "session" {
		httpErr(w, 422, errors.New("only browser sessions confirm who they are; API tokens are not affected by step-up re-authentication"))
		return nil, false
	}
	u, err := s.store.GetUser(who(r).Name)
	if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return u, true
}

// POST /api/me/reauth {password, code} or {passkey: {state, id,
// client_data_json, authenticator_data, signature, user_handle}}: confirm
// who the session's user is; the window starts again.
func (s *Server) postReauth(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string       `json:"password"`
		Code     string       `json:"code"`
		Passkey  *passkeyBody `json:"passkey"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	u, ok := s.reauthUser(w, r)
	if !ok {
		return
	}
	ip := s.clientIP(r)
	if s.logins.blocked("u:"+u.Name, loginMaxUser) || s.logins.blocked("ip:"+ip, loginMaxIP) {
		w.Header().Set("Retry-After", "300")
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed attempts; try again in a few minutes"))
		return
	}
	fail := func(method, why, msg string) {
		s.logins.failed("u:" + u.Name)
		s.logins.failed("ip:" + ip)
		slog.Warn("reauth failed", "user", u.Name, "ip", ip, "why", why)
		s.recordSignIn(r, u.Name, method, "failed", why)
		httpErr(w, http.StatusUnauthorized, errors.New(msg))
	}
	var method string
	if body.Passkey != nil {
		method = "reauth:passkey"
		st, ch, err := s.readState(body.Passkey.State, "reauth")
		if err != nil || st.User != u.Name {
			httpErr(w, 422, errors.New("the passkey request expired or is not valid; try again"))
			return
		}
		f, err := decodeFields(&body.Passkey.ID, &body.Passkey.ClientDat, &body.Passkey.AuthData, &body.Passkey.Signature, &body.Passkey.Handle)
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		pa, err := s.verifyAssertion(r, u, ch, f, true)
		if err == nil {
			_, err = s.acceptAssertion(u, pa, st.Expires)
		}
		var ie internalError
		if errors.As(err, &ie) {
			httpErr(w, 500, ie.error)
			return
		}
		if err != nil {
			fail(method, "passkey not accepted: "+err.Error(), "that passkey did not confirm you")
			return
		}
	} else {
		method = "reauth:password"
		if u.Hash == "" {
			httpErr(w, 422, errors.New("this account has no password: confirm with a passkey or single sign-on"))
			return
		}
		if !auth.CheckPassword(u.Hash, body.Password) {
			fail(method, "wrong password", "the password is wrong")
			return
		}
		if u.TOTP != "" {
			method = "reauth:password+totp"
			if strings.TrimSpace(body.Code) == "" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				json.NewEncoder(w).Encode(map[string]any{"error": "enter the code from your authenticator app", "totp_required": true})
				return
			}
			if !s.checkSecondFactor(u, body.Code) {
				fail(method, "wrong two-factor code", "wrong two-factor code")
				return
			}
		}
	}
	at, err := s.markReauth(w, r, u, who(r).session, method)
	if err != nil {
		if errors.Is(err, errUnauth) {
			httpErr(w, 401, errors.New("this session has ended; sign in again"))
			return
		}
		httpErr(w, 500, err)
		return
	}
	s.recordSignIn(r, u.Name, method, "ok", "")
	addAuditNote(r, method)
	win := s.reauthWindow()
	out := map[string]any{"reauth_at": at, "minutes": int(win / time.Minute)}
	if win > 0 {
		out["until"] = at.Add(win)
	}
	writeJSON(w, out)
}

// finishReauthSSO ends an SSO round trip started with ?reauth=1: the
// provider must vouch for the account the session belongs to (by its
// pinned subject, else its linked email or login), never another one and
// never a new one; then the session's window starts again.
func (s *Server) finishReauthSSO(w http.ResponseWriter, r *http.Request, p *store.SSOProvider, id *ssoIdentity, st ssoState) {
	ip, method := s.clientIP(r), "reauth:sso:"+p.Name
	http.SetCookie(w, &http.Cookie{Name: ssoCookie, Path: "/api/sso/", MaxAge: -1, HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
	// Back to the page with the reason (the UI's dialog shows it).
	ssoFail := func(w http.ResponseWriter, r *http.Request, msg string) {
		http.Redirect(w, r, "/?reauth=failed&sso_error="+url.QueryEscape(msg)+st.Return, http.StatusFound)
	}
	u, err := s.store.GetUser(st.Reauth)
	if err != nil || u.Disabled {
		ssoFail(w, r, "sign in again")
		return
	}
	sub, key := u.SSOSubject[p.Name], u.SSO[p.Name]
	if (sub != "" && sub != id.Subject) || (sub == "" && (key == "" || !strings.EqualFold(key, id.Key))) {
		s.logins.failed("ip:" + ip)
		s.logins.failed("u:" + u.Name)
		slog.Warn("reauth sso refused: another identity", "provider", p.Name, "user", u.Name, "who", id.Key, "ip", ip)
		s.recordSignIn(r, u.Name, method, "failed", "the provider vouched for another identity")
		ssoFail(w, r, "that is not the account you are signed in with")
		return
	}
	if _, err := s.markReauth(w, r, u, st.ReauthSession, method); err != nil {
		ssoFail(w, r, "your session has ended; sign in again")
		return
	}
	s.recordSignIn(r, u.Name, method, "ok", "")
	s.audit(u.Name, "REAUTH", r, http.StatusOK, "confirmed with "+p.Name)
	http.Redirect(w, r, "/?reauth=ok"+st.Return, http.StatusFound)
}
