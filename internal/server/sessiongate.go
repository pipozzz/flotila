package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Session justification and approvals (app.TerminalPolicy): sessions
// inside an app or database (terminals, file copies, proxy tunnels, SQL
// console writes) say why when the project requires it, and in its
// protected environments need a grant when it requires approval. A grant
// is an access request of kind "session" (server/access.go): asked for
// with a reason and minutes, decided by an admin of the project or the
// approvers team of the environment or the access policy, in force for
// that user and that app or database until it ends.
//
// The reason travels in the header X-Flotila-Reason (or, base64url, in
// X-Flotila-Reason-Base64: a browser sends Latin-1 headers only); a
// browser's websocket cannot set headers, so it sends the subprotocol
// reason.<base64url> (never echoed back). It is kept in the recording's
// title, the terminal_session/file_copy event and the audit note.

const (
	sessionReasonHeader = "X-Flotila-Reason"
	sessionReasonProto  = "reason."
)

type sessionKey struct{}

// sessionInfo is what the gate let through: the reason and the grant.
type sessionInfo struct {
	Reason string
	Grant  string
}

// sessionReason reads the reason a request gives ("" for none).
func sessionReason(r *http.Request) (string, error) {
	v := r.Header.Get(sessionReasonHeader)
	if enc := r.Header.Get(sessionReasonHeader + "-Base64"); v == "" && enc != "" {
		// A browser's fetch sends header values in Latin-1 only.
		b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(enc, "="))
		if err != nil {
			return "", errors.New("reason: " + sessionReasonHeader + "-Base64 is not base64url")
		}
		v = string(b)
	}
	if v == "" && isWebsocket(r) {
		for _, p := range strings.Split(r.Header.Get("Sec-Websocket-Protocol"), ",") {
			if enc, ok := strings.CutPrefix(strings.TrimSpace(p), sessionReasonProto); ok {
				b, err := base64.RawURLEncoding.DecodeString(enc)
				if err != nil {
					return "", errors.New("reason: the subprotocol is not base64url")
				}
				v = string(b)
			}
		}
	}
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	return v, app.CheckReason(v)
}

// sessionScope is the project, environment and kind of the app or
// database a session route is for.
func (s *Server) sessionScope(r *http.Request) (project, env string, isDB bool, err error) {
	name := r.PathValue("name")
	isDB = strings.HasPrefix(r.URL.Path, "/api/addons/")
	if p, e, _ := splitID(name); p != "" {
		return p, e, isDB, nil
	}
	if isDB { // records from before environments
		d, err := s.store.GetDB(name)
		if err != nil {
			return "", "", isDB, err
		}
		return d.Project, d.Environment, isDB, nil
	}
	a, err := s.store.Get(name)
	if err != nil {
		return "", "", isDB, err
	}
	return a.Project, a.Environment, isDB, nil
}

// terminalPolicy is the project's terminal policy and whether the
// environment is protected (nil policy: none; an unreadable project is
// an error, so a passing Nomad error cannot let a session through).
func (s *Server) terminalPolicy(project, env string) (*app.TerminalPolicy, bool, error) {
	if project == "" {
		return nil, false, nil
	}
	p, err := s.store.GetProject(project)
	if errors.Is(err, store.ErrNotFound) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	return p.Terminal, p.ProtectionOf(env) != nil, nil
}

// sessionGrant is the user's grant in force for target.
func (s *Server) sessionGrant(user, target string) (*store.AccessRequest, *store.AccessRequest) {
	all, err := s.store.ListAccess()
	if err != nil {
		slog.Warn("session: access requests not read", "err", err)
		return nil, nil
	}
	now := time.Now()
	var grant, open *store.AccessRequest
	for _, a := range all {
		if !a.Session() || a.User != user || a.Target != target {
			continue
		}
		if a.Active(now) && (grant == nil || a.Until.After(grant.Until)) {
			grant = a
		}
		if a.Open(now) {
			open = a
		}
	}
	return grant, open
}

// gateSession applies the project's terminal policy to a session route
// (what: "a terminal", "a file copy"...). It answers and returns false
// when the session may not start: 422 for a malformed reason, 428
// reason_required, 403 approval_required. The returned request carries
// the reason and grant for sessionNote.
func (s *Server) gateSession(w http.ResponseWriter, r *http.Request, what string) (*http.Request, bool) {
	reason, err := sessionReason(r)
	if err != nil {
		httpErr(w, 422, err)
		return r, false
	}
	id := who(r)
	if reason == "" {
		reason = id.breakGlass
	}
	project, env, _, err := s.sessionScope(r)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return r, false
	}
	var pol *app.TerminalPolicy
	protected := false
	if err == nil {
		pol, protected, err = s.terminalPolicy(project, env)
	}
	if err != nil {
		httpErr(w, 503, fmt.Errorf("the project's terminal policy could not be read: %w", err))
		return r, false
	}
	info := &sessionInfo{Reason: reason}
	if pol != nil && pol.RequireApproval && protected && id.Via != "root" {
		target := r.PathValue("name")
		grant, open := s.sessionGrant(id.Name, target)
		if grant == nil {
			out := map[string]any{"code": "approval_required", "target": target, "max_minutes": pol.GrantMinutes(),
				"error": fmt.Sprintf("%s in %s needs an approved request: environment %s of project %s is protected (ask with `flotila exec -reason`, or on the Access page)", what, target, env, project)}
			if open != nil {
				out["request"] = open.ID
				out["error"] = fmt.Sprintf("%s in %s waits for request %s to be approved", what, target, open.ID)
			}
			writeJSONCode(w, http.StatusForbidden, out)
			return r, false
		}
		info.Grant = grant.ID
		if info.Reason == "" {
			info.Reason = grant.Reason
		}
	}
	if pol != nil && pol.RequireReason && info.Reason == "" {
		writeJSONCode(w, http.StatusPreconditionRequired, map[string]string{"code": "reason_required",
			"error": fmt.Sprintf("%s in project %s needs a reason: send it in %s (the CLI: -reason)", what, project, sessionReasonHeader)})
		return r, false
	}
	if info.Reason != "" {
		addAuditNote(r, "reason: "+info.Reason)
	}
	if info.Grant != "" {
		addAuditNote(r, "grant "+info.Grant)
	}
	return r.WithContext(context.WithValue(r.Context(), sessionKey{}, info)), true
}

// sessionNote is "; reason: …; grant …" for the session's records.
func sessionNote(r *http.Request) string {
	info, _ := r.Context().Value(sessionKey{}).(*sessionInfo)
	if info == nil {
		return ""
	}
	var b strings.Builder
	if info.Reason != "" {
		b.WriteString("; reason: " + info.Reason)
	}
	if info.Grant != "" {
		b.WriteString("; grant " + info.Grant)
	}
	return b.String()
}

// requestSession: POST /api/access {"kind":"session","target","minutes",
// "reason","break_glass"}: a grant for sessions in one app or database of
// a protected environment whose project requires approval.
func (s *Server) requestSession(w http.ResponseWriter, id identity, body accessBody) {
	project, env, _ := splitID(body.Target)
	var isDB bool
	if project == "" || !id.sees(project) {
		httpErr(w, 404, fmt.Errorf("no app or database %q", body.Target))
		return
	}
	if _, err := s.store.Get(body.Target); errors.Is(err, store.ErrNotFound) {
		if _, err := s.store.GetDB(body.Target); errors.Is(err, store.ErrNotFound) {
			httpErr(w, 404, fmt.Errorf("no app or database %q", body.Target))
			return
		} else if err != nil {
			httpErr(w, 500, err)
			return
		}
		isDB = true
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	p, err := s.store.GetProject(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	pol := p.Terminal
	body.Reason = strings.TrimSpace(body.Reason)
	need := auth.Deployer
	if isDB {
		need = auth.Admin // a database's terminal and files are its admins'
	}
	switch {
	case pol == nil || !pol.RequireApproval || p.ProtectionOf(env) == nil:
		err = fmt.Errorf("sessions in %s need no approval (environment %s is not protected, or project %s does not require it)", body.Target, env, project)
	case body.Minutes < app.SessionMinMinutes || body.Minutes > pol.GrantMinutes():
		err = fmt.Errorf("minutes: %d-%d", app.SessionMinMinutes, pol.GrantMinutes())
	case body.Reason == "":
		err = errors.New("reason: why, in up to 500 characters")
	case body.BreakGlass && (p.Access == nil || !p.Access.BreakGlass):
		err = fmt.Errorf("project %s does not allow break glass (its access policy)", project)
	case !id.roleIn(project).Allows(need):
		err = fmt.Errorf("sessions in %s need the role %s in %s", body.Target, need, project)
	}
	if err == nil {
		err = app.CheckReason(body.Reason)
	}
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	now := time.Now().UTC()
	req := &store.AccessRequest{ID: newAccessID(), Kind: store.AccessSession, User: id.Name, Project: project, Environment: env,
		Target: body.Target, Minutes: body.Minutes, Reason: body.Reason, Status: store.AccessPending, Created: now}
	if body.BreakGlass {
		req.BreakGlass, req.Status, req.DecidedBy, req.Decided, req.Until = true, store.AccessApproved, id.Name, now, now.Add(req.Duration())
	}
	s.storeAccess(w, id, req, func(o *store.AccessRequest) bool {
		return o.Session() && o.Target == body.Target && (o.Open(now) || o.Active(now))
	})
}

// sessionAccess: GET /api/{apps,dbs}/{name}/session-access: what a
// session there needs (reason, approval) and the caller's grant or open
// request, so the UI and CLI ask before they connect.
func (s *Server) sessionAccess(w http.ResponseWriter, r *http.Request) {
	project, env, _, err := s.sessionScope(r)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	pol, protected, err := s.terminalPolicy(project, env)
	if err != nil {
		httpErr(w, 503, err)
		return
	}
	id := who(r)
	out := map[string]any{"require_reason": pol != nil && pol.RequireReason, "require_recording": pol != nil && pol.RequireRecording,
		"require_approval": pol != nil && pol.RequireApproval && protected && id.Via != "root", "protected": protected,
		"environment": env, "max_minutes": pol.GrantMinutes(), "min_minutes": app.SessionMinMinutes}
	grant, open := s.sessionGrant(id.Name, r.PathValue("name"))
	if grant != nil {
		out["grant"] = map[string]any{"id": grant.ID, "until": grant.Until, "reason": grant.Reason, "decided_by": grant.DecidedBy}
	}
	if open != nil {
		out["request"] = map[string]any{"id": open.ID, "created": open.Created, "minutes": open.Minutes, "reason": open.Reason}
	}
	if p, err := s.store.GetProject(project); err == nil && p.Access != nil && p.Access.BreakGlass {
		out["break_glass"] = true
	}
	// A lockdown (lockdown.go): admins say why, everyone else is refused.
	if l := s.lockdown(); lockdownCovers(l, project, project != "") {
		out["lockdown"] = true
		if id.clusterAdmin() {
			out["require_reason"] = true
		} else {
			out["lockdown_refused"] = true
		}
	}
	writeJSON(w, out)
}
