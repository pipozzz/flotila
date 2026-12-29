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
	"maps"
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
	Name string `json:"name"`
	// Role: the account's role; in a request need() replaces it with the
	// role in the project the request targets (see roleIn).
	Role auth.Role `json:"role"`
	// Via: "session" (cookie), "token" (user API token), "root"
	// (FLOTILA_TOKEN, break-glass admin) or "open" (dev: no token, no users).
	Via string `json:"via"`
	// Projects: non-empty limits what the identity sees to these projects
	// (the account's project limit and the projects of its bindings).
	Projects []string `json:"projects,omitempty"`
	// ProjectRoles: roles in single projects from the user's bindings and
	// their teams'; they only raise the role there.
	ProjectRoles map[string]auth.Role `json:"project_roles,omitempty"`
	Teams        []string             `json:"teams,omitempty"`
	// Elevations: just-in-time access in force (server/access.go).
	Elevations []elevation `json:"elevations,omitempty"`
	// TwoFactor: where a session's user stands under the cluster's
	// two-factor policy (nil: not covered; twofapolicy.go).
	TwoFactor *twoFactorState `json:"two_factor,omitempty"`
	// WeakPassword: a session whose user signed in with a password the
	// password rules refuse (passwordpolicy.go); the Account page nudges.
	WeakPassword bool `json:"weak_password,omitempty"`
	// Scopes: what an API or CI token is for (empty: everything its role
	// allows; scopes.go).
	Scopes []string `json:"scopes,omitempty"`

	base    auth.Role // the account's role (Role before need())
	baseIn  []string  // projects base applies in (nil = all, see baseAll)
	baseAll bool
	// tokenLimited: a token limited to projects; elsewhere read-only.
	tokenLimited bool
	// tokenCapped: a token capped to a role below admin (which may be
	// below the account's role or a binding's): like tokenLimited, it makes
	// no tokens and changes no allowlists, so it cannot mint itself the
	// account's full access.
	tokenCapped bool
	// tokenExpires: when the calling token stops working (zero: never);
	// tokens it makes do not outlive it.
	tokenExpires time.Time
	// need: the role the route requires (set by need()); sees() then
	// counts only projects where the identity has it.
	need auth.Role
	// bound: the project roles without elevations (who may approve one).
	bound map[string]auth.Role
	// session: the browser session's ID (Via "session"; empty for one
	// without a record).
	session string
	// allowIPs: the calling token's allowlist (tokens it makes stay
	// inside it).
	allowIPs []string
	// cred: the credential the request's rate limit counts against
	// (ratelimits.go; "" = Via:Name).
	cred string
	// reauthAt: when a session last signed in or confirmed who it is
	// (reauth.go).
	reauthAt time.Time
	// note records a scope the request used for the token's usage
	// (tokenusage.go; nil: not a token).
	note func(scope string)
	// breakGlass: the reason a root token request gave while the token is
	// restricted to break-glass use (hardening.go).
	breakGlass string
}

// noProjects stands for "sees none" in Projects (an empty list means all).
const noProjects = "-"

// sees reports whether the identity may touch a resource of this project:
// the project is visible and the identity's role there is at least what
// the route requires (a binding as viewer in a project does not let a
// deployer elsewhere deploy there).
func (id identity) sees(project string) bool {
	if len(id.Projects) > 0 && !slices.Contains(id.Projects, project) {
		return false
	}
	return id.roleIn(project).Allows(auth.Max(id.need, auth.Viewer))
}

// everywhere: the identity has the route's role in every project, so a
// handler need not check projects one by one.
func (id identity) everywhere() bool {
	return id.baseAll && id.base.Allows(auth.Max(id.need, auth.Viewer))
}

// best is the highest role the identity has in any project (or globally).
func (id identity) best() auth.Role {
	r := id.global()
	for _, p := range id.baseIn {
		r = auth.Max(r, id.roleIn(p))
	}
	for p := range id.ProjectRoles {
		r = auth.Max(r, id.roleIn(p))
	}
	return r
}

// projectsAllowing lists the projects where the identity has at least
// role (nil = all), for work that runs later in its name (rollouts,
// watches).
func (id identity) projectsAllowing(role auth.Role) []string {
	if id.baseAll && id.base.Allows(role) {
		return nil
	}
	var out []string
	for _, p := range append(slices.Clone(id.baseIn), slices.Collect(maps.Keys(id.ProjectRoles))...) {
		if id.roleIn(p).Allows(role) && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	if len(out) == 0 {
		out = []string{noProjects}
	}
	return out
}

// worker is the identity of background work acting as deployer in
// projects (nil = all): rollouts, watches, preview webhooks.
func worker(name, via string, projects []string) identity {
	return identity{Name: name, Role: auth.Deployer, Via: via, Projects: projects,
		base: auth.Deployer, baseIn: projects, baseAll: len(projects) == 0}
}

// roleIn is the identity's role in a project: the account's role where
// its project limit allows, raised by bindings ("" = none).
func (id identity) roleIn(project string) auth.Role {
	var r auth.Role
	if id.baseAll || slices.Contains(id.baseIn, project) {
		r = id.base
	}
	return auth.Max(r, id.ProjectRoles[project])
}

// boundRoleIn is the role in a project without just-in-time elevations.
func (id identity) boundRoleIn(project string) auth.Role {
	var r auth.Role
	if id.baseAll || slices.Contains(id.baseIn, project) {
		r = id.base
	}
	return auth.Max(r, id.bound[project])
}

// global is the role for requests that target no single project.
func (id identity) global() auth.Role {
	if id.tokenLimited {
		return auth.Min(id.base, auth.Viewer)
	}
	return id.base
}

// identityFor builds a user's identity: account role and project limit,
// bindings of the user and of their teams, and a token's limits.
func (s *Server) identityFor(u *auth.User, via string, tok *auth.Token) identity {
	id := identity{Name: u.Name, Role: u.Role, Via: via, base: u.Role, baseIn: u.Projects, baseAll: len(u.Projects) == 0}
	id.WeakPassword = via == "session" && u.WeakPassword && u.Hash != ""
	roles := map[string]auth.Role{}
	for _, b := range u.Bindings {
		roles[b.Project] = auth.Max(roles[b.Project], b.Role)
	}
	for _, b := range ssoBindings(u) {
		roles[b.Project] = auth.Max(roles[b.Project], b.Role)
	}
	if teams, err := s.store.ListTeams(); err == nil {
		for _, t := range teams {
			if !slices.Contains(t.Members, u.Name) {
				continue
			}
			id.Teams = append(id.Teams, t.Name)
			for _, b := range t.Bindings {
				roles[b.Project] = auth.Max(roles[b.Project], b.Role)
			}
		}
	} else {
		slog.Warn("auth: teams not read", "err", err)
	}
	grants := s.activeGrants(u.Name)
	if tok != nil && len(tok.Projects) > 0 {
		id.tokenLimited = true
		var in []string
		for _, p := range tok.Projects {
			if id.baseAll || slices.Contains(id.baseIn, p) {
				in = append(in, p)
			}
		}
		id.baseIn, id.baseAll = in, false
		for p := range roles {
			if !slices.Contains(tok.Projects, p) {
				delete(roles, p)
			}
		}
		grants = slices.DeleteFunc(grants, func(e elevation) bool { return !slices.Contains(tok.Projects, e.Project) })
	}
	if tok != nil && tok.Role != "" {
		id.tokenCapped = tok.Role != auth.Admin
		id.base = auth.Min(id.base, tok.Role)
		for p, r := range roles {
			roles[p] = auth.Min(r, tok.Role)
		}
		for i := range grants {
			grants[i].Role = auth.Min(grants[i].Role, tok.Role)
		}
	}
	id.bound = maps.Clone(roles)
	for _, e := range grants {
		roles[e.Project] = auth.Max(roles[e.Project], e.Role)
	}
	id.Elevations = grants
	id.Role = id.base
	if len(roles) > 0 {
		id.ProjectRoles = roles
	}
	if !id.baseAll {
		seen := slices.Clone(id.baseIn)
		for p := range roles {
			if !slices.Contains(seen, p) {
				seen = append(seen, p)
			}
		}
		slices.Sort(seen)
		if len(seen) == 0 {
			seen = []string{noProjects}
		}
		id.Projects = seen
	}
	return id
}

// targetProject is the project a request is about: the app's or
// database's (stored, or the first part of a new address), or the
// {project} of /api/projects/... known is false for other requests.
func (s *Server) targetProject(r *http.Request) (project string, known bool) {
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/api/apps/") || strings.HasPrefix(p, "/api/addons/"):
		name := r.PathValue("name")
		if name == "" {
			return "", false
		}
		if strings.HasPrefix(p, "/api/apps/") {
			if a, err := s.store.Get(name); err == nil {
				return a.Project, true
			}
		} else if d, err := s.store.GetDB(name); err == nil {
			return d.Project, true
		}
		if parts := strings.Split(name, app.Sep); len(parts) == 3 {
			return parts[0], true
		}
	case strings.HasPrefix(p, "/api/projects/"):
		if pr := r.PathValue("project"); pr != "" {
			return pr, true
		}
	case strings.HasPrefix(p, "/api/comments/"):
		return s.commentProject(r) // the target's project (comments.go)
	}
	return "", false
}

type idKey struct{}

func who(r *http.Request) identity {
	id, _ := r.Context().Value(idKey{}).(identity)
	return id
}

// need wraps a handler: authenticate, require a role, audit-log writes.
func (s *Server) need(role auth.Role, h http.HandlerFunc) http.HandlerFunc {
	return s.needOpt(role, false, h)
}

// needAny is need for routes about projects named in the body or in a
// stored record (rollouts, watches, checks, status pages, templates,
// apply): the role anywhere is enough to get in, and the handler checks
// each project with sees(), which requires the role there. Never for
// admin routes.
func (s *Server) needAny(role auth.Role, h http.HandlerFunc) http.HandlerFunc {
	if role == auth.Admin {
		panic("needAny: not for admin routes")
	}
	return s.needOpt(role, true, h)
}

func (s *Server) needOpt(role auth.Role, anyProject bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Blocked addresses (addressblocks.go), but never the root token.
		if !s.refuseBlocked(w, r) {
			return
		}
		id, err := s.authenticate(r)
		if err != nil {
			// Failed authentication counts per client address (ratelimits.go).
			if !s.limitAddr(w, r) {
				return
			}
			code := http.StatusUnauthorized
			if isIPRefused(err) {
				code = http.StatusForbidden
			}
			if errors.As(err, new(breakGlassRequired)) {
				writeJSONCode(w, code, map[string]string{"error": err.Error(), "code": "break_glass_required"})
				return
			}
			httpErr(w, code, err)
			return
		}
		if !s.limitIdentity(w, r, id) {
			return
		}
		// A session past the two-factor policy's grace period may only
		// enroll a second factor (twofapolicy.go).
		if id.twoFactorBlocked() && !twoFactorAllowed(r) {
			refuseTwoFactor(w, id.TwoFactor)
			return
		}
		noteTraceIdentity(w, r, id) // the caller's kind on the request's trace (cptraces.go)
		// The role in the project the request is about, else the global one.
		eff := id.global()
		tp, known := s.targetProject(r)
		if known {
			if !id.sees(tp) {
				httpErr(w, http.StatusForbidden, errors.New("not in your projects"))
				return
			}
			eff = id.roleIn(tp)
		} else if anyProject {
			eff = id.best()
		}
		if !eff.Allows(role) {
			httpErr(w, http.StatusForbidden, fmt.Errorf("role %q cannot do this (needs %s)", eff, role))
			return
		}
		if err := id.checkScope(r.Pattern); err != nil {
			httpErr(w, http.StatusForbidden, err)
			return
		}
		// What a token used, for right-sizing its scopes (tokenusage.go).
		id.note = s.usageNoter(id, tp, known, role)
		if id.note != nil {
			if sc, ok := routeScopes[r.Pattern]; ok {
				id.note(sc)
			}
		}
		// Sensitive routes need a recent confirmation from a browser
		// session (reauth.go); tokens have scopes instead.
		if id.Via == "session" && needsReauth(r) {
			if win := s.reauthWindow(); win > 0 && !s.reauthRecent(id, win) {
				refuseReauth(w, win)
				return
			}
		}
		// A lockdown (lockdown.go) stops changes but admins'.
		if !s.lockdownGate(w, r, id, tp, known) {
			return
		}
		// An archived project is read-only (archive.go).
		if !s.archiveGate(w, r, id, tp, known) {
			return
		}
		// A database on its way to another node (dbmove.go).
		if !s.moveGate(w, r) {
			return
		}
		id.Role, id.need = eff, role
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
		r = withAuditNote(r)
		if id.breakGlass != "" {
			addAuditNote(r, "break glass: "+id.breakGlass)
		}
		// Dangerous admin actions under the two-person rule wait for
		// another admin (adminapproval.go).
		var diff *auditDiff
		if s.adminGate(sw, r) {
			diff = s.beginAuditDiff(r) // what the write changes (auditdiff.go)
			h(sw, r)
		}
		// Not plans and dry runs, nor marking the inbox read (a read receipt).
		if (!readOnlyAllowed(r) || r.URL.Path == "/api/system/restore") && r.URL.Path != "/api/me/inbox/read" {
			code := cmp.Or(sw.code, http.StatusOK)
			s.auditChanges(id.Name, r.Method, r, code, "via "+id.Via+auditNote(r), diff.finish(s, r, code))
		}
	}
}

var errUnauth = errors.New("unauthorized")

func (s *Server) authenticate(r *http.Request) (identity, error) {
	if id, ok := r.Context().Value(hookIDKey{}).(identity); ok {
		return id, nil // a deploy hook's call (deployhooks.go), set in-process only
	}
	h := r.Header.Get("Authorization")
	if h == "" && isWebsocket(r) {
		if t := bearerSubprotocol(r); t != "" {
			h = "Bearer " + t
		}
	}
	if h != "" {
		tok := strings.TrimPrefix(h, "Bearer ")
		if s.token != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) == 1 {
			return s.rootIdentity(r) // break-glass only, when restricted (hardening.go)
		}
		if strings.HasPrefix(tok, ciTokenPrefix) {
			return s.ciIdentity(r, tok)
		}
		user, id, secret, ok := auth.ParseToken(tok)
		if !ok {
			return identity{}, errUnauth
		}
		rec, err := s.store.GetToken(user, id)
		if err != nil || !rec.Check(secret) {
			return identity{}, errUnauth
		}
		now := time.Now()
		if rec.Expired(now) {
			return identity{}, fmt.Errorf("token %q expired at %s; create a new one", rec.Name, rec.ExpiresAt.UTC().Format(time.RFC3339))
		}
		u, err := s.store.GetUser(user)
		if err != nil || u.Disabled {
			return identity{}, errUnauth
		}
		if err := s.checkAllowIPs(r, user, fmt.Sprintf("API token %q", rec.Name), rec.AllowIPs); err != nil {
			return identity{}, err
		}
		s.touchToken(user, rec, now)
		s.watchToken(r, user, rec, now)
		ident := s.identityFor(u, "token", rec)
		ident.allowIPs, ident.Scopes, ident.tokenExpires = rec.AllowIPs, rec.Scopes, rec.ExpiresAt
		ident.cred = "token:" + user + "/" + id
		return ident, nil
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
		if err != nil || u.Gen != sess.Gen || u.Disabled {
			return identity{}, errUnauth
		}
		if err := s.sessionLive(r, u, sess); err != nil {
			return identity{}, err
		}
		id := s.identityFor(u, "session", nil)
		id.session = sess.ID
		if sess.ID == "" {
			id.reauthAt = sess.Expires.Add(-auth.SessionTTL)
		} else {
			id.reauthAt = s.sessCache.reauthed(u.Name + "/" + sess.ID)
		}
		id.cred = "session:" + cmp.Or(sess.ID, u.Name)
		if st := s.twoFactorPolicy().state(u, id.identityTop(), time.Now()); st.Status != "" {
			id.TwoFactor = &st
		}
		return id, nil
	}
	// Dev mode (FLOTILA_DEV=true): no root token and no users yet. A
	// production control plane refuses to start without a token (main.go).
	if s.dev && s.token == "" {
		if has, err := s.store.HasUsers(); err == nil && !has {
			return identity{Name: "dev", Role: auth.Admin, Via: "open", base: auth.Admin, baseAll: true}, nil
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

// clientIP is the client's address for sign-in throttling, sign-in
// history and session records: X-Forwarded-For counts only through
// trusted proxies (requestAddr, clientaddr.go), so a client cannot pick a
// fresh address per attempt to get past the per-address limits.
func (s *Server) clientIP(r *http.Request) string {
	if a := s.requestAddr(r); a.IsValid() {
		return a.String()
	}
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// ---- handlers ----

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var body struct{ Username, Password, Code string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	name := strings.ToLower(strings.TrimSpace(body.Username))
	ip := s.clientIP(r)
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
		if u != nil { // unknown names are not recorded (signins.go)
			s.recordSignIn(r, u.Name, "password", "failed", "wrong password")
		}
		httpErr(w, http.StatusUnauthorized, errors.New("wrong username or password"))
		return
	}
	if u.Disabled {
		slog.Warn("login refused: disabled", "user", name, "ip", ip)
		s.recordSignIn(r, u.Name, "password", "refused", "account disabled")
		httpErr(w, http.StatusForbidden, errors.New("this account is disabled"))
		return
	}
	if u.TOTP != "" {
		if strings.TrimSpace(body.Code) == "" {
			// The password was right; ask for the second factor.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			out := map[string]any{"error": "enter the code from your authenticator app", "totp_required": true}
			if len(u.Passkeys) > 0 {
				// A passkey may stand in for the code.
				pk, err := s.passkey2FA(r, u)
				if err != nil {
					httpErr(w, 500, err)
					return
				}
				out["passkey"] = pk
			}
			json.NewEncoder(w).Encode(out)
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
			s.recordSignIn(r, u.Name, "password+totp", "failed", "wrong two-factor code")
			httpErr(w, http.StatusUnauthorized, errors.New("wrong two-factor code"))
			return
		}
	}
	u = s.markWeakPassword(u, body.Password)
	if err := s.issueSession(w, r, u, "password"); err != nil {
		httpErr(w, 500, err)
		return
	}
	method := "password"
	if u.TOTP != "" {
		method = "password+totp"
	}
	s.recordSignIn(r, u.Name, method, "ok", "")
	slog.Info("audit", "user", u.Name, "via", "session", "method", "LOGIN", "ip", ip)
	s.audit(u.Name, "LOGIN", r, http.StatusOK, "password sign-in from "+ip)
	writeJSON(w, s.identityFor(u, "session", nil).view())
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.endSession(r)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r)})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) { writeJSON(w, who(r).view()) }

// view is the identity as /api/me shows it: role is the global one, and
// project_roles the effective role per project (with a project limit:
// for every visible project; without one: where bindings raise it).
func (id identity) view() identity {
	v := id
	v.Role = id.global()
	v.ProjectRoles = map[string]auth.Role{}
	for p := range id.ProjectRoles {
		v.ProjectRoles[p] = id.roleIn(p)
	}
	for _, p := range id.Projects {
		if p != noProjects {
			v.ProjectRoles[p] = id.roleIn(p)
		}
	}
	if len(v.ProjectRoles) == 0 {
		v.ProjectRoles = nil
	}
	return v
}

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
	if err := s.checkNewPassword(r.Context(), body.New, personalTerms(u)...); err != nil {
		httpErr(w, 422, err)
		return
	}
	u.Hash, u.Gen, u.WeakPassword = auth.HashPassword(body.New), u.Gen+1, false
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.issueSession(w, r, u, "password"); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
	// Bindings: the user's own roles in single projects.
	Bindings []auth.Binding `json:"bindings"`
	// Teams the user is a member of.
	Teams []string `json:"teams"`
	// Disabled: cannot sign in; SCIM: the provider managing the account.
	Disabled bool   `json:"disabled"`
	SCIM     string `json:"scim,omitempty"`
	Passkeys int    `json:"passkeys"`
	// TwoFactorPolicy: where the user stands under the cluster's
	// two-factor policy (omitted: not covered).
	TwoFactorPolicy *twoFactorState `json:"two_factor_policy,omitempty"`
	// SSOBindings: project roles from SSO group mappings (provider set).
	SSOBindings []ssoBinding `json:"sso_bindings,omitempty"`
	// WeakPassword: the last password sign-in used a password the
	// password rules refuse (passwordpolicy.go).
	WeakPassword bool `json:"weak_password,omitempty"`
}

func viewUser(u *auth.User, tokens int, teams []auth.Team) userView {
	sso := u.SSO
	if sso == nil {
		sso = map[string]string{}
	}
	v := userView{u.Name, u.Role, u.Hash != "", tokens, u.Created, u.Projects, u.TOTP != "", sso, u.Bindings, []string{}, u.Disabled, u.SCIM, len(u.Passkeys), nil, nil, u.WeakPassword && u.Hash != ""}
	if v.Bindings == nil {
		v.Bindings = []auth.Binding{}
	}
	v.SSOBindings = ssoBindings(u)
	for _, t := range teams {
		if slices.Contains(t.Members, u.Name) {
			v.Teams = append(v.Teams, t.Name)
		}
	}
	return v
}

// validBindings checks and normalizes role bindings (one per project,
// sorted by project).
func validBindings(bs []auth.Binding) ([]auth.Binding, error) {
	seen := map[string]bool{}
	out := []auth.Binding{}
	for _, b := range bs {
		if err := app.ValidProject(b.Project); err != nil {
			return nil, fmt.Errorf("bindings: %w", err)
		}
		if !b.Role.Valid() {
			return nil, fmt.Errorf("bindings: role %q in %s: one of admin, deployer, viewer", b.Role, b.Project)
		}
		if seen[b.Project] {
			return nil, fmt.Errorf("bindings: project %s twice", b.Project)
		}
		seen[b.Project] = true
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b auth.Binding) int { return strings.Compare(a.Project, b.Project) })
	return out, nil
}

func (s *Server) listUsers(w http.ResponseWriter, _ *http.Request) {
	us, err := s.store.ListUsers()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	teams, _ := s.store.ListTeams()
	pol, now := s.twoFactorPolicy(), time.Now()
	out := []userView{}
	for _, u := range us {
		toks, _ := s.store.ListTokens(u.Name)
		v := viewUser(u, len(toks), teams)
		if st := pol.state(u, topRole(u, teams), now); st.Status != "" {
			v.TwoFactorPolicy = &st
		}
		out = append(out, v)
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
		// Bindings: roles in single projects; omitted = keep, [] = none.
		Bindings *[]auth.Binding `json:"bindings"`
		// SSO links per provider: {"google":"jane@firma.sk","github":"jane"};
		// omitted = keep, a provider with "" (or null) = unlink.
		SSO map[string]*string `json:"sso"`
		// Disabled: the account cannot sign in or use its tokens.
		Disabled *bool `json:"disabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&body); err != nil {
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
	created, oldRole := u.Role == "", u.Role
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
		} else if err := s.checkNewPassword(r.Context(), *body.Password, personalTerms(u)...); err != nil {
			httpErr(w, 422, err)
			return
		} else {
			u.Hash = auth.HashPassword(*body.Password)
		}
		u.WeakPassword = false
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
	if body.Bindings != nil {
		bs, err := validBindings(*body.Bindings)
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		u.Bindings = bs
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
			// Unlinked: what the provider's group mappings gave goes too.
			if _, _, _, err := s.applySSOGroups(prov, nil, u, nil, false, true); err != nil {
				httpErr(w, 500, err)
				return
			}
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
	if body.Disabled != nil && *body.Disabled != u.Disabled {
		if *body.Disabled && who(r).Name == name && who(r).Via != "root" {
			httpErr(w, 422, errors.New("you cannot disable yourself"))
			return
		}
		u.Disabled = *body.Disabled
		u.Gen++ // ends the sessions
	}
	if u.Role == auth.Admin && len(u.Projects) > 0 {
		httpErr(w, 422, errors.New("admins are global: remove the projects or pick deployer/viewer"))
		return
	}
	if err := s.store.PutUser(u); err != nil {
		httpErr(w, 500, err)
		return
	}
	// What changed in who may do what, for the audit log (role
	// escalation, anomalies.go).
	switch {
	case created:
		addAuditNote(r, "created as "+string(u.Role))
	case u.Role != oldRole:
		addAuditNote(r, fmt.Sprintf("role %s -> %s", oldRole, u.Role))
	}
	if !created && (body.Bindings != nil || body.Projects != nil) {
		addAuditNote(r, "bindings changed")
	}
	toks, _ := s.store.ListTokens(u.Name)
	teams, _ := s.store.ListTeams()
	writeJSON(w, viewUser(u, len(toks), teams))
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
	if err := s.dropMember(name); err != nil {
		slog.Warn("users: not removed from teams", "user", name, "err", err)
	}
	if err := s.store.PutContacts(name, nil); err != nil {
		slog.Warn("users: contact methods not removed", "user", name, "err", err)
	}
	if err := s.store.DeleteNotifyPrefs(name); err != nil {
		slog.Warn("users: notification preferences not removed", "user", name, "err", err)
	}
	if err := s.store.DeleteInbox(name); err != nil {
		slog.Warn("users: inbox state not removed", "user", name, "err", err)
	}
	if err := s.store.DeleteUserPrefs(name); err != nil {
		slog.Warn("users: preferences not removed", "user", name, "err", err)
	}
	if _, err := s.store.DeleteCalendarFeedsOf(name); err != nil {
		slog.Warn("users: on-call calendar feed not removed", "user", name, "err", err)
	}
	if err := s.store.DeleteLogSearches(store.LogSearchPath("", name)); err != nil {
		slog.Warn("users: saved log searches not removed", "user", name, "err", err)
	}
	if err := s.store.DeleteSQLQueries(store.SQLQueryPath("", name)); err != nil {
		slog.Warn("users: saved queries not removed", "user", name, "err", err)
	}
	if err := s.store.DeleteSlackLinksOf(name); err != nil {
		slog.Warn("users: Slack links not removed", "user", name, "err", err)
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
	now := time.Now().UTC()
	out := make([]tokenWithUsage, 0, len(toks))
	for _, t := range toks {
		t.Hash = ""
		out = append(out, tokenWithUsage{Token: t, Usage: s.tokenUsageReport(user, t, now)})
	}
	writeJSON(w, out)
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) {
	user, ok := s.tokenOwner(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
		// Projects limits the token to these projects (elsewhere it can
		// only read what the user sees); empty = the user's full access.
		Projects []string `json:"projects"`
		// Role caps the token's role; empty = the user's role.
		Role auth.Role `json:"role"`
		// ExpiresIn ("90d", "12h") or ExpiresAt: when it stops working;
		// neither = never (unless the cluster sets a maximum lifetime).
		ExpiresIn string    `json:"expires_in"`
		ExpiresAt time.Time `json:"expires_at"`
		// AllowIPs: CIDRs or addresses the token may be used from
		// (empty: anywhere; clientaddr.go).
		AllowIPs []string `json:"allow_ips"`
		// Scopes: what the token is for (scopes.go); empty = everything
		// the role allows.
		Scopes []string `json:"scopes"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body)
	body.Name = strings.TrimSpace(body.Name)
	if body.Role != "" && !body.Role.Valid() {
		httpErr(w, 422, fmt.Errorf("role %q: one of admin, deployer, viewer (or empty for the user's own)", body.Role))
		return
	}
	body.Projects = slices.Compact(slices.Sorted(slices.Values(body.Projects)))
	for _, p := range body.Projects {
		if err := app.ValidProject(p); err != nil {
			httpErr(w, 422, fmt.Errorf("projects: %w", err))
			return
		}
	}
	// A limited token cannot mint a token with more access than itself:
	// one limited to projects or capped to a role makes none at all.
	if r.PathValue("name") == "" && (who(r).tokenLimited || who(r).tokenCapped) {
		httpErr(w, 403, errors.New("a token limited to projects or a role cannot create tokens"))
		return
	}
	if body.Name == "" || len(body.Name) > 60 {
		httpErr(w, 422, errors.New("name is required (what is this token for?), max 60 characters"))
		return
	}
	allow, err := s.tokenAllowIPs(r, body.AllowIPs)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	scopes, err := normalizeScopes(body.Scopes)
	if err == nil {
		scopes, err = scopesWithin(scopes, who(r).Scopes)
	}
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	now := time.Now().UTC()
	exp, err := tokenExpiry(body.ExpiresIn, body.ExpiresAt, s.tokenMaxDays(), now)
	if err == nil && user == who(r).Name {
		exp, err = expiryWithin(exp, who(r).tokenExpires)
	}
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	toks, _ := s.store.ListTokens(user)
	live := 0
	for _, t := range toks {
		if !t.Expired(now) {
			live++
		}
	}
	if live >= 20 {
		httpErr(w, 422, errors.New("token limit reached (20); revoke one first"))
		return
	}
	secret, rec := auth.NewToken(user, body.Name)
	rec.Projects, rec.Role, rec.ExpiresAt, rec.AllowIPs, rec.Scopes = body.Projects, body.Role, exp, allow, scopes
	rec.CreatedIP = s.clientIP(r)
	if err := s.store.PutToken(user, rec); err != nil {
		httpErr(w, 500, err)
		return
	}
	// The only time the token is ever returned.
	writeJSON(w, map[string]any{"token": secret, "id": rec.ID, "name": rec.Name, "created": rec.Created, "projects": rec.Projects, "role": rec.Role, "expires_at": nilTime(rec.ExpiresAt), "allow_ips": rec.AllowIPs, "scopes": rec.Scopes})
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
