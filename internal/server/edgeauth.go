package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
)

// Sign-in at the edge (a service's sign_in, app/signin.go).
//
// The edge asks GET /_flotila/auth/check about every request to such a
// service (Caddy forward_auth, deploy/jobs/edge.nomad.hcl) with the
// request's headers and its Host. A valid cookie of the domain
// (flotila_sso: user, domain, expiry, the user's session generation,
// signed with a key derived from the session key) and a user who may see
// the app answers 200 with X-Flotila-User, which the edge hands to the
// app. Otherwise a page load is sent to sign in: to /_flotila/auth/start
// on flotila's own domain (FLOTILA_PUBLIC_URL, or the domain the edge
// passes as X-Flotila-Admin), where the flotila session (signing in
// first when there is none, the UI returns there) gets a code valid for
// a minute, and back to /_flotila/auth/callback on the app's domain,
// which trades it for the cookie. Cookies are per domain and last 12
// hours; a disabled user, a new password or role (the generation) ends
// them at the next check.

const (
	edgeAuthCookie   = "flotila_sso"
	edgeAuthTTL      = 12 * time.Hour
	edgeAuthCodeTTL  = time.Minute
	edgeAuthCacheTTL = 30 * time.Second
	edgeAuthPrefix   = "/_flotila/auth/"
)

// edgeTicket is what a code and a cookie carry.
type edgeTicket struct {
	Kind   string `json:"k"` // code or cookie
	User   string `json:"u"`
	Domain string `json:"d"`
	Exp    int64  `json:"e"`
	Gen    int    `json:"g"`
}

func (s *Server) edgeAuthKey() ([]byte, error) {
	k, err := s.sessionKey()
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, k)
	m.Write([]byte("flotila edge sign-in"))
	return m.Sum(nil), nil
}

func (s *Server) signTicket(t edgeTicket) (string, error) {
	key, err := s.edgeAuthKey()
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(t)
	m := hmac.New(sha256.New, key)
	m.Write(b)
	return base64.RawURLEncoding.EncodeToString(b) + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil)), nil
}

var errTicket = errors.New("invalid or expired sign-in")

// readTicket checks a ticket's signature, kind, domain and expiry.
func (s *Server) readTicket(v, kind, domain string, now time.Time) (edgeTicket, error) {
	var t edgeTicket
	body, sig, ok := strings.Cut(v, ".")
	if !ok {
		return t, errTicket
	}
	b, err1 := base64.RawURLEncoding.DecodeString(body)
	mac, err2 := base64.RawURLEncoding.DecodeString(sig)
	if err1 != nil || err2 != nil {
		return t, errTicket
	}
	key, err := s.edgeAuthKey()
	if err != nil {
		return t, err
	}
	m := hmac.New(sha256.New, key)
	m.Write(b)
	if !hmac.Equal(mac, m.Sum(nil)) || json.Unmarshal(b, &t) != nil {
		return t, errTicket
	}
	if t.Kind != kind || t.Domain != domain || now.Unix() > t.Exp {
		return t, errTicket
	}
	return t, nil
}

// edgeAuthState caches the domains with sign-in and recent checks (per
// replica): the edge asks for every request.
type edgeAuthState struct {
	mu      sync.Mutex
	domains map[string]signInTarget
	loaded  time.Time
	checks  map[string]edgeCheck // cookie + domain → result
}

type signInTarget struct {
	App     string
	Project string
	Service string
	SignIn  app.SignIn
}

type edgeCheck struct {
	user   string
	status int
	until  time.Time
}

// signInDomains maps the domains of services with sign_in to them,
// reloaded every 10 seconds.
func (s *Server) signInDomains() map[string]signInTarget {
	st := &s.edgeAuth
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.domains != nil && time.Since(st.loaded) < 10*time.Second {
		return st.domains
	}
	ids, err := s.store.List()
	if err != nil {
		slog.Warn("edge sign-in: apps not listed", "err", err)
		return st.domains
	}
	m := map[string]signInTarget{}
	for _, id := range ids {
		a, err := s.store.Get(id)
		if err != nil {
			continue
		}
		for _, sv := range a.Services {
			if sv.SignIn == nil {
				continue
			}
			for _, d := range sv.Domains {
				m[d] = signInTarget{App: a.ID, Project: a.Project, Service: sv.Name, SignIn: *sv.SignIn}
			}
		}
	}
	st.domains, st.loaded = m, time.Now()
	return m
}

// signInFor finds the service of a host (an exact domain, then a
// wildcard one).
func (s *Server) signInFor(host string) (signInTarget, bool) {
	// Only a plain domain name: start redirects to https://<host>/…, and a
	// wildcard would otherwise match a "host" such as "evil.example/x?"
	// with anything before its first dot.
	if !app.ValidDomain(host) {
		return signInTarget{}, false
	}
	m := s.signInDomains()
	if t, ok := m[host]; ok {
		return t, true
	}
	if _, rest, ok := strings.Cut(host, "."); ok {
		t, ok := m["*."+rest]
		return t, ok
	}
	return signInTarget{}, false
}

func requestHost(r *http.Request) string {
	host := strings.ToLower(r.Host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host
}

// edgeUser checks that a user may pass a service's sign-in: active, the
// generation the ticket was made with, at least viewer in the app's
// project and on the service's lists (admins pass the lists).
func (s *Server) edgeUser(name string, gen int, t signInTarget) (*auth.User, int) {
	u, err := s.store.GetUser(name)
	if err != nil || u.Disabled || u.Gen != gen {
		return nil, http.StatusUnauthorized
	}
	id := s.identityFor(u, "session", nil)
	id.need = auth.Viewer
	if id.global() == auth.Admin {
		return u, http.StatusOK
	}
	if !id.sees(t.Project) || !t.SignIn.Allows(u.Name, id.Teams) {
		return u, http.StatusForbidden
	}
	return u, http.StatusOK
}

// adminBase is where flotila's own sign-in is: FLOTILA_PUBLIC_URL, or the
// control plane's domain the edge sends along.
func adminBase(r *http.Request) string {
	if u := strings.TrimRight(os.Getenv("FLOTILA_PUBLIC_URL"), "/"); u != "" {
		return u
	}
	if d := strings.TrimSpace(r.Header.Get("X-Flotila-Admin")); d != "" && !strings.ContainsAny(d, "/?#@ ") {
		return "https://" + d
	}
	return ""
}

// edgeAuthCheck: GET /_flotila/auth/check, without authentication, for
// the edge's forward_auth.
func (s *Server) edgeAuthCheck(w http.ResponseWriter, r *http.Request) {
	host := requestHost(r)
	t, ok := s.signInFor(host)
	if !ok {
		edgeAuthPage(w, http.StatusForbidden, "Sign-in", "Sign-in is not set up for "+html.EscapeString(host)+".", "")
		return
	}
	status, user := http.StatusUnauthorized, ""
	if c, err := r.Cookie(edgeAuthCookie); err == nil && c.Value != "" {
		status, user = s.checkEdgeCookie(c.Value, host, t)
	}
	switch status {
	case http.StatusOK:
		w.Header().Set("X-Flotila-User", user)
		w.WriteHeader(http.StatusOK)
		return
	case http.StatusForbidden:
		edgeAuthPage(w, http.StatusForbidden, "No access", html.EscapeString(user)+" cannot open "+html.EscapeString(host)+". Ask an admin of the project for access.",
			`<a href="/_flotila/auth/logout">Sign out</a>`)
		return
	}
	method := r.Header.Get("X-Forwarded-Method")
	if method != "" && method != http.MethodGet && method != http.MethodHead {
		http.Error(w, "sign in first", http.StatusUnauthorized)
		return
	}
	base := adminBase(r)
	if base == "" {
		edgeAuthPage(w, http.StatusServiceUnavailable, "Sign-in", "flotila does not know its own address: set FLOTILA_PUBLIC_URL or a domain for the control plane.", "")
		return
	}
	rd := r.Header.Get("X-Forwarded-Uri")
	if !safeReturnPath(rd) {
		rd = "/"
	}
	q := url.Values{"d": {host}, "rd": {rd}}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, base+edgeAuthPrefix+"start?"+q.Encode(), http.StatusFound)
}

// checkEdgeCookie answers 200, 401 or 403 and the user, cached briefly.
func (s *Server) checkEdgeCookie(v, host string, t signInTarget) (int, string) {
	key := host + " " + v
	now := time.Now()
	st := &s.edgeAuth
	st.mu.Lock()
	if c, ok := st.checks[key]; ok && now.Before(c.until) {
		st.mu.Unlock()
		return c.status, c.user
	}
	st.mu.Unlock()
	status, user := http.StatusUnauthorized, ""
	if tk, err := s.readTicket(v, "cookie", host, now); err == nil {
		var u *auth.User
		u, status = s.edgeUser(tk.User, tk.Gen, t)
		if u != nil {
			user = u.Name
		}
	}
	st.mu.Lock()
	if st.checks == nil || len(st.checks) > 10000 {
		st.checks = map[string]edgeCheck{}
	}
	st.checks[key] = edgeCheck{user: user, status: status, until: now.Add(edgeAuthCacheTTL)}
	st.mu.Unlock()
	return status, user
}

// edgeAuthStart: GET /_flotila/auth/start?d=<domain>&rd=<path> on
// flotila's own domain: with a flotila session, a code for the domain;
// without one, the sign-in page first (the UI comes back here).
func (s *Server) edgeAuthStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host := strings.ToLower(r.URL.Query().Get("d"))
	rd := r.URL.Query().Get("rd")
	if !safeReturnPath(rd) {
		rd = "/"
	}
	t, ok := s.signInFor(host)
	if !ok {
		edgeAuthPage(w, http.StatusNotFound, "Sign-in", "Sign-in is not set up for "+html.EscapeString(host)+".", "")
		return
	}
	id, err := s.authenticate(r)
	if err != nil || id.Via != "session" || id.twoFactorBlocked() {
		http.Redirect(w, r, "/?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}
	u, err := s.store.GetUser(id.Name)
	if err != nil {
		edgeAuthPage(w, http.StatusBadGateway, "Sign-in", "The user could not be read.", "")
		return
	}
	if _, status := s.edgeUser(u.Name, u.Gen, t); status != http.StatusOK {
		edgeAuthPage(w, http.StatusForbidden, "No access", html.EscapeString(u.Name)+" cannot open "+html.EscapeString(host)+". Ask an admin of the project for access.", "")
		return
	}
	code, err := s.signTicket(edgeTicket{Kind: "code", User: u.Name, Domain: host, Exp: time.Now().Add(edgeAuthCodeTTL).Unix(), Gen: u.Gen})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	q := url.Values{"code": {code}, "rd": {rd}}
	http.Redirect(w, r, "https://"+host+edgeAuthPrefix+"callback?"+q.Encode(), http.StatusFound)
}

// edgeAuthCallback: GET /_flotila/auth/callback?code=…&rd=… on the app's
// domain (the edge passes it through): the code becomes the cookie.
func (s *Server) edgeAuthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host := requestHost(r)
	t, ok := s.signInFor(host)
	if !ok {
		edgeAuthPage(w, http.StatusNotFound, "Sign-in", "Sign-in is not set up for "+html.EscapeString(host)+".", "")
		return
	}
	now := time.Now()
	tk, err := s.readTicket(r.URL.Query().Get("code"), "code", host, now)
	if err != nil {
		edgeAuthPage(w, http.StatusUnauthorized, "Sign-in", "This sign-in link is not valid any more.", `<a href="/">Try again</a>`)
		return
	}
	if _, status := s.edgeUser(tk.User, tk.Gen, t); status != http.StatusOK {
		edgeAuthPage(w, http.StatusForbidden, "No access", html.EscapeString(tk.User)+" cannot open "+html.EscapeString(host)+".", "")
		return
	}
	v, err := s.signTicket(edgeTicket{Kind: "cookie", User: tk.User, Domain: host, Exp: now.Add(edgeAuthTTL).Unix(), Gen: tk.Gen})
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: edgeAuthCookie, Value: v, Path: "/", MaxAge: int(edgeAuthTTL.Seconds()),
		HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
	rd := r.URL.Query().Get("rd")
	if !safeReturnPath(rd) {
		rd = "/"
	}
	http.Redirect(w, r, rd, http.StatusFound)
}

// edgeAuthLogout: /_flotila/auth/logout on the app's domain.
func (s *Server) edgeAuthLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: edgeAuthCookie, Path: "/", MaxAge: -1, HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
	w.Header().Set("Cache-Control", "no-store")
	edgeAuthPage(w, http.StatusOK, "Signed out", "You are signed out of "+html.EscapeString(requestHost(r))+".", `<a href="/">Sign in again</a>`)
}

// safeReturnPath: a path on the same site (not //host or a URL).
func safeReturnPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "/\\") &&
		!strings.ContainsAny(p, "\r\n") && len(p) <= 2048
}

// edgeAuthPage writes a small page (msg and links are HTML already).
func edgeAuthPage(w http.ResponseWriter, code int, title, msg, links string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	fmt.Fprintf(w, edgeAuthHTML, html.EscapeString(title), html.EscapeString(title), msg, links)
}

const edgeAuthHTML = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>body{font-family:system-ui,sans-serif;margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#f6f7f9;color:#1f2328}main{max-width:32rem;padding:2rem;text-align:center}h1{font-size:1.4rem;margin:0 0 .75rem}p{line-height:1.5;margin:0 0 1rem;color:#57606a}a{color:#0d9488}@media (prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}p{color:#9198a1}a{color:#2dd4bf}}</style>
<main><h1>%s</h1><p>%s</p>%s</main></html>`
