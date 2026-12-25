package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/webauthn"
)

// Passkeys (WebAuthn): a user registers several, names and removes them.
// They sign in without a password (discoverable credential, user
// verification required) and, for users with two-factor sign-in on, stand
// in for the code after the password. Challenges travel in a signed state
// (no server-side session); a sign-in challenge is remembered on the user
// until it expires, so it is accepted once.

const (
	passkeyTimeout = 5 * time.Minute
	maxPasskeys    = 20
	// passkeyRecent: adding a passkey needs a sign-in this recent, or the
	// password (a stolen cookie must not be able to plant a passkey).
	passkeyRecent = 15 * time.Minute
)

// rpFor is the relying party the browser sees: the host flotila is reached
// at (FLOTILA_PUBLIC_URL or the request's Host).
func rpFor(r *http.Request) webauthn.RP {
	base := publicBase(r)
	u, err := url.Parse(base)
	if err != nil {
		return webauthn.RP{}
	}
	return webauthn.RP{ID: u.Hostname(), Origin: u.Scheme + "://" + u.Host}
}

type passkeyState struct {
	Purpose   string `json:"p"` // register, login, 2fa
	User      string `json:"u,omitempty"`
	Challenge string `json:"c"`
	Expires   int64  `json:"e"`
}

func (s *Server) signState(st passkeyState) (string, error) {
	key, err := s.sessionKey()
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(st)
	m := hmac.New(sha256.New, key)
	m.Write([]byte("flotila-webauthn:"))
	m.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil)), nil
}

func (s *Server) readState(tok, purpose string) (passkeyState, []byte, error) {
	var st passkeyState
	bad := errors.New("the passkey request expired or is not valid; try again")
	key, err := s.sessionKey()
	if err != nil {
		return st, nil, err
	}
	a, b, ok := strings.Cut(tok, ".")
	payload, err1 := base64.RawURLEncoding.DecodeString(a)
	tag, err2 := base64.RawURLEncoding.DecodeString(b)
	if !ok || err1 != nil || err2 != nil {
		return st, nil, bad
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte("flotila-webauthn:"))
	m.Write(payload)
	if !hmac.Equal(tag, m.Sum(nil)) || json.Unmarshal(payload, &st) != nil {
		return st, nil, bad
	}
	if st.Purpose != purpose || time.Now().Unix() > st.Expires {
		return st, nil, bad
	}
	ch, err := webauthn.UnB64(st.Challenge)
	if err != nil {
		return st, nil, bad
	}
	return st, ch, nil
}

func newState(purpose, user string) (passkeyState, []byte) {
	ch := webauthn.Challenge()
	return passkeyState{Purpose: purpose, User: user, Challenge: webauthn.B64(ch), Expires: time.Now().Add(passkeyTimeout).Unix()}, ch
}

type credDesc struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

func credList(u *auth.User) []credDesc {
	out := []credDesc{}
	for _, p := range u.Passkeys {
		out = append(out, credDesc{Type: "public-key", ID: p.ID})
	}
	return out
}

// requestOptions are PublicKeyCredentialRequestOptions (base64url fields).
func requestOptions(rp webauthn.RP, ch []byte, allow []credDesc, uv string) map[string]any {
	return map[string]any{
		"challenge": webauthn.B64(ch), "rpId": rp.ID, "timeout": passkeyTimeout.Milliseconds(),
		"userVerification": uv, "allowCredentials": allow,
	}
}

// passkey2FA is what a password sign-in returns when a passkey may stand
// in for the code: the request for navigator.credentials.get().
func (s *Server) passkey2FA(r *http.Request, u *auth.User) (map[string]any, error) {
	st, ch := newState("2fa", u.Name)
	tok, err := s.signState(st)
	if err != nil {
		return nil, err
	}
	return map[string]any{"state": tok, "options": requestOptions(rpFor(r), ch, credList(u), "preferred")}, nil
}

type passkeyView struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Synced   bool      `json:"synced"`
	Created  time.Time `json:"created"`
	LastUsed time.Time `json:"last_used,omitzero"`
}

func passkeyViews(u *auth.User) []passkeyView {
	out := []passkeyView{}
	for _, p := range u.Passkeys {
		out = append(out, passkeyView{ID: p.ID, Name: p.Name, Synced: p.Synced, Created: p.Created, LastUsed: p.LastUsed})
	}
	return out
}

func (s *Server) listPasskeys(w http.ResponseWriter, r *http.Request) {
	u, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	writeJSON(w, passkeyViews(u))
}

// passkeyOptions starts a registration: creation options for the browser.
func (s *Server) passkeyOptions(w http.ResponseWriter, r *http.Request) {
	u, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	if u.PasskeyHandle == "" {
		b := make([]byte, 16)
		rand.Read(b)
		u.PasskeyHandle = webauthn.B64(b)
		if err := s.store.PutUser(u); err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	st, ch := newState("register", u.Name)
	tok, err := s.signState(st)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	rp := rpFor(r)
	params := []map[string]any{}
	for _, a := range webauthn.Algorithms {
		params = append(params, map[string]any{"type": "public-key", "alg": a})
	}
	writeJSON(w, map[string]any{"state": tok, "options": map[string]any{
		"challenge":        webauthn.B64(ch),
		"rp":               map[string]any{"id": rp.ID, "name": "flotila"},
		"user":             map[string]any{"id": u.PasskeyHandle, "name": u.Name, "displayName": u.Name},
		"pubKeyCredParams": params, "timeout": passkeyTimeout.Milliseconds(), "attestation": "none",
		"excludeCredentials":     credList(u),
		"authenticatorSelection": map[string]any{"residentKey": "required", "requireResidentKey": true, "userVerification": "preferred"},
	}})
}

type passkeyBody struct {
	State     string `json:"state"`
	Name      string `json:"name"`
	Password  string `json:"password"`
	ID        string `json:"id"`
	ClientDat string `json:"client_data_json"`
	AuthData  string `json:"authenticator_data"`
	PublicKey string `json:"public_key"`
	Alg       int    `json:"public_key_algorithm"`
	Signature string `json:"signature"`
	Handle    string `json:"user_handle"`
}

func decodeFields(fields ...*string) ([][]byte, error) {
	out := make([][]byte, len(fields))
	for i, f := range fields {
		if *f == "" {
			out[i] = nil
			continue
		}
		b, err := webauthn.UnB64(*f)
		if err != nil {
			return nil, errors.New("a passkey field is not base64url")
		}
		out[i] = b
	}
	return out, nil
}

// addPasskey finishes a registration.
func (s *Server) addPasskey(w http.ResponseWriter, r *http.Request) {
	u, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var body passkeyBody
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if !s.recentSignIn(u, who(r).session) {
		if body.Password == "" {
			httpErr(w, 403, errors.New("enter your password (or sign in again) to add a passkey"))
			return
		}
		if s.logins.blocked("u:"+u.Name, loginMaxUser) {
			httpErr(w, http.StatusTooManyRequests, errors.New("too many failed attempts"))
			return
		}
		if !auth.CheckPassword(u.Hash, body.Password) {
			s.logins.failed("u:" + u.Name)
			httpErr(w, 403, errors.New("the password is wrong"))
			return
		}
	}
	st, ch, err := s.readState(body.State, "register")
	if err != nil || st.User != u.Name {
		httpErr(w, 422, errors.New("the passkey request expired or is not valid; try again"))
		return
	}
	f, err := decodeFields(&body.ID, &body.ClientDat, &body.AuthData, &body.PublicKey)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	cred, err := rpFor(r).Register(ch, webauthn.Registration{ID: f[0], ClientDataJSON: f[1], AuthData: f[2], PublicKey: f[3], Alg: body.Alg}, false)
	if err != nil {
		httpErr(w, 422, fmt.Errorf("passkey not accepted: %w", err))
		return
	}
	id := webauthn.B64(cred.ID)
	if slices.ContainsFunc(u.Passkeys, func(p auth.Passkey) bool { return p.ID == id }) {
		httpErr(w, 409, errors.New("this passkey is already registered"))
		return
	}
	if len(u.Passkeys) >= maxPasskeys {
		httpErr(w, 422, fmt.Errorf("at most %d passkeys per user", maxPasskeys))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "Passkey " + strconv.Itoa(len(u.Passkeys)+1)
	}
	if len(name) > 64 {
		name = name[:64]
	}
	p := auth.Passkey{ID: id, Name: name, PublicKey: webauthn.B64(cred.PublicKey), Alg: cred.Alg, SignCount: cred.SignCount, Synced: cred.BackupEligible, Created: time.Now().UTC()}
	u.Passkeys = append(u.Passkeys, p)
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, passkeyViews(&auth.User{Passkeys: []auth.Passkey{p}})[0])
}

// recentSignIn: the caller's session signed in or confirmed who they are
// (reauth.go) within passkeyRecent.
func (s *Server) recentSignIn(u *auth.User, sid string) bool {
	if sid == "" {
		return false
	}
	recs, err := s.store.Sessions(u.Name, sid)
	if err != nil {
		return false
	}
	i := slices.IndexFunc(recs, func(x store.SessionRec) bool { return x.ID == sid })
	return i >= 0 && time.Since(recs[i].Reauthed()) < passkeyRecent
}

func (s *Server) renamePasskey(w http.ResponseWriter, r *http.Request) {
	u, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 64 {
		httpErr(w, 422, errors.New("name: 1-64 characters"))
		return
	}
	i := slices.IndexFunc(u.Passkeys, func(p auth.Passkey) bool { return p.ID == r.PathValue("id") })
	if i < 0 {
		httpErr(w, 404, errors.New("no such passkey"))
		return
	}
	u.Passkeys[i].Name = name
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, passkeyViews(u)[i])
}

func (s *Server) deletePasskey(w http.ResponseWriter, r *http.Request) {
	u, ok := s.sessionUser(w, r)
	if !ok {
		return
	}
	n := len(u.Passkeys)
	u.Passkeys = slices.DeleteFunc(u.Passkeys, func(p auth.Passkey) bool { return p.ID == r.PathValue("id") })
	if len(u.Passkeys) == n {
		httpErr(w, 404, errors.New("no such passkey"))
		return
	}
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// resetPasskeys removes all of a user's passkeys (admin: a lost device).
func (s *Server) resetPasskeys(w http.ResponseWriter, r *http.Request) {
	u, err := s.store.GetUser(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	u.Passkeys, u.PasskeyUsed = nil, nil
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// passkeyLoginOptions starts a passwordless sign-in: any passkey of this
// site (the browser lets the user pick one), user verification required.
func (s *Server) passkeyLoginOptions(w http.ResponseWriter, r *http.Request) {
	st, ch := newState("login", "")
	tok, err := s.signState(st)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"state": tok, "options": requestOptions(rpFor(r), ch, []credDesc{}, "required")})
}

// passkeyLogin finishes a passwordless sign-in ("login" state) or the
// second step after a password ("2fa" state, issued only once the password
// was right).
func (s *Server) passkeyLogin(w http.ResponseWriter, r *http.Request) {
	var body passkeyBody
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	ip := s.clientIP(r)
	if s.logins.blocked("ip:"+ip, loginMaxIP) {
		w.Header().Set("Retry-After", "300")
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed sign-ins; try again in a few minutes"))
		return
	}
	purpose := "login"
	st, ch, err := s.readState(body.State, purpose)
	if err != nil {
		purpose = "2fa"
		if st, ch, err = s.readState(body.State, purpose); err != nil {
			httpErr(w, 401, err)
			return
		}
	}
	var u *auth.User
	fail := func(user string, why error) {
		s.logins.failed("ip:" + ip)
		if user != "" {
			s.logins.failed("u:" + user)
		}
		slog.Warn("passkey sign-in failed", "user", user, "ip", ip, "why", why)
		if u != nil { // a known account (signins.go)
			m := "passkey"
			if purpose == "2fa" {
				m = "password+passkey"
			}
			s.recordSignIn(r, u.Name, m, "failed", "passkey not accepted: "+why.Error())
		}
		httpErr(w, 401, errors.New("that passkey did not sign you in"))
	}
	f, err := decodeFields(&body.ID, &body.ClientDat, &body.AuthData, &body.Signature, &body.Handle)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	if purpose == "2fa" {
		if s.logins.blocked("u:"+st.User, loginMaxUser) {
			httpErr(w, http.StatusTooManyRequests, errors.New("too many failed sign-ins; try again in a few minutes"))
			return
		}
		u, err = s.store.GetUser(st.User)
	} else {
		u, err = s.userByHandle(webauthn.B64(f[4]))
	}
	if err != nil || u == nil {
		fail(st.User, errors.New("unknown user"))
		return
	}
	pa, err := s.verifyAssertion(r, u, ch, f, purpose == "login")
	if err != nil {
		fail(u.Name, err)
		return
	}
	if purpose == "login" && (len(f[4]) == 0 || webauthn.B64(f[4]) != u.PasskeyHandle) {
		fail(u.Name, errors.New("user handle does not match"))
		return
	}
	if u.Disabled {
		slog.Warn("login refused: disabled", "user", u.Name, "ip", ip)
		s.recordSignIn(r, u.Name, "passkey", "refused", "account disabled")
		httpErr(w, http.StatusForbidden, errors.New("this account is disabled"))
		return
	}
	fresh, err := s.acceptAssertion(u, pa, st.Expires)
	var ie internalError
	if errors.As(err, &ie) {
		httpErr(w, 500, ie.error)
		return
	}
	if err != nil {
		fail(u.Name, err)
		return
	}
	u = fresh
	method := "passkey"
	if purpose == "2fa" {
		method = "password+passkey"
	}
	if err := s.issueSession(w, r, u, method); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.recordSignIn(r, u.Name, method, "ok", "")
	slog.Info("audit", "user", u.Name, "via", "session", "method", "LOGIN", "ip", ip, "with", method)
	s.audit(u.Name, "LOGIN", r, http.StatusOK, method+" sign-in from "+ip)
	writeJSON(w, s.identityFor(u, "session", nil).view())
}

var errPasskeyReplayed = errors.New("passkey challenge replayed")

// internalError: a failure of flotila, not of the passkey (500).
type internalError struct{ error }

// verifiedAssertion: a passkey assertion whose signature checked out.
type verifiedAssertion struct {
	passkey string // the passkey's ID
	count   uint32 // its new signature counter
	used    string // the challenge's hash
}

// verifyAssertion checks a passkey assertion (fields: id, client data,
// authenticator data, signature, user handle) of u against the challenge
// ch, and that the challenge was not used before (as far as u says;
// acceptAssertion makes it final).
func (s *Server) verifyAssertion(r *http.Request, u *auth.User, ch []byte, f [][]byte, requireUV bool) (verifiedAssertion, error) {
	i := slices.IndexFunc(u.Passkeys, func(p auth.Passkey) bool { return p.ID == webauthn.B64(f[0]) })
	if i < 0 {
		return verifiedAssertion{}, errors.New("unknown passkey")
	}
	pk, _ := webauthn.UnB64(u.Passkeys[i].PublicKey)
	cred := &webauthn.Credential{ID: f[0], PublicKey: pk, Alg: u.Passkeys[i].Alg, SignCount: u.Passkeys[i].SignCount}
	count, _, err := rpFor(r).Verify(ch, cred, webauthn.Assertion{ID: f[0], ClientDataJSON: f[1], AuthData: f[2], Signature: f[3], UserHandle: f[4]}, requireUV)
	if err != nil {
		return verifiedAssertion{}, err
	}
	sum := sha256.Sum256(ch)
	used := hex.EncodeToString(sum[:])
	now := time.Now().Unix()
	for _, e := range u.PasskeyUsed {
		h, exp, _ := strings.Cut(e, "|")
		t, _ := strconv.ParseInt(exp, 10, 64)
		if now <= t && h == used {
			return verifiedAssertion{}, errors.New("challenge replayed")
		}
	}
	return verifiedAssertion{passkey: u.Passkeys[i].ID, count: count, used: used}, nil
}

// acceptAssertion records a verified assertion's challenge as used (until
// expires) and the passkey's counter, check-and-set, so the same assertion
// sent to two replicas at once is accepted once. Read-only: accepted
// without a record. An error is why it was refused, or an internalError.
func (s *Server) acceptAssertion(u *auth.User, pa verifiedAssertion, expires int64) (*auth.User, error) {
	if s.writable() != nil {
		return u, nil
	}
	now := time.Now()
	fresh, err := s.store.UpdateUser(u.Name, func(x *auth.User) error {
		keep := x.PasskeyUsed[:0]
		for _, e := range x.PasskeyUsed {
			h, exp, _ := strings.Cut(e, "|")
			t, _ := strconv.ParseInt(exp, 10, 64)
			if now.Unix() > t {
				continue
			}
			if h == pa.used {
				return errPasskeyReplayed
			}
			keep = append(keep, e)
		}
		j := slices.IndexFunc(x.Passkeys, func(p auth.Passkey) bool { return p.ID == pa.passkey })
		if j < 0 || x.Disabled {
			return errPasskeyReplayed
		}
		x.PasskeyUsed = append(keep, pa.used+"|"+strconv.FormatInt(expires, 10))
		x.Passkeys[j].SignCount, x.Passkeys[j].LastUsed = pa.count, now.UTC()
		return nil
	})
	if errors.Is(err, errPasskeyReplayed) {
		return nil, errors.New("challenge replayed or passkey removed")
	}
	if err != nil {
		return nil, internalError{err}
	}
	return fresh, nil
}

func (s *Server) userByHandle(handle string) (*auth.User, error) {
	if handle == "" {
		return nil, store.ErrNotFound
	}
	users, err := s.store.ListUsers()
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		if u.PasskeyHandle != "" && hmac.Equal([]byte(u.PasskeyHandle), []byte(handle)) {
			return u, nil
		}
	}
	return nil, store.ErrNotFound
}
