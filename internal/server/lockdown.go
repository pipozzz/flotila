package server

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Lockdown mode for incident response (POST/DELETE
// /api/hardening/lockdown, admin): one switch that stops changes while
// admins investigate a suspected compromise. The record is
// flotila/lockdown (store/lockdown.go); every replica reads it at most
// lockdownTTL old. While it is on, for requests it covers (scope
// "cluster": all; a project's name: requests about that project, its
// apps and databases):
//
//   - writes through need() from anyone but a cluster admin answer 423
//     with code lockdown, except a user's own credentials (password,
//     second factor, sessions, deleting own tokens, step-up);
//   - API tokens and CI tokens of non-admins answer 401 lockdown, unless
//     allow_tokens lists them ("<user>/<token id>", "ci:<project>/<rule>");
//   - terminals, file copies, proxy tunnels and temporary database
//     credentials are refused for everyone but cluster admins, who give a
//     reason (X-Flotila-Reason, the websocket subprotocol reason.…, or
//     the root token's break-glass reason): 428 reason_required without;
//   - work that runs in nobody's session (deploy hooks, registry
//     webhooks, scheduled deploys, release pipelines, GitOps applies,
//     image-watch rollouts, rollout batches, pushed builds' deploys) waits
//     with a status that says so; backups, alerts, uptime checks and the
//     other safety loops keep running.
//
// Unread (Nomad down before the first read): off, since writes fail
// without Nomad anyway; a replica that read it once keeps the last value.

const (
	lockdownTTL       = 5 * time.Second
	lockdownCluster   = "cluster"
	lockdownMaxTokens = 50
)

type lockdownCache struct {
	mu      sync.Mutex
	at      time.Time
	known   bool
	reading bool // a read is under way (others answer from the cache)
	rec     store.Lockdown
}

// lockdown is the record in force (cached lockdownTTL per replica). The
// read is stale (any server) and outside the lock: without quorum the
// requests on this replica go on with the last value instead of waiting.
func (s *Server) lockdown() store.Lockdown {
	c := &s.lock
	c.mu.Lock()
	if (c.known && time.Since(c.at) < lockdownTTL) || s.store == nil || (c.known && c.reading) {
		defer c.mu.Unlock()
		return c.rec // s.store nil: a server without state (unit tests)
	}
	c.reading = true
	c.mu.Unlock()
	l, err := s.store.GetLockdownStale()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reading, c.at = false, time.Now()
	if err != nil {
		slog.Warn("lockdown: not read", "err", err)
		return c.rec
	}
	c.rec, c.known = *l, true
	return c.rec
}

func (s *Server) setLockdownCache(l store.Lockdown) {
	s.lock.mu.Lock()
	s.lock.rec, s.lock.known, s.lock.at = l, true, time.Now()
	s.lock.mu.Unlock()
}

// lockdownCovers: a lockdown in force covers requests about project
// (known false: a request about no single project).
func lockdownCovers(l store.Lockdown, project string, known bool) bool {
	if !l.On {
		return false
	}
	return l.Scope == "" || l.Scope == lockdownCluster || (known && l.Scope == project)
}

// lockedFor is the message for background work in project while a
// lockdown covers it or the project is archived ("" = neither).
func (s *Server) lockedFor(project string) string {
	l := s.lockdown()
	if !lockdownCovers(l, project, project != "") {
		return s.archivedMsg(project) // an archived project waits too (archive.go)
	}
	return "paused: lockdown since " + l.At.UTC().Format(time.RFC3339) + " (lifted by an admin under Users → Hardening)"
}

// clusterAdmin: the identity is an admin everywhere (not a token capped
// or limited to projects).
func (id identity) clusterAdmin() bool {
	return id.base == auth.Admin && id.baseAll && !id.tokenCapped && !id.tokenLimited
}

// lockdownSessionRoutes: sessions inside apps and databases (and
// credentials into them) that only cluster admins with a reason open
// while locked down.
var lockdownSessionRoutes = map[string]bool{
	"GET /api/apps/{name}/exec":                true,
	"GET /api/addons/{name}/exec":              true,
	"GET /api/apps/{name}/files":               true,
	"PUT /api/apps/{name}/files":               true,
	"GET /api/apps/{name}/files/stat":          true,
	"GET /api/addons/{name}/files":             true,
	"PUT /api/addons/{name}/files":             true,
	"GET /api/addons/{name}/files/stat":        true,
	"GET /api/addons/{name}/proxy":             true,
	"GET /api/apps/{name}/proxy":               true,
	"POST /api/addons/{name}/temp-credentials": true,
}

// lockdownOwnRoutes: writes about the caller's own account that stay
// open to everyone (changing a password or second factor, ending
// sessions, deleting own tokens is what a user does after a compromise).
var lockdownOwnRoutes = map[string]bool{
	"PUT /api/me/password":                 true,
	"DELETE /api/me/tokens/{id}":           true,
	"POST /api/me/totp":                    true,
	"POST /api/me/totp/confirm":            true,
	"POST /api/me/totp/recovery":           true,
	"DELETE /api/me/totp":                  true,
	"POST /api/me/passkeys/options":        true,
	"POST /api/me/passkeys":                true,
	"PATCH /api/me/passkeys/{id}":          true,
	"DELETE /api/me/passkeys/{id}":         true,
	"DELETE /api/me/sessions":              true,
	"DELETE /api/me/slack/links/{id}":      true,
	"DELETE /api/me/sessions/{id}":         true,
	"POST /api/me/reauth":                  true,
	"POST /api/me/reauth/passkey/options":  true,
	"POST /api/me/inbox/read":              true,
	"PUT /api/me/prefs":                    true,
	"POST /api/announcements/{id}/dismiss": true,
	"DELETE /api/shares/{id}":              true, // revoking a link that leaks
}

// credentialAllowed: the request's API or CI token is on allow_tokens.
func credentialAllowed(l store.Lockdown, id identity) bool {
	var key string
	switch {
	case strings.HasPrefix(id.cred, "token:"):
		key = strings.TrimPrefix(id.cred, "token:")
	case strings.HasPrefix(id.Via, "ci"):
		key = id.Name // ci:<project>/<rule>
	default:
		return false
	}
	return slices.Contains(l.AllowTokens, key)
}

// lockdownGate answers and returns false when a lockdown refuses the
// request (need() calls it after authentication and the role check).
func (s *Server) lockdownGate(w http.ResponseWriter, r *http.Request, id identity, project string, known bool) bool {
	l := s.lockdown()
	if !lockdownCovers(l, project, known) {
		return true
	}
	// "session+mcp" (an AI agent's tool), "session+admin-approval" (a
	// change another admin approved): what counts is the credential.
	via, _, _ := strings.Cut(id.Via, "+")
	admin := id.clusterAdmin()
	since := l.At.UTC().Format(time.RFC3339)
	refuse := func(code int, msg string) bool {
		writeJSONCode(w, code, map[string]any{"code": "lockdown", "since": l.At, "scope": cmp.Or(l.Scope, lockdownCluster), "error": msg})
		return false
	}
	user := via == "session" || via == "token" || via == "ci" || via == "root" || via == "open"
	allowed := false
	if (via == "token" || via == "ci") && !admin {
		if allowed = credentialAllowed(l, id); !allowed {
			return refuse(http.StatusUnauthorized, "lockdown since "+since+": API and CI tokens of non-admins are refused until an admin lifts it")
		}
	}
	if !user {
		// Deploy hooks, registry webhooks, pipelines, scheduled deploys,
		// GitOps, watches and rollouts: paused, whatever role they run with.
		return refuse(http.StatusLocked, "lockdown since "+since+": automated changes ("+via+") are paused until an admin lifts it")
	}
	if lockdownSessionRoutes[r.Pattern] {
		if !admin {
			return refuse(http.StatusLocked, "lockdown since "+since+": terminals, file copies, proxy tunnels and temporary database credentials are for admins only")
		}
		reason, err := sessionReason(r)
		if err != nil {
			httpErr(w, 422, err)
			return false
		}
		if cmp.Or(reason, id.breakGlass) == "" {
			writeJSONCode(w, http.StatusPreconditionRequired, map[string]any{"code": "reason_required", "lockdown": true,
				"error": "lockdown: say why in " + sessionReasonHeader + " (the CLI: -reason) to open this during the lockdown"})
			return false
		}
		slog.Warn("audit", "user", id.Name, "via", id.Via, "method", "LOCKDOWN-SESSION", "path", r.URL.Path, "reason", cmp.Or(reason, id.breakGlass))
		return true
	}
	if r.Method == http.MethodGet || readOnlyAllowed(r) || admin || allowed || lockdownOwnRoutes[r.Pattern] {
		return true
	}
	return refuse(http.StatusLocked, "lockdown since "+since+": changes are refused for everyone but admins until it is lifted")
}

// ---------- API ----------

type lockdownView struct {
	On    bool      `json:"on"`
	Scope string    `json:"scope,omitempty"`
	Since time.Time `json:"since,omitzero"`
	By    string    `json:"by,omitempty"`
	// Reason and AllowTokens: admins only.
	Reason          string    `json:"reason,omitempty"`
	AllowTokens     []string  `json:"allow_tokens,omitempty"`
	RevokedSessions int       `json:"revoked_sessions,omitempty"`
	RevokedTokens   int       `json:"revoked_tokens,omitempty"`
	LiftedBy        string    `json:"lifted_by,omitempty"`
	LiftedAt        time.Time `json:"lifted_at,omitzero"`
	// Exempt: the caller is a cluster admin (changes keep working).
	Exempt bool `json:"exempt"`
}

func lockdownViewOf(l store.Lockdown, id identity) lockdownView {
	v := lockdownView{On: l.On, LiftedBy: l.LiftedBy, LiftedAt: l.LiftedAt, Exempt: id.clusterAdmin()}
	if l.On {
		v.Scope, v.Since, v.By = cmp.Or(l.Scope, lockdownCluster), l.At, l.By
		if v.Scope != lockdownCluster && !id.clusterAdmin() && !id.sees(v.Scope) {
			// A project the caller does not see: not named, and nothing
			// of theirs is covered.
			v = lockdownView{Exempt: true}
		}
	}
	if id.clusterAdmin() {
		v.Reason, v.AllowTokens, v.RevokedSessions, v.RevokedTokens = l.Reason, l.AllowTokens, l.RevokedSessions, l.RevokedTokens
	}
	return v
}

// GET /api/hardening/lockdown (viewer): whether a lockdown is on (the
// UI's banner); the reason and allowed tokens for admins only.
func (s *Server) getLockdown(w http.ResponseWriter, r *http.Request) {
	l, err := s.store.GetLockdown()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	s.setLockdownCache(*l)
	writeJSON(w, lockdownViewOf(*l, who(r)))
}

type lockdownBody struct {
	Reason      string   `json:"reason"`
	Scope       string   `json:"scope"`
	AllowTokens []string `json:"allow_tokens"`
	// RevokeSessions: end every browser session but the caller's.
	RevokeSessions bool `json:"revoke_sessions"`
	// RevokeTokens: delete the API tokens of non-admins (and admins'
	// tokens capped below admin or limited to projects), except those on
	// allow_tokens and the caller's own.
	RevokeTokens bool `json:"revoke_tokens"`
}

var allowTokenRe = regexp.MustCompile(`^(?:[a-zA-Z0-9][a-zA-Z0-9._@-]{0,63}/[a-zA-Z0-9_-]{1,64}|ci:[a-z0-9-]{1,63}/[a-zA-Z0-9_-]{1,64})$`)

func normalizeAllowTokens(in []string) ([]string, error) {
	out := []string{}
	for _, t := range in {
		t = strings.TrimSpace(t)
		if t == "" || slices.Contains(out, t) {
			continue
		}
		if !allowTokenRe.MatchString(t) {
			return nil, fmt.Errorf("allow_tokens: %q is not <user>/<token id> or ci:<project>/<rule>", t)
		}
		out = append(out, t)
	}
	if len(out) > lockdownMaxTokens {
		return nil, fmt.Errorf("allow_tokens: at most %d", lockdownMaxTokens)
	}
	slices.Sort(out)
	return out, nil
}

// POST /api/hardening/lockdown {"reason","scope","allow_tokens",
// "revoke_sessions","revoke_tokens"} (admin): turns the lockdown on, or
// changes the one in force (its start stays).
func (s *Server) postLockdown(w http.ResponseWriter, r *http.Request) {
	var b lockdownBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	id := who(r)
	if !id.clusterAdmin() {
		httpErr(w, 403, errors.New("lockdown: an admin of the whole cluster (not a token capped or limited to projects)"))
		return
	}
	b.Reason = strings.TrimSpace(b.Reason)
	if err := app.CheckReason(b.Reason); err != nil {
		httpErr(w, 422, err)
		return
	}
	b.Scope = cmp.Or(strings.TrimSpace(b.Scope), lockdownCluster)
	if b.Scope != lockdownCluster {
		if _, err := s.store.GetProject(b.Scope); errors.Is(err, store.ErrNotFound) {
			httpErr(w, 422, fmt.Errorf("scope: %q is neither cluster nor a project", b.Scope))
			return
		} else if err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	allow, err := normalizeAllowTokens(b.AllowTokens)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	cur, err := s.store.GetLockdown()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	now := time.Now().UTC()
	l := *cur
	first := !l.On
	if first {
		l = store.Lockdown{On: true, At: now, By: id.Name, LiftedBy: cur.LiftedBy, LiftedAt: cur.LiftedAt}
	}
	l.Reason, l.Scope, l.AllowTokens = b.Reason, b.Scope, allow
	if b.RevokeSessions {
		n, err := s.lockdownRevokeSessions(id)
		l.RevokedSessions += n
		if err != nil {
			slog.Warn("lockdown: sessions not all revoked", "err", err)
		}
	}
	if b.RevokeTokens {
		n, err := s.lockdownRevokeTokens(id, allow)
		l.RevokedTokens += n
		if err != nil {
			slog.Warn("lockdown: tokens not all revoked", "err", err)
		}
	}
	if err := s.store.PutLockdown(&l); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.setLockdownCache(l)
	note := fmt.Sprintf("lockdown (%s): %s", l.Scope, l.Reason)
	if b.RevokeSessions || b.RevokeTokens {
		note += fmt.Sprintf("; revoked %d sessions, %d tokens", l.RevokedSessions, l.RevokedTokens)
	}
	addAuditNote(r, note)
	if first {
		detail := fmt.Sprintf("%s put %s in lockdown: %s. Changes by non-admins, their API and CI tokens, terminals and automated deploys are refused until an admin lifts it.",
			id.Name, lockdownWhat(l.Scope), l.Reason)
		s.lockdownEvent("lockdown_enabled", id.Name, l.Scope, detail, now)
	} else {
		s.emit(store.Event{Time: now, Type: "hardening_changed", Name: "lockdown", User: id.Name, Detail: "lockdown changed: " + note})
	}
	writeJSON(w, lockdownViewOf(l, id))
}

func lockdownWhat(scope string) string {
	if scope == lockdownCluster || scope == "" {
		return "the cluster"
	}
	return "project " + scope
}

// DELETE /api/hardening/lockdown (admin): lifts the lockdown.
func (s *Server) deleteLockdown(w http.ResponseWriter, r *http.Request) {
	id := who(r)
	if !id.clusterAdmin() {
		httpErr(w, 403, errors.New("lockdown: an admin of the whole cluster (not a token capped or limited to projects)"))
		return
	}
	cur, err := s.store.GetLockdown()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !cur.On {
		writeJSON(w, lockdownViewOf(*cur, id))
		return
	}
	now := time.Now().UTC()
	l := *cur
	l.On, l.LiftedBy, l.LiftedAt = false, id.Name, now
	if err := s.store.PutLockdown(&l); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.setLockdownCache(l)
	took := now.Sub(cur.At).Round(time.Minute)
	addAuditNote(r, "lockdown lifted after "+took.String())
	s.lockdownEvent("lockdown_lifted", id.Name, cur.Scope, fmt.Sprintf("%s lifted the lockdown of %s after %s (it was: %s)", id.Name, lockdownWhat(cur.Scope), took, cur.Reason), now)
	writeJSON(w, lockdownViewOf(l, id))
}

// lockdownEvent records the event and sends it to every notification
// channel, whatever they subscribe to.
func (s *Server) lockdownEvent(kind, user, scope, detail string, now time.Time) {
	project := ""
	if scope != lockdownCluster {
		project = scope
	}
	slog.Warn(kind, "user", user, "scope", scope)
	s.emit(store.Event{Time: now, Type: kind, Name: "lockdown", Project: project, User: user, Detail: detail})
	e := event{Key: "lockdown/" + now.Format(time.RFC3339Nano), Event: kind, Name: "lockdown", Project: project, Time: now, Detail: detail}
	go func() {
		chans, err := s.store.ListChannels()
		if err != nil {
			slog.Warn("lockdown: channels", "err", err)
			return
		}
		for _, c := range chans {
			e.channels = append(e.channels, c.Name)
		}
		s.dispatch(chans, e)
	}()
}

// lockdownRevokeSessions ends every browser session but the caller's own
// (its other sessions too); it returns how many records went.
func (s *Server) lockdownRevokeSessions(caller identity) (int, error) {
	users, err := s.store.ListUsers()
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, u := range users {
		keep := ""
		if u.Name == caller.Name && caller.Via == "session" {
			keep = caller.session
		}
		// A new generation ends the sessions without a record; not for
		// the caller's own (an old cookie without a record is theirs).
		if !(u.Name == caller.Name && caller.Via == "session") {
			u.Gen++
			if err := s.store.PutUser(u); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		before, _ := s.store.SessionsLeader(u.Name)
		if err := s.revokeSessions(u.Name, func(x store.SessionRec) bool { return x.ID != keep }); err != nil {
			errs = append(errs, err)
			continue
		}
		for _, x := range before {
			if x.ID != keep {
				n++
			}
		}
	}
	return n, errors.Join(errs...)
}

// lockdownRevokeTokens deletes API tokens that do not act as a cluster
// admin, except allowed ones and the caller's own.
func (s *Server) lockdownRevokeTokens(caller identity, allow []string) (int, error) {
	toks, err := s.store.AllTokens()
	if err != nil {
		return 0, err
	}
	users, err := s.store.ListUsers()
	if err != nil {
		return 0, err
	}
	admins := map[string]bool{}
	for _, u := range users {
		admins[u.Name] = u.Role == auth.Admin && len(u.Projects) == 0 && !u.Disabled
	}
	n := 0
	var errs []error
	for _, t := range toks {
		key := t.User + "/" + t.ID
		if slices.Contains(allow, key) || caller.cred == "token:"+key {
			continue
		}
		if admins[t.User] && (t.Role == "" || t.Role == auth.Admin) && len(t.Projects) == 0 {
			continue
		}
		if err := s.store.DeleteToken(t.User, t.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// checkLockdown: the health check fails while a lockdown is on.
func (s *Server) checkLockdown() healthCheck {
	const id, cat, title = "lockdown", "security", "Lockdown"
	c := healthCheck{ID: id, Category: cat, Title: title, Status: "ok", Finding: "no lockdown", Docs: "/guide/hardening#lockdown"}
	l, err := s.store.GetLockdown()
	if err != nil {
		return unknownCheck(id, cat, title, err)
	}
	if l.On {
		c.Status = "fail"
		c.Finding = fmt.Sprintf("%s is in lockdown since %s (by %s): %s", lockdownWhat(l.Scope), l.At.UTC().Format(time.RFC3339), l.By, l.Reason)
		c.Hint = "lift it when the investigation is over (Users → Hardening, or flotila lockdown off)"
	}
	return c
}
