package server

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const sessionCookie = "flotila_session"

// identity is who a request acts as.
type identity struct {
	Name string    `json:"name"`
	Role auth.Role `json:"role"`
	// Via: "session" (cookie), "token" (user API token), "root"
	// (FLOTILA_TOKEN, break-glass admin) or "open" (dev: no token, no users).
	Via string `json:"via"`
	// Projects: non-empty limits the user to these projects.
	Projects []string `json:"projects,omitempty"`
}

// sees reports whether the identity may touch a resource of this project.
func (id identity) sees(project string) bool {
	return len(id.Projects) == 0 || slices.Contains(id.Projects, project)
}

// outOfScope is true when a project-limited user addresses an existing app
// or database of another project. New names pass: the handler checks the
// project in the body.
func (s *Server) outOfScope(id identity, r *http.Request) bool {
	name := r.PathValue("name")
	if len(id.Projects) == 0 || name == "" {
		return false
	}
	switch {
	case strings.HasPrefix(r.URL.Path, "/api/apps/"):
		a, err := s.store.Get(name)
		return err == nil && !id.sees(a.Project)
	case strings.HasPrefix(r.URL.Path, "/api/dbs/"):
		d, err := s.store.GetDB(name)
		return err == nil && !id.sees(d.Project)
	}
	return false
}

type idKey struct{}

func who(r *http.Request) identity {
	id, _ := r.Context().Value(idKey{}).(identity)
	return id
}

// need wraps a handler: authenticate, require a role, audit-log writes.
func (s *Server) need(role auth.Role, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := s.authenticate(r)
		if err != nil {
			httpErr(w, http.StatusUnauthorized, err)
			return
		}
		if !id.Role.Allows(role) {
			httpErr(w, http.StatusForbidden, fmt.Errorf("role %q cannot do this (needs %s)", id.Role, role))
			return
		}
		if s.outOfScope(id, r) {
			httpErr(w, http.StatusForbidden, errors.New("not in your projects"))
			return
		}
		if r.Method != http.MethodGet && !readOnlyAllowed(r) {
			if err := s.writable(); err != nil {
				w.Header().Set("Retry-After", "30")
				httpErr(w, http.StatusServiceUnavailable, err)
				return
			}
		}
		if r.Context().Value(mcpCtx{}) != nil {
			id.Via += "+mcp" // a tool of an AI agent (server/mcp.go)
		}
		r = r.WithContext(context.WithValue(r.Context(), idKey{}, id))
		if r.Method == http.MethodGet {
			h(w, r)
			return
		}
		slog.Info("audit", "user", id.Name, "via", id.Via, "method", r.Method, "path", r.URL.Path)
		sw := &statusWriter{ResponseWriter: w}
		h(sw, r)
		if !readOnlyAllowed(r) || r.URL.Path == "/api/system/restore" { // not plans and dry runs
			s.audit(id.Name, r.Method, r, cmp.Or(sw.code, http.StatusOK), "via "+id.Via)
		}
	}
}

var errUnauth = errors.New("unauthorized")

func (s *Server) authenticate(r *http.Request) (identity, error) {
	h := r.Header.Get("Authorization")
	if h == "" && isWebsocket(r) {
		if t := bearerSubprotocol(r); t != "" {
			h = "Bearer " + t
		}
	}
	if h != "" {
		tok := strings.TrimPrefix(h, "Bearer ")
		if s.token != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) == 1 {
			return identity{Name: "root", Role: auth.Admin, Via: "root"}, nil
		}
		user, id, secret, ok := auth.ParseToken(tok)
		if !ok {
			return identity{}, errUnauth
		}
		rec, err := s.store.GetToken(user, id)
		if err != nil || !rec.Check(secret) {
			return identity{}, errUnauth
		}
		u, err := s.store.GetUser(user)
		if err != nil {
			return identity{}, errUnauth
		}
		return identity{Name: u.Name, Role: u.Role, Via: "token", Projects: u.Projects}, nil
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		key, err := s.sessionKey()
		if err != nil {
			return identity{}, err
		}
		sess, err := auth.VerifySession(key, c.Value, time.Now())
		if err != nil {
			return identity{}, errUnauth
		}
		// The cookie is SameSite=Strict; also refuse cross-origin writes and
		// websockets (browsers send cookies on cross-site websocket opens).
		if (r.Method != http.MethodGet || isWebsocket(r)) && !sameOrigin(r) {
			return identity{}, errors.New("cross-origin request refused")
		}
		u, err := s.store.GetUser(sess.User)
		if err != nil || u.Gen != sess.Gen {
			return identity{}, errUnauth
		}
		return identity{Name: u.Name, Role: u.Role, Via: "session", Projects: u.Projects}, nil
	}
	// Dev mode: no root token and no users yet.
	if s.token == "" {
		if has, err := s.store.HasUsers(); err == nil && !has {
			return identity{Name: "dev", Role: auth.Admin, Via: "open"}, nil
		}
	}
	return identity{}, errUnauth
}

func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return r.Header.Get("Sec-Fetch-Site") == "" || r.Header.Get("Sec-Fetch-Site") == "same-origin"
	}
	u, err := url.Parse(o)
	return err == nil && u.Host == r.Host
}

func (s *Server) sessionKey() ([]byte, error) {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	if s.key != nil {
		return s.key, nil
	}
	k, err := s.store.SessionKey()
	if err == nil {
		s.key = k
	}
	return k, err
}

// ---- login throttling (per replica, in memory) ----

type limiter struct {
	mu   sync.Mutex
	fail map[string][]time.Time
}

// Failed logins allowed per window: few per account, more per address (many
// people can share one office IP). FLOTILA_TOKEN is never throttled.
const (
	loginWindow  = 5 * time.Minute
	loginMaxUser = 5
	loginMaxIP   = 20
)

// blocked reports whether key has max or more recent failures.
func (l *limiter) blocked(key string, max int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cut := time.Now().Add(-loginWindow)
	f := l.fail[key]
	for len(f) > 0 && f[0].Before(cut) {
		f = f[1:]
	}
	if len(f) == 0 {
		delete(l.fail, key)
	} else {
		l.fail[key] = f
	}
	return len(f) >= max
}

func (l *limiter) failed(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail == nil {
		l.fail = map[string][]time.Time{}
	}
	if len(l.fail) > 10000 { // bound memory under a spray of usernames
		l.fail = map[string][]time.Time{}
	}
	l.fail[key] = append(l.fail[key], time.Now())
}

func clientIP(r *http.Request) string {
	// Behind the edge (Caddy) the peer is the proxy; it sets X-Forwarded-For.
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

// ---- handlers ----

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ Username, Password, Code string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	name := strings.ToLower(strings.TrimSpace(body.Username))
	ip := clientIP(r)
	if s.logins.blocked("u:"+name, loginMaxUser) || s.logins.blocked("ip:"+ip, loginMaxIP) {
		w.Header().Set("Retry-After", "300")
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed logins; try again in a few minutes"))
		return
	}
	var u *auth.User
	hash := ""
	if auth.ValidUsername(name) == nil {
		if got, err := s.store.GetUser(name); err == nil {
			u, hash = got, got.Hash
		} else if !errors.Is(err, store.ErrNotFound) {
			httpErr(w, 500, err)
			return
		}
	}
	// Always run the KDF, so unknown users take as long as known ones.
	if !auth.CheckPassword(hash, body.Password) || u == nil {
		s.logins.failed("u:" + name)
		s.logins.failed("ip:" + ip)
		slog.Warn("login failed", "user", name, "ip", ip)
		httpErr(w, http.StatusUnauthorized, errors.New("wrong username or password"))
		return
	}
	if u.TOTP != "" {
		if strings.TrimSpace(body.Code) == "" {
			// The password was right; ask for the second factor.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]any{"error": "enter the code from your authenticator app", "totp_required": true})
			return
		}
		if auth.IsRecoveryCode(body.Code) {
			if err := s.writable(); err != nil {
				w.Header().Set("Retry-After", "30")
				httpErr(w, http.StatusServiceUnavailable, fmt.Errorf("recovery codes work again after the upgrade (%w); use your authenticator app", err))
				return
			}
		}
		if !s.checkSecondFactor(u, body.Code) {
			s.logins.failed("u:" + name)
			s.logins.failed("ip:" + ip)
			slog.Warn("login failed: two-factor code", "user", name, "ip", ip)
			httpErr(w, http.StatusUnauthorized, errors.New("wrong two-factor code"))
			return
		}
	}
	if err := s.issueSession(w, r, u); err != nil {
		httpErr(w, 500, err)
		return
	}
	slog.Info("audit", "user", u.Name, "via", "session", "method", "LOGIN", "ip", ip)
	s.audit(u.Name, "LOGIN", r, http.StatusOK, "password sign-in")
	writeJSON(w, identity{Name: u.Name, Role: u.Role, Via: "session", Projects: u.Projects})
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r)})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) { writeJSON(w, who(r)) }

// changePassword: the signed-in user changes their own password. Bumping Gen
// signs out every other session of theirs; this one gets a fresh cookie.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	if id.Via != "session" {
		httpErr(w, 403, errors.New("sign in with your password to change it"))
		return
	}
	var body struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	u, err := s.store.GetUser(id.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if s.logins.blocked("u:"+u.Name, loginMaxUser) {
		httpErr(w, http.StatusTooManyRequests, errors.New("too many failed attempts"))
		return
	}
	if !auth.CheckPassword(u.Hash, body.Current) {
		s.logins.failed("u:" + u.Name)
		httpErr(w, 403, errors.New("current password is wrong"))
		return
	}
	if err := auth.ValidPassword(body.New); err != nil {
		httpErr(w, 422, err)
		return
	}
	u.Hash, u.Gen = auth.HashPassword(body.New), u.Gen+1
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.issueSession(w, r, u); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// issueSession sets the session cookie for u.
func (s *Server) issueSession(w http.ResponseWriter, r *http.Request, u *auth.User) error {
	key, err := s.sessionKey()
	if err != nil {
		return err
	}
	exp := time.Now().Add(auth.SessionTTL)
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: auth.SignSession(key, auth.Session{User: u.Name, Gen: u.Gen, Expires: exp}),
		Path: "/", Expires: exp, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r),
	})
	return nil
}

type userView struct {
	Name        string    `json:"name"`
	Role        auth.Role `json:"role"`
	HasPassword bool      `json:"has_password"`
	Tokens      int       `json:"tokens"`
	Created     time.Time `json:"created"`
	Projects    []string  `json:"projects"`
	TOTP        bool      `json:"totp"`
	// SSO: provider → linked email or login.
	SSO map[string]string `json:"sso"`
}

func viewUser(u *auth.User, tokens int) userView {
	sso := u.SSO
	if sso == nil {
		sso = map[string]string{}
	}
	return userView{u.Name, u.Role, u.Hash != "", tokens, u.Created, u.Projects, u.TOTP != "", sso}
}

func (s *Server) listUsers(w http.ResponseWriter, _ *http.Request) {
	us, err := s.store.ListUsers()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []userView{}
	for _, u := range us {
		toks, _ := s.store.ListTokens(u.Name)
		out = append(out, viewUser(u, len(toks)))
	}
	writeJSON(w, out)
}

// putUser creates or updates a user (admin). Password is optional: without
// one the account can only use API tokens (CI). Omitted fields keep.
func (s *Server) putUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body struct {
		Role     auth.Role `json:"role"`
		Password *string   `json:"password"`
		Projects *[]string `json:"projects"` // omitted = keep, [] = everything
		// SSO links per provider: {"google":"jane@firma.sk","github":"jane"};
		// omitted = keep, a provider with "" (or null) = unlink.
		SSO map[string]*string `json:"sso"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := auth.ValidUsername(name); err != nil {
		httpErr(w, 422, err)
		return
	}
	if name == "root" || name == "dev" {
		httpErr(w, 422, fmt.Errorf("username %q is reserved", name))
		return
	}
	u, err := s.store.GetUser(name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		u = &auth.User{Name: name, Created: time.Now().UTC()}
		if body.Role == "" {
			httpErr(w, 422, errors.New("role is required: admin, deployer or viewer"))
			return
		}
	case err != nil:
		httpErr(w, 500, err)
		return
	}
	if body.Role != "" && body.Role != u.Role {
		if !body.Role.Valid() {
			httpErr(w, 422, fmt.Errorf("role %q: one of admin, deployer, viewer", body.Role))
			return
		}
		if who(r).Name == name && who(r).Via != "root" {
			httpErr(w, 422, errors.New("you cannot change your own role"))
			return
		}
		u.Role = body.Role
		u.Gen++
	}
	if body.Password != nil {
		if *body.Password == "" {
			u.Hash = "" // token-only account
		} else if err := auth.ValidPassword(*body.Password); err != nil {
			httpErr(w, 422, err)
			return
		} else {
			u.Hash = auth.HashPassword(*body.Password)
		}
		u.Gen++
	}
	if body.Projects != nil {
		ps := slices.Compact(slices.Sorted(slices.Values(*body.Projects)))
		for _, p := range ps {
			if err := app.ValidProject(p); err != nil || p == "" {
				httpErr(w, 422, fmt.Errorf("projects: invalid name %q", p))
				return
			}
		}
		u.Projects = ps
	}
	for prov, v := range body.SSO {
		if !ssoNameRe.MatchString(prov) {
			httpErr(w, 422, fmt.Errorf("sso: invalid provider name %q", prov))
			return
		}
		key := ""
		if v != nil {
			key = strings.ToLower(strings.TrimSpace(*v))
		}
		if len(key) > 200 {
			httpErr(w, 422, errors.New("sso: value too long"))
			return
		}
		if key == "" {
			delete(u.SSO, prov)
			delete(u.SSOSubject, prov)
			continue
		}
		if u.SSO[prov] != key {
			if err := s.ssoKeyFree(name, prov, key); err != nil {
				httpErr(w, 422, err)
				return
			}
			if u.SSO == nil {
				u.SSO = map[string]string{}
			}
			u.SSO[prov] = key
			delete(u.SSOSubject, prov) // pinned again at the next sign-in
		}
	}
	if u.Role == auth.Admin && len(u.Projects) > 0 {
		httpErr(w, 422, errors.New("admins are global: remove the projects or pick deployer/viewer"))
		return
	}
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	toks, _ := s.store.ListTokens(u.Name)
	writeJSON(w, viewUser(u, len(toks)))
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if who(r).Name == name && who(r).Via != "root" {
		httpErr(w, 422, errors.New("you cannot delete yourself"))
		return
	}
	if _, err := s.store.GetUser(name); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	if err := s.store.DeleteUser(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// tokenOwner resolves whose tokens a request manages: /api/me/tokens is the
// caller's own; /api/users/{name}/tokens is admin-only (routes enforce it).
func (s *Server) tokenOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := r.PathValue("name")
	if name == "" {
		id := who(r)
		if id.Via == "root" || id.Via == "open" {
			httpErr(w, 422, errors.New("the root token has no account; create a user and manage its tokens"))
			return "", false
		}
		return id.Name, true
	}
	if _, err := s.store.GetUser(name); err != nil {
		httpErr(w, 404, errors.New("no such user"))
		return "", false
	}
	return name, true
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) {
	user, ok := s.tokenOwner(w, r)
	if !ok {
		return
	}
	toks, err := s.store.ListTokens(user)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for i := range toks {
		toks[i].Hash = ""
	}
	writeJSON(w, toks)
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	user, ok := s.tokenOwner(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" || len(body.Name) > 60 {
		httpErr(w, 422, errors.New("name is required (what is this token for?), max 60 characters"))
		return
	}
	if toks, _ := s.store.ListTokens(user); len(toks) >= 20 {
		httpErr(w, 422, errors.New("token limit reached (20); revoke one first"))
		return
	}
	secret, rec := auth.NewToken(user, body.Name)
	if err := s.store.PutToken(user, rec); err != nil {
		httpErr(w, 500, err)
		return
	}
	// The only time the token is ever returned.
	writeJSON(w, map[string]any{"token": secret, "id": rec.ID, "name": rec.Name, "created": rec.Created})
}

func (s *Server) deleteToken(w http.ResponseWriter, r *http.Request) {
	user, ok := s.tokenOwner(w, r)
	if !ok {
		return
	}
	if !auth.ValidTokenID(r.PathValue("id")) {
		httpErr(w, 404, errors.New("no such token"))
		return
	}
	if _, err := s.store.GetToken(user, r.PathValue("id")); err != nil {
		httpErr(w, 404, errors.New("no such token"))
		return
	}
	if err := s.store.DeleteToken(user, r.PathValue("id")); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
