package server

// Single sign-on: OpenID Connect (any issuer) and GitHub (OAuth 2). The
// browser goes /api/sso/<p>/login → provider → /api/sso/<p>/callback, which
// signs the user in with the same session cookie as a password login.
//
// The ID token is taken straight from the provider's token endpoint over
// TLS, so its issuer is authenticated by TLS and the signature need not be
// checked (OpenID Connect Core 3.1.3.7, item 6); iss, aud, azp, exp and
// nonce still are. PKCE and a signed, short-lived state cookie bind the
// callback to the browser that started the sign-in.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/netguard"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	ssoCookie = "flotila_sso"
	ssoTTL    = 10 * time.Minute
)

// GitHub endpoints; tests point them at a fake.
var (
	githubAuthURL  = "https://github.com/login/oauth/authorize"
	githubTokenURL = "https://github.com/login/oauth/access_token"
	githubAPI      = "https://api.github.com"
)

// ssoHTTP: discovery, tokens, user info and SAML metadata of an admin's
// providers (private networks allowed, never loopback or metadata).
var ssoHTTP = netguard.Private.Client(15 * time.Second)

var ssoNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)

// ---- admin: providers ----

type ssoView struct {
	store.SSOProvider
	HasSecret bool   `json:"has_secret"`
	Callback  string `json:"callback"` // the redirect URI (SAML: the ACS URL) to register at the provider
	// SAML: the service provider's entity ID, which is also its metadata URL.
	EntityID string `json:"entity_id,omitempty"`
	// SCIM: provisioning is on; its base URL for the identity provider.
	SCIM    bool   `json:"scim"`
	SCIMURL string `json:"scim_url"`
}

func viewSSO(r *http.Request, p *store.SSOProvider) ssoView {
	v := ssoView{SSOProvider: *p, HasSecret: p.ClientSecret != "", Callback: callbackURL(r, p.Name),
		SCIM: p.SCIMHash != "", SCIMURL: publicBase(r) + "/api/scim/" + p.Name + "/v2"}
	if p.Kind == "saml" {
		v.EntityID = samlEntityID(r, p.Name)
	}
	v.ClientSecret, v.SCIMHash = "", ""
	return v
}

func (s *Server) listSSOProviders(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.ListSSO()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []ssoView{}
	for _, p := range ps {
		out = append(out, viewSSO(r, p))
	}
	writeJSON(w, out)
}

func (s *Server) putSSOProvider(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var p store.SSOProvider
	if err := json.NewDecoder(io.LimitReader(r.Body, 16384)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	p.Name = name
	old, err := s.store.GetSSO(name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if p.ClientSecret == "" && old != nil {
		p.ClientSecret = old.ClientSecret // write-only: omitted keeps
	}
	p.SCIMHash = ""
	if old != nil {
		p.SCIMHash = old.SCIMHash // set by its own endpoint
	}
	if p.Kind == "saml" {
		if p.MetadataURL != "" {
			md, err := fetchMetadata(r.Context(), p.MetadataURL)
			if err != nil {
				httpErr(w, 422, fmt.Errorf("metadata_url: %w", err))
				return
			}
			p.Metadata = md
		} else if p.Metadata == "" && old != nil {
			p.Metadata = old.Metadata
		}
	}
	if err := validSSO(&p); err != nil {
		httpErr(w, 422, err)
		return
	}
	if len(p.GroupMappings) > 0 {
		teams, err := s.store.ListTeams()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if err := checkMappingTeams(p.GroupMappings, teams); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	if p.Kind == "oidc" {
		if _, err := discover(r.Context(), p.Issuer); err != nil {
			httpErr(w, 422, fmt.Errorf("issuer: %w", err))
			return
		}
	}
	if err := s.store.PutSSO(&p); err != nil {
		httpErr(w, 500, err)
		return
	}
	if old != nil && !slices.Equal(old.GroupMappings, p.GroupMappings) {
		// Changed mappings apply now, from each user's last sign-in.
		if err := s.resyncSSOGroups(p.Name, &p, who(r).Name); err != nil {
			slog.Warn("sso groups resync", "provider", p.Name, "err", err)
			httpErr(w, 500, fmt.Errorf("saved, but applying the mappings failed for some users (they apply at the next sign-in): %w", err))
			return
		}
	}
	writeJSON(w, viewSSO(r, &p))
}

func validSSO(p *store.SSOProvider) error {
	if !ssoNameRe.MatchString(p.Name) || p.Name == "providers" {
		return fmt.Errorf("name %q: 2-31 lowercase letters, digits, dashes", p.Name)
	}
	switch p.Kind {
	case "oidc":
		u, err := url.Parse(p.Issuer)
		if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname()))) {
			return errors.New("issuer: an https URL, e.g. https://accounts.google.com")
		}
		p.Issuer = strings.TrimRight(p.Issuer, "/")
		if len(p.Orgs) > 0 {
			return errors.New("orgs: only for kind github (oidc: use groups)")
		}
	case "github":
		p.Issuer = ""
		if len(p.Groups) > 0 {
			return errors.New("groups: only for kind oidc (github: use orgs)")
		}
	case "saml":
		p.Issuer, p.ClientID, p.ClientSecret, p.Scopes = "", "", "", nil
		if len(p.Orgs) > 0 {
			return errors.New("orgs: only for kind github (saml: use groups)")
		}
		if _, err := parseIdPMetadata(p.Metadata); err != nil {
			return fmt.Errorf("metadata: %w", err)
		}
	default:
		return fmt.Errorf("kind %q: oidc, github or saml", p.Kind)
	}
	if p.Kind != "saml" && (strings.TrimSpace(p.ClientID) == "" || p.ClientSecret == "") {
		return errors.New("client_id and client_secret are required")
	}
	if p.AutoCreate != "" && !auth.Role(p.AutoCreate).Valid() {
		return fmt.Errorf("auto_create %q: empty or a role (viewer, deployer, admin)", p.AutoCreate)
	}
	ms, err := validGroupMappings(p.GroupMappings)
	if err != nil {
		return err
	}
	p.GroupMappings = ms
	if len(ms) == 0 {
		p.GroupMappings = nil
	}
	if p.AutoCreate != "" && len(p.Domains)+len(p.Orgs)+len(p.Groups) == 0 {
		return errors.New("auto_create lets anyone the provider knows in: limit it with domains, orgs or groups")
	}
	for i, d := range p.Domains {
		p.Domains[i] = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d), "@"))
	}
	for i, o := range p.Orgs {
		p.Orgs[i] = strings.ToLower(strings.TrimSpace(o))
	}
	if len(p.Title) > 40 {
		return errors.New("title: at most 40 characters")
	}
	return nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) deleteSSOProvider(w http.ResponseWriter, r *http.Request) {
	if _, err := s.store.GetSSO(r.PathValue("name")); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	// Take back what its group mappings gave first.
	if err := s.resyncSSOGroups(r.PathValue("name"), nil, who(r).Name); err != nil {
		httpErr(w, 500, fmt.Errorf("removing what the group mappings gave: %w", err))
		return
	}
	if err := s.store.DeleteSSO(r.PathValue("name")); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// publicSSO lists the sign-in buttons (no auth: the login page needs it).
func (s *Server) publicSSO(w http.ResponseWriter, _ *http.Request) {
	ps, err := s.store.ListSSO()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []map[string]string{}
	for _, p := range ps {
		t := p.Title
		if t == "" {
			t = p.Name
		}
		out = append(out, map[string]string{"name": p.Name, "title": t, "kind": p.Kind})
	}
	writeJSON(w, out)
}

// ---- the sign-in ----

// publicBase is the URL the browser reaches flotila at. FLOTILA_PUBLIC_URL
// overrides what the request says (Host and X-Forwarded-Proto from the edge).
func publicBase(r *http.Request) string {
	if u := strings.TrimRight(os.Getenv("FLOTILA_PUBLIC_URL"), "/"); u != "" {
		return u
	}
	scheme := "http"
	if isHTTPS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func callbackURL(r *http.Request, provider string) string {
	return publicBase(r) + "/api/sso/" + provider + "/callback"
}

type ssoState struct {
	Provider string `json:"p"`
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Expires  int64  `json:"e"`
	// Invite: the token of an invite accepted with this sign-in, and the
	// username chosen for it ("" = one from the identity).
	Invite string `json:"i,omitempty"`
	User   string `json:"u,omitempty"`
	// Reauth: a step-up confirmation (reauth.go) of this signed-in user's
	// session ("" for a session without a record) instead of a sign-in;
	// Return: the UI page to go back to.
	Reauth        string `json:"r,omitempty"`
	ReauthSession string `json:"rs,omitempty"`
	Return        string `json:"rt,omitempty"`
}

// reauthState reads ?reauth=1&return=#/… of an SSO round trip that
// confirms the signed-in session's user (the session cookie is sent: the
// UI's own link). "" = not a confirmation.
func (s *Server) reauthState(r *http.Request, key []byte) (user, sid, ret, msg string) {
	if r.URL.Query().Get("reauth") == "" {
		return "", "", "", ""
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return "", "", "", "sign in first"
	}
	sess, err := auth.VerifySession(key, c.Value, time.Now())
	if err != nil {
		return "", "", "", "sign in first"
	}
	ret = r.URL.Query().Get("return")
	if !strings.HasPrefix(ret, "#/") || len(ret) > 512 || strings.ContainsAny(ret, "\r\n") {
		ret = ""
	}
	return sess.User, sess.ID, ret, ""
}

// inviteState reads ?invite=&username= of a sign-in that accepts an
// invite and checks both; "" = not an invite.
func (s *Server) inviteState(r *http.Request) (token, user, msg string) {
	token = r.URL.Query().Get("invite")
	if token == "" {
		return "", "", ""
	}
	ip := s.clientIP(r)
	if s.logins.blocked("ip:"+ip, loginMaxIP) {
		return "", "", "too many failed attempts; try again in a few minutes"
	}
	var inv *store.Invite
	if inviteTokenRe.MatchString(token) {
		inv, _ = s.store.InviteByToken(token)
	}
	if inv == nil || inv.Expired(time.Now()) {
		s.logins.failed("ip:" + ip)
		return "", "", errNoInvite.Error()
	}
	user = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("username")))
	if user != "" {
		if err := auth.ValidUsername(user); err != nil {
			return "", "", err.Error()
		}
		if user == "root" || user == "dev" {
			return "", "", "that username is reserved"
		}
		if _, err := s.store.GetUser(user); err == nil {
			return "", "", "the username " + user + " is taken; pick another"
		}
	}
	return token, user, ""
}

func randToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func signBlob(key []byte, label string, v any) string {
	b, _ := json.Marshal(v)
	h := hmac.New(sha256.New, key)
	h.Write([]byte(label + "\n"))
	h.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func verifyBlob(key []byte, label, s string, v any) error {
	a, t, ok := strings.Cut(s, ".")
	b, err := base64.RawURLEncoding.DecodeString(a)
	tag, err2 := base64.RawURLEncoding.DecodeString(t)
	if !ok || err != nil || err2 != nil {
		return errors.New("malformed")
	}
	h := hmac.New(sha256.New, key)
	h.Write([]byte(label + "\n"))
	h.Write(b)
	if !hmac.Equal(tag, h.Sum(nil)) {
		return errors.New("bad signature")
	}
	return json.Unmarshal(b, v)
}

func (s *Server) ssoLogin(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetSSO(r.PathValue("name"))
	if err != nil {
		ssoFail(w, r, "unknown sign-in provider")
		return
	}
	key, err := s.sessionKey()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	invite, invUser, msg := s.inviteState(r)
	if msg != "" {
		ssoFail(w, r, msg)
		return
	}
	reUser, reSID, reRet, msg := s.reauthState(r, key)
	if msg != "" {
		ssoFail(w, r, msg)
		return
	}
	base := ssoState{Provider: p.Name, Expires: time.Now().Add(ssoTTL).Unix(), Invite: invite, User: invUser,
		Reauth: reUser, ReauthSession: reSID, Return: reRet}
	if reUser != "" {
		base.Invite, base.User = "", ""
	}
	if p.Kind == "saml" {
		s.samlLogin(w, r, p, key, base)
		return
	}
	st := base
	st.State, st.Nonce, st.Verifier = randToken(), randToken(), randToken()
	sum := sha256.Sum256([]byte(st.Verifier))
	q := url.Values{
		"client_id":             {p.ClientID},
		"redirect_uri":          {callbackURL(r, p.Name)},
		"state":                 {st.State},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	var authURL string
	switch p.Kind {
	case "oidc":
		d, err := discover(r.Context(), p.Issuer)
		if err != nil {
			slog.Warn("sso discovery", "provider", p.Name, "err", err)
			ssoFail(w, r, "the sign-in provider is not reachable")
			return
		}
		q.Set("response_type", "code")
		q.Set("scope", strings.Join(slices.Compact(slices.Sorted(slices.Values(append([]string{"openid", "email", "profile"}, p.Scopes...)))), " "))
		q.Set("nonce", st.Nonce)
		if st.Reauth != "" {
			// A fresh authentication at the provider, not its session.
			q.Set("prompt", "login")
			q.Set("max_age", "0")
		}
		authURL = d.AuthorizationEndpoint
	case "github":
		scopes := []string{"read:user", "user:email"}
		if len(p.Orgs) > 0 || len(p.GroupMappings) > 0 {
			scopes = append(scopes, "read:org")
		}
		q.Set("scope", strings.Join(append(scopes, p.Scopes...), " "))
		q.Set("allow_signup", "false")
		authURL = githubAuthURL
	}
	http.SetCookie(w, &http.Cookie{
		Name: ssoCookie, Value: signBlob(key, "flotila-sso-v1", st), Path: "/api/sso/",
		MaxAge: int(ssoTTL.Seconds()), HttpOnly: true, Secure: isHTTPS(r),
		// Lax: the cookie must come back on the provider's top-level redirect.
		SameSite: http.SameSiteLaxMode,
	})
	sep := "?"
	if strings.Contains(authURL, "?") {
		sep = "&"
	}
	http.Redirect(w, r, authURL+sep+q.Encode(), http.StatusFound)
}

// ssoFail sends the browser back to the login page with a message.
func ssoFail(w http.ResponseWriter, r *http.Request, msg string) {
	http.SetCookie(w, &http.Cookie{Name: ssoCookie, Path: "/api/sso/", MaxAge: -1, HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/?sso_error="+url.QueryEscape(msg), http.StatusFound)
}

// ssoIdentity is who the provider says signed in.
type ssoIdentity struct {
	Subject string   // stable id at the provider
	Key     string   // what admins link users by: email (oidc) or login (github)
	Name    string   // suggested username
	Emails  []string // verified emails
	Groups  []string // oidc groups claim / github orgs
}

func (s *Server) ssoCallback(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	p, err := s.store.GetSSO(name)
	if err != nil {
		ssoFail(w, r, "unknown sign-in provider")
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		ssoFail(w, r, "the provider refused: "+e)
		return
	}
	if p.Kind == "saml" {
		s.samlFinish(w, r, p)
		return
	}
	key, err := s.sessionKey()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var st ssoState
	c, err := r.Cookie(ssoCookie)
	if err != nil || verifyBlob(key, "flotila-sso-v1", c.Value, &st) != nil || st.Provider != name ||
		time.Now().Unix() > st.Expires || !hmac.Equal([]byte(st.State), []byte(r.URL.Query().Get("state"))) {
		ssoFail(w, r, "the sign-in expired or was started in another browser; try again")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		ssoFail(w, r, "the provider sent no code")
		return
	}
	ip := s.clientIP(r)
	if s.logins.blocked("ip:"+ip, loginMaxIP) {
		ssoFail(w, r, "too many failed sign-ins; try again in a few minutes")
		return
	}
	var id *ssoIdentity
	switch p.Kind {
	case "oidc":
		id, err = oidcExchange(r.Context(), p, code, callbackURL(r, name), st)
	case "github":
		id, err = githubExchange(r.Context(), p, code, callbackURL(r, name), st)
	default:
		err = fmt.Errorf("kind %q", p.Kind)
	}
	if err != nil {
		slog.Warn("sso failed", "provider", name, "ip", ip, "err", err)
		ssoFail(w, r, "sign-in failed at the provider")
		return
	}
	s.finishSSO(w, r, p, id, st)
}

// finishSSO signs in the identity a provider vouched for: limits, the
// linked (or a new) account, the session. With an invite in the state,
// the account is the invite's, made for this identity (the provider's
// limits still apply; auto_create plays no part).
func (s *Server) finishSSO(w http.ResponseWriter, r *http.Request, p *store.SSOProvider, id *ssoIdentity, st ssoState) {
	name, ip := p.Name, s.clientIP(r)
	// Accounts are found by the subject first: an empty one would match
	// every account not pinned to this provider yet.
	if strings.TrimSpace(id.Subject) == "" {
		s.logins.failed("ip:" + ip)
		slog.Warn("sso refused: no subject", "provider", name, "ip", ip)
		ssoFail(w, r, "the sign-in provider did not say who signed in (no subject)")
		return
	}
	if msg := ssoAllowed(p, id); msg != "" {
		s.logins.failed("ip:" + ip)
		slog.Warn("sso refused", "provider", name, "who", id.Key, "ip", ip, "why", msg)
		ssoFail(w, r, msg)
		return
	}
	var u *auth.User
	var err error
	if st.Reauth != "" {
		s.finishReauthSSO(w, r, p, id, st)
		return
	}
	if st.Invite != "" {
		u, err = s.acceptInviteSSO(r, p, id, st.Invite, st.User)
	} else {
		u, err = s.ssoUser(p, id)
	}
	if err != nil {
		s.logins.failed("ip:" + ip)
		slog.Warn("sso refused", "provider", name, "who", id.Key, "ip", ip, "why", err)
		ssoFail(w, r, err.Error())
		return
	}
	// Group mappings: teams and project roles follow the groups the
	// provider sent now. A failed sync refuses the sign-in, so a role the
	// provider took away cannot outlive it.
	ssoUserMu.Lock()
	matched, synced, err := s.syncSSOSignIn(p, u, id.Groups)
	ssoUserMu.Unlock()
	if err != nil {
		slog.Warn("sso groups sync", "provider", name, "user", u.Name, "err", err)
		ssoFail(w, r, "your groups could not be applied; try again")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: ssoCookie, Path: "/api/sso/", MaxAge: -1, HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
	if err := s.issueSession(w, r, u, "sso:"+name); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.recordSignInEntry(r, u.Name, store.SignIn{Method: "sso:" + name, Result: "ok", Groups: matched, Synced: synced})
	slog.Info("audit", "user", u.Name, "via", "sso:"+name, "method", "LOGIN", "who", id.Key, "ip", ip)
	s.audit(u.Name, "LOGIN", r, http.StatusOK, "sign-in with "+name+" from "+ip)
	http.Redirect(w, r, "/", http.StatusFound)
}

// ssoAllowed applies the provider's domain/org/group limits; "" = allowed.
func ssoAllowed(p *store.SSOProvider, id *ssoIdentity) string {
	if len(p.Domains) > 0 {
		ok := false
		for _, e := range id.Emails {
			_, dom, _ := strings.Cut(strings.ToLower(e), "@")
			ok = ok || slices.Contains(p.Domains, dom)
		}
		if !ok {
			return "your account's email domain is not allowed here"
		}
	}
	if len(p.Orgs) > 0 && !slices.ContainsFunc(id.Groups, func(g string) bool { return slices.Contains(p.Orgs, strings.ToLower(g)) }) {
		return "you are not in an allowed GitHub organisation"
	}
	if len(p.Groups) > 0 && !slices.ContainsFunc(id.Groups, func(g string) bool { return slices.Contains(p.Groups, g) }) {
		return "you are not in an allowed group"
	}
	return ""
}

var ssoUserMu sync.Mutex

// ssoUser finds the account linked to the identity, or creates one when the
// provider allows it. A link is pinned to the provider's subject on first use.
func (s *Server) ssoUser(p *store.SSOProvider, id *ssoIdentity) (*auth.User, error) {
	if strings.TrimSpace(id.Subject) == "" {
		return nil, errors.New("the sign-in provider did not say who signed in (no subject)")
	}
	ssoUserMu.Lock()
	defer ssoUserMu.Unlock()
	us, err := s.store.ListUsers()
	if err != nil {
		return nil, err
	}
	var match *auth.User
	for _, u := range us {
		if u.SSOSubject[p.Name] == id.Subject {
			match = u
			break
		}
	}
	if match == nil {
		for _, u := range us {
			if k := u.SSO[p.Name]; k != "" && strings.EqualFold(k, id.Key) {
				if sub := u.SSOSubject[p.Name]; sub != "" && sub != id.Subject {
					return nil, errors.New("this account is linked to a different identity; ask an admin")
				}
				match = u
				break
			}
		}
	}
	if match != nil && match.Disabled {
		return nil, errors.New("this account is disabled")
	}
	if match != nil {
		if match.SSOSubject[p.Name] != id.Subject || !strings.EqualFold(match.SSO[p.Name], id.Key) {
			if match.SSOSubject == nil {
				match.SSOSubject = map[string]string{}
			}
			if match.SSO == nil {
				match.SSO = map[string]string{}
			}
			match.SSOSubject[p.Name], match.SSO[p.Name] = id.Subject, id.Key
			if err := s.writable(); err != nil {
				return nil, err
			}
			if err := s.store.PutUser(match); err != nil {
				return nil, err
			}
		}
		return match, nil
	}
	if p.AutoCreate == "" {
		return nil, fmt.Errorf("no flotila account is linked to %s; ask an admin to add you", id.Key)
	}
	name := freeUsername(us, usernameFrom(id.Name))
	u := &auth.User{
		Name: name, Role: auth.Role(p.AutoCreate), Created: time.Now().UTC(),
		SSO: map[string]string{p.Name: id.Key}, SSOSubject: map[string]string{p.Name: id.Subject},
	}
	if err := s.writable(); err != nil {
		return nil, err
	}
	if err := s.store.PutUser(u); err != nil {
		return nil, err
	}
	slog.Info("audit", "user", u.Name, "via", "sso:"+p.Name, "method", "CREATE-USER", "role", u.Role, "who", id.Key)
	return u, nil
}

var notName = regexp.MustCompile(`[^a-z0-9-]+`)

// usernameFrom turns "Jane.Doe@x.com" or "Octo_Cat" into a valid username.
func usernameFrom(s string) string {
	s, _, _ = strings.Cut(strings.ToLower(s), "@")
	s = strings.Trim(notName.ReplaceAllString(s, "-"), "-")
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		s = "u-" + s
	}
	if len(s) > 31 {
		s = strings.TrimRight(s[:31], "-")
	}
	if len(s) < 2 {
		s += "-user"
	}
	return s
}

// ---- OpenID Connect ----

type discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	fetched               time.Time
}

var discoCache sync.Map // issuer → *discovery

func discover(ctx context.Context, issuer string) (*discovery, error) {
	if v, ok := discoCache.Load(issuer); ok && time.Since(v.(*discovery).fetched) < time.Hour {
		return v.(*discovery), nil
	}
	var d discovery
	if err := getJSON(ctx, issuer+"/.well-known/openid-configuration", "", &d); err != nil {
		return nil, err
	}
	if strings.TrimRight(d.Issuer, "/") != issuer {
		return nil, fmt.Errorf("discovery says issuer %q, configured %q", d.Issuer, issuer)
	}
	if d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" {
		return nil, errors.New("discovery document lacks endpoints")
	}
	d.fetched = time.Now()
	discoCache.Store(issuer, &d)
	return &d, nil
}

func oidcExchange(ctx context.Context, p *store.SSOProvider, code, redirect string, st ssoState) (*ssoIdentity, error) {
	d, err := discover(ctx, p.Issuer)
	if err != nil {
		return nil, err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect}, "code_verifier": {st.Verifier}}
	req, _ := http.NewRequestWithContext(ctx, "POST", d.TokenEndpoint, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(url.QueryEscape(p.ClientID), url.QueryEscape(p.ClientSecret))
	var tok struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	if err := doJSON(req, &tok); err != nil {
		return nil, fmt.Errorf("token endpoint: %w", err)
	}
	if tok.IDToken == "" {
		return nil, fmt.Errorf("token endpoint returned no id_token (%s)", tok.Error)
	}
	parts := strings.Split(tok.IDToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("id_token is not a JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("id_token payload: %w", err)
	}
	var c struct {
		Iss           string   `json:"iss"`
		Sub           string   `json:"sub"`
		Aud           audience `json:"aud"`
		Azp           string   `json:"azp"`
		Exp           float64  `json:"exp"`
		Nonce         string   `json:"nonce"`
		Email         string   `json:"email"`
		EmailVerified any      `json:"email_verified"`
		Preferred     string   `json:"preferred_username"`
		Groups        []string `json:"groups"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("id_token claims: %w", err)
	}
	switch {
	case strings.TrimRight(c.Iss, "/") != p.Issuer:
		return nil, fmt.Errorf("id_token iss %q", c.Iss)
	case !slices.Contains(c.Aud, p.ClientID):
		return nil, errors.New("id_token is not for this client")
	case len(c.Aud) > 1 && c.Azp != p.ClientID:
		return nil, errors.New("id_token azp is not this client")
	case time.Now().After(time.Unix(int64(c.Exp), 0).Add(time.Minute)):
		return nil, errors.New("id_token expired")
	case !hmac.Equal([]byte(c.Nonce), []byte(st.Nonce)):
		return nil, errors.New("id_token nonce mismatch")
	case c.Sub == "":
		return nil, errors.New("id_token has no sub")
	}
	id := &ssoIdentity{Subject: c.Sub, Key: strings.ToLower(c.Email), Groups: c.Groups}
	if c.Email != "" && (c.EmailVerified == true || c.EmailVerified == "true") {
		id.Emails = []string{strings.ToLower(c.Email)}
	} else {
		// An unverified email must not match a link or pass a domain check.
		id.Key = ""
	}
	id.Name = c.Preferred
	if id.Name == "" {
		id.Name = c.Email
	}
	if id.Name == "" {
		id.Name = "user"
	}
	if id.Key == "" {
		id.Key = c.Sub
	}
	return id, nil
}

// audience is the aud claim: a string or a list.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = []string{one}
		return nil
	}
	var many []string
	err := json.Unmarshal(b, &many)
	*a = many
	return err
}

// ---- GitHub ----

func githubExchange(ctx context.Context, p *store.SSOProvider, code, redirect string, st ssoState) (*ssoIdentity, error) {
	form := url.Values{"client_id": {p.ClientID}, "client_secret": {p.ClientSecret}, "code": {code}, "redirect_uri": {redirect}, "code_verifier": {st.Verifier}}
	req, _ := http.NewRequestWithContext(ctx, "POST", githubTokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := doJSON(req, &tok); err != nil {
		return nil, fmt.Errorf("token: %w", err)
	}
	if tok.AccessToken == "" {
		return nil, fmt.Errorf("no access token (%s)", tok.Error)
	}
	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if err := getJSON(ctx, githubAPI+"/user", tok.AccessToken, &user); err != nil {
		return nil, fmt.Errorf("user: %w", err)
	}
	if user.ID == 0 || user.Login == "" {
		return nil, errors.New("user: no id")
	}
	id := &ssoIdentity{Subject: fmt.Sprint(user.ID), Key: strings.ToLower(user.Login), Name: user.Login}
	if len(p.Domains) > 0 {
		var emails []struct {
			Email    string `json:"email"`
			Verified bool   `json:"verified"`
		}
		if err := getJSON(ctx, githubAPI+"/user/emails", tok.AccessToken, &emails); err != nil {
			return nil, fmt.Errorf("emails: %w", err)
		}
		for _, e := range emails {
			if e.Verified {
				id.Emails = append(id.Emails, strings.ToLower(e.Email))
			}
		}
	}
	if len(p.Orgs) > 0 || len(p.GroupMappings) > 0 {
		var orgs []struct {
			Login string `json:"login"`
		}
		if err := getJSON(ctx, githubAPI+"/user/orgs?per_page=100", tok.AccessToken, &orgs); err != nil {
			return nil, fmt.Errorf("orgs: %w", err)
		}
		for _, o := range orgs {
			id.Groups = append(id.Groups, o.Login)
		}
	}
	return id, nil
}

// ---- HTTP helpers ----

func getJSON(ctx context.Context, u, bearer string, v any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	return doJSON(req, v)
}

func doJSON(req *http.Request, v any) error {
	req.Header.Set("User-Agent", "flotila")
	res, err := ssoHTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(b[:min(len(b), 200)])))
	}
	return json.Unmarshal(b, v)
}
