package server

// Private status pages: a page's access is public (the default), password
// or sign_in.
//
// password: a bcrypt hash in the page's own variable
// (flotila/uptime/page-access/<page>, never returned by the API). The form
// posts to <page>/_auth/password, throttled per address and per page like
// sign-ins; the right password sets a cookie (flotila_status, a ticket
// signed like the edge's sign-in cookies: kind status-pw, the page, the
// password's generation, 7 days). A new password ends every cookie.
//
// sign_in: flotila users who may view the page's project and pass its
// teams/users lists. On /status/<page> the flotila session itself lets
// them in; on the page's own domain a code made on flotila's domain
// (<page>/_auth/start?domain=1) is traded at /_auth/callback for the
// cookie (kind status-user, the user's generation, 12 hours), as the
// edge's sign_in does.
//
// Feeds, status.json, the widget and the page's badge.svg follow the gate:
// the cookie, or ?token=<the page's feed token> (feed readers and widgets
// carry no cookie). Uploaded logo and favicon stay public (the password
// form is branded by nothing else). Protected responses are private,
// no-store and noindex; the cached view is never written out before the
// gate let the request in. Confirm and unsubscribe links stay open: they
// show no status, and their token is the secret.

import (
	"crypto/hmac"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	accessPublic   = "public"
	accessPassword = "password"
	accessSignIn   = "sign_in"

	statusCookie      = "flotila_status"
	statusPwTTL       = 7 * 24 * time.Hour
	statusUserTTL     = 12 * time.Hour
	statusAuthPrefix  = "_auth/"
	statusPwMin       = 8
	statusPwMax       = 72 // bcrypt's limit
	statusPwMaxIP     = 10 // failed passwords per address and loginWindow
	statusPwMaxPage   = 50 // failed passwords per page and loginWindow
	statusTokenParam  = "token"
	statusTicketScope = "status/"
)

var (
	statusAccesses = []string{accessPublic, accessPassword, accessSignIn}
	// tokenRoutes accept ?token= (the HTML page does not).
	tokenRoutes = []string{"feed.atom", "feed.rss", "status.json", "embed", "badge.svg"}
)

// statusGate is what the gate needs of a page, cached with its view.
type statusGate struct {
	access    string
	project   string
	domain    string
	signIn    app.SignIn
	hash      string
	gen       int
	feedToken string
}

func (g statusGate) private() bool { return g.access != accessPublic }

// pageAccess is the page's access ("" in older records: public).
func pageAccess(p *store.StatusPage) string {
	if p.Access == "" {
		return accessPublic
	}
	return p.Access
}

// validStatusAccess checks a PUT's access, sign_in and password.
func validStatusAccess(p *store.StatusPage) error {
	if p.Access == "" {
		p.Access = accessPublic
	}
	if !slices.Contains(statusAccesses, p.Access) {
		return fmt.Errorf("access: one of %s", strings.Join(statusAccesses, ", "))
	}
	if p.Access != accessSignIn {
		p.SignIn = nil
	} else if p.SignIn != nil {
		si := app.SignIn{Teams: p.SignIn.Teams, Users: p.SignIn.Users}
		if err := si.Clean(); err != nil {
			return err
		}
		p.SignIn.Teams, p.SignIn.Users = si.Teams, si.Users
		if len(si.Teams)+len(si.Users) == 0 {
			p.SignIn = nil
		}
	}
	if p.Password != "" && p.Access != accessPassword {
		return errors.New("password: only with access password")
	}
	if p.Password != "" && (len(p.Password) < statusPwMin || len(p.Password) > statusPwMax) {
		return fmt.Errorf("password: %d to %d bytes", statusPwMin, statusPwMax)
	}
	return nil
}

func newFeedToken() string { return randomHex(24) }

// saveStatusAccess writes the page's secrets before its record names a
// private access: a new password (hashed), the generation, a feed token.
// The password leaves p. A page turning public drops them afterwards
// (dropStatusAccess).
func (s *Server) saveStatusAccess(name string, p *store.StatusPage) (int, error) {
	pw := p.Password
	p.Password = ""
	if p.Access == accessPublic {
		return 0, nil
	}
	var hash string
	if pw != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
		if err != nil {
			return 422, fmt.Errorf("password: %w", err)
		}
		hash = string(h)
	}
	for range 5 {
		a, err := s.store.GetStatusAccess(name)
		if errors.Is(err, store.ErrNotFound) {
			a, err = &store.StatusAccess{}, nil
		}
		if err != nil {
			return 500, err
		}
		changed := a.Index == 0
		switch {
		case hash != "":
			a.Hash, a.Gen, changed = hash, a.Gen+1, true
		case p.Access == accessPassword && a.Hash == "":
			return 422, errors.New("password: set one for access password")
		case p.Access == accessSignIn && a.Hash != "":
			a.Hash, a.Gen, changed = "", a.Gen+1, true
		}
		if a.FeedToken == "" {
			a.FeedToken, changed = newFeedToken(), true
		}
		if !changed {
			return 0, nil
		}
		if err := s.store.PutStatusAccess(name, a); err == nil {
			return 0, nil
		}
	}
	return 409, errors.New("status page access keeps changing; try again")
}

// dropStatusAccess removes the secrets of a page that became public.
func (s *Server) dropStatusAccess(name string) {
	if err := s.store.DeleteStatusAccess(name); err != nil {
		slog.Warn("status page: access not removed", "page", name, "err", err)
	}
}

// pageGate loads what the gate needs (the secrets only for a private
// page). A private page without its secrets lets nobody in by password
// and has no feed token.
func (s *Server) pageGate(p *store.StatusPage) (statusGate, error) {
	g := statusGate{access: pageAccess(p), project: p.Project, domain: p.Domain}
	if p.SignIn != nil {
		g.signIn = app.SignIn{Teams: p.SignIn.Teams, Users: p.SignIn.Users}
	}
	if !g.private() {
		return g, nil
	}
	a, err := s.store.GetStatusAccess(p.Name)
	if errors.Is(err, store.ErrNotFound) {
		return g, nil
	} else if err != nil {
		return g, err
	}
	if g.access == accessPassword {
		g.hash = a.Hash
	}
	g.gen, g.feedToken = a.Gen, a.FeedToken
	return g, nil
}

// statusUserOK: an active user of the ticket's generation who may view
// the project and passes the page's lists (admins pass the lists).
func (s *Server) statusUserOK(user string, gen int, g statusGate) bool {
	_, st := s.edgeUser(user, gen, signInTarget{Project: g.project, SignIn: g.signIn})
	return st == http.StatusOK
}

// letIn reports whether the request passes a private page's gate.
func (s *Server) letIn(r *http.Request, name, rest string, g statusGate, byDomain bool) bool {
	if t := r.URL.Query().Get(statusTokenParam); t != "" {
		return g.feedToken != "" && slices.Contains(tokenRoutes, rest) && hmac.Equal([]byte(t), []byte(g.feedToken))
	}
	now := time.Now()
	scope := statusTicketScope + name
	if c, err := r.Cookie(statusCookie); err == nil && c.Value != "" {
		switch g.access {
		case accessPassword:
			if tk, err := s.readTicket(c.Value, "status-pw", scope, now); err == nil && tk.Gen == g.gen && g.hash != "" {
				return true
			}
		case accessSignIn:
			if tk, err := s.readTicket(c.Value, "status-user", scope, now); err == nil && s.statusUserOK(tk.User, tk.Gen, g) {
				return true
			}
		}
	}
	if g.access == accessSignIn && !byDomain {
		if id, err := s.sessionIdentity(r); err == nil {
			if u, err := s.store.GetUser(id.Name); err == nil && s.statusUserOK(u.Name, u.Gen, g) {
				return true
			}
		}
	}
	return false
}

// sessionIdentity is the user of the request's flotila session (not a
// token, nor the open dev mode).
func (s *Server) sessionIdentity(r *http.Request) (identity, error) {
	if _, err := r.Cookie(sessionCookie); err != nil {
		return identity{}, errUnauth
	}
	id, err := s.authenticate(r)
	if err == nil && (id.Via != "session" || id.twoFactorBlocked()) {
		err = errUnauth
	}
	return id, err
}

// privateHeaders mark a response of a private page.
func privateHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Robots-Tag", "noindex")
}

// statusDenied answers a request the gate did not let in: the password
// form or a redirect to sign in for the page itself, 401 for the rest.
func (s *Server) statusDenied(w http.ResponseWriter, r *http.Request, name, base, rest string, v *publicStatus, byDomain bool) {
	if rest != "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		httpErr(w, http.StatusUnauthorized, errors.New("this status page is private"))
		return
	}
	if v.gate.access == accessPassword {
		writePasswordForm(w, http.StatusUnauthorized, v.Title, base, "")
		return
	}
	if !byDomain {
		http.Redirect(w, r, "/?next="+url.QueryEscape("/status/"+name+"/_auth/start"), http.StatusFound)
		return
	}
	ab := adminBase(r)
	if ab == "" {
		edgeAuthPage(w, http.StatusServiceUnavailable, "Sign-in", "flotila does not know its own address: set FLOTILA_PUBLIC_URL or a domain for the control plane.", "")
		return
	}
	http.Redirect(w, r, ab+"/status/"+name+"/_auth/start?domain=1", http.StatusFound)
}

// statusAuth serves <page>/_auth/{password,start,callback,logout}.
func (s *Server) statusAuth(w http.ResponseWriter, r *http.Request, name, action string, byDomain bool) {
	privateHeaders(w)
	v, err := s.publicStatusFor(name)
	if err != nil {
		httpErr(w, 503, err)
		return
	}
	if v == nil || !v.gate.private() {
		http.NotFound(w, r)
		return
	}
	g := v.gate
	base, cookiePath := "/status/"+name, "/status/"+name
	if byDomain {
		base, cookiePath = "", "/"
	}
	home := base
	if home == "" {
		home = "/"
	}
	scope := statusTicketScope + name
	now := time.Now()
	setCookie := func(t edgeTicket, ttl time.Duration) bool {
		c, err := s.signTicket(t)
		if err != nil {
			httpErr(w, 500, err)
			return false
		}
		http.SetCookie(w, &http.Cookie{Name: statusCookie, Value: c, Path: cookiePath, MaxAge: int(ttl.Seconds()),
			HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
		return true
	}
	switch {
	case action == "password" && r.Method == http.MethodPost && g.access == accessPassword:
		ip := s.clientIP(r)
		if s.logins.blocked("status-ip:"+ip, statusPwMaxIP) || s.logins.blocked("status-page:"+name, statusPwMaxPage) {
			w.Header().Set("Retry-After", "300")
			writePasswordForm(w, http.StatusTooManyRequests, v.Title, base, "Too many wrong passwords; try again in a few minutes.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		pw := r.PostFormValue("password")
		if g.hash == "" || bcrypt.CompareHashAndPassword([]byte(g.hash), []byte(pw)) != nil {
			s.logins.failed("status-ip:" + ip)
			s.logins.failed("status-page:" + name)
			slog.Warn("status page: wrong password", "page", name, "ip", ip)
			writePasswordForm(w, http.StatusUnauthorized, v.Title, base, "Wrong password.")
			return
		}
		if setCookie(edgeTicket{Kind: "status-pw", Domain: scope, Exp: now.Add(statusPwTTL).Unix(), Gen: g.gen}, statusPwTTL) {
			http.Redirect(w, r, home, http.StatusSeeOther)
		}
	case action == "start" && r.Method == http.MethodGet && g.access == accessSignIn && !byDomain:
		id, err := s.sessionIdentity(r)
		if err != nil {
			http.Redirect(w, r, "/?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
			return
		}
		u, err := s.store.GetUser(id.Name)
		if err != nil || !s.statusUserOK(u.Name, u.Gen, g) {
			edgeAuthPage(w, http.StatusForbidden, "No access", template.HTMLEscapeString(id.Name)+" cannot open this status page. Ask an admin of the project for access.", "")
			return
		}
		if r.URL.Query().Get("domain") != "1" || g.domain == "" {
			http.Redirect(w, r, "/status/"+name, http.StatusFound)
			return
		}
		code, err := s.signTicket(edgeTicket{Kind: "status-code", User: u.Name, Domain: scope, Exp: now.Add(edgeAuthCodeTTL).Unix(), Gen: u.Gen})
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		http.Redirect(w, r, "https://"+g.domain+"/_auth/callback?"+url.Values{"code": {code}}.Encode(), http.StatusFound)
	case action == "callback" && r.Method == http.MethodGet && g.access == accessSignIn && byDomain:
		tk, err := s.readTicket(r.URL.Query().Get("code"), "status-code", scope, now)
		if err != nil || !s.statusUserOK(tk.User, tk.Gen, g) {
			edgeAuthPage(w, http.StatusUnauthorized, "Sign-in", "This sign-in link is not valid any more.", `<a href="/">Try again</a>`)
			return
		}
		if setCookie(edgeTicket{Kind: "status-user", User: tk.User, Domain: scope, Exp: now.Add(statusUserTTL).Unix(), Gen: tk.Gen}, statusUserTTL) {
			http.Redirect(w, r, "/", http.StatusFound)
		}
	case action == "logout" && r.Method == http.MethodGet:
		http.SetCookie(w, &http.Cookie{Name: statusCookie, Path: cookiePath, MaxAge: -1, HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode})
		writeNote(w, http.StatusOK, statusNote{Title: v.Title, Heading: "Signed out", Text: "You left " + v.Title + ".", Back: home})
	default:
		http.NotFound(w, r)
	}
}

var statusPwTmpl = template.Must(template.New("pw").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex">
<title>{{.Title}} status</title>
<style>body{font:15px/1.5 system-ui,sans-serif;max-width:24rem;margin:5rem auto;padding:0 1rem;color:#1f2328}h1{font-size:1.25rem}form{display:flex;gap:.5rem}input{flex:1;font:inherit;padding:.4rem .6rem;border-radius:.4rem;border:1px solid #d0d7de}button{font:inherit;padding:.4rem .9rem;border-radius:.4rem;border:1px solid #d0d7de;background:#f6f8fa;cursor:pointer}.err{color:#cf222e}@media(prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}input,button{background:#21262d;color:#e6edf3;border-color:#30363d}.err{color:#f85149}}</style>
</head><body><h1>{{.Title}} status</h1><p>This status page is private. Enter its password to open it.</p>
{{with .Error}}<p class="err" role="alert">{{.}}</p>{{end}}
<form method="post" action="{{.Action}}"><input type="password" name="password" required autofocus autocomplete="current-password" aria-label="Password"><button type="submit">Open</button></form>
</body></html>`))

func writePasswordForm(w http.ResponseWriter, code int, title, base, msg string) {
	privateHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	w.WriteHeader(code)
	statusPwTmpl.Execute(w, struct{ Title, Action, Error string }{title, base + "/" + statusAuthPrefix + "password", msg})
}

// ---- the feed token (API) ----

type feedTokenView struct {
	Token string            `json:"token"`
	URLs  map[string]string `json:"urls,omitempty"`
}

// statusFeedToken: GET (current) and POST (new) on
// /api/status-pages/{name}/feed-token: the token feeds, status.json and
// the widget of a private page accept as ?token=.
func (s *Server) statusFeedToken(w http.ResponseWriter, r *http.Request) {
	p := s.loadStatusPage(w, r)
	if p == nil {
		return
	}
	if pageAccess(p) == accessPublic {
		httpErr(w, 409, errors.New("a public page needs no feed token"))
		return
	}
	var a *store.StatusAccess
	for range 5 {
		got, err := s.store.GetStatusAccess(p.Name)
		if errors.Is(err, store.ErrNotFound) {
			got, err = &store.StatusAccess{}, nil
		}
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if r.Method == http.MethodGet && got.FeedToken != "" {
			a = got
			break
		}
		got.FeedToken = newFeedToken()
		if err := s.store.PutStatusAccess(p.Name, got); err == nil {
			a = got
			s.statusPages.forget()
			if r.Method == http.MethodPost {
				addAuditNote(r, "feed token of status page "+p.Name+" rotated")
			}
			break
		}
	}
	if a == nil {
		httpErr(w, 409, errors.New("status page access keeps changing; try again"))
		return
	}
	out := feedTokenView{Token: a.FeedToken}
	if b := s.pageBase(p); b != "" {
		q := "?" + statusTokenParam + "=" + a.FeedToken
		out.URLs = map[string]string{}
		for _, k := range tokenRoutes {
			out.URLs[k] = b + "/" + k + q
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}
