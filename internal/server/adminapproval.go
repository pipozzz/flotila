package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/seal"
	"github.com/pipozzz/flotila/internal/store"
)

// The two-person rule for dangerous admin actions (#754): an opt-in
// cluster setting (flotila/admin-approval, GET/PUT /api/admin-approval)
// under which the routes of adminApprovalRoutes, for the actions it names,
// do not run at once: need() stores the request (its body sealed to the
// cluster's key, internal/seal) in flotila/admin-approvals/<id> and answers
// 202. Another cluster admin approves it (POST
// /api/admin-approvals/{id}/approve): the request is replayed through the
// API's own routes as that admin, so roles, scopes and the handler's own
// checks apply as if the approver had sent it. Who asked never approves;
// they may withdraw it. Pending requests expire after adminApprovalTTL.
//
// The admin accounts are always covered while the rule is on (making,
// raising, changing or removing an admin, another admin's tokens and
// second factors, admin invites, the rule itself), so it cannot be undone
// by one admin through a second account. Turning it on needs two enabled
// admins; with fewer (one removed meanwhile) it is suspended rather than
// locking the cluster. The root token is break glass: it is never held, and
// each use on a covered route is an admin_approval_bypassed event.

const (
	adminApprovalTTL     = 24 * time.Hour
	adminApprovalKeep    = 30 * 24 * time.Hour // decided ones are listed this long
	adminApprovalMaxBody = 24 << 10            // sealed, in a variable of 64 KiB
	adminApprovalSealKey = "ADMIN_APPROVAL"    // the sealed payload's key name
	adminActionAdmins    = "admins"
)

type adminAction struct {
	Name   string `json:"name"`
	Title  string `json:"title"`
	Always bool   `json:"always,omitempty"` // covered whenever the rule is on
}

// adminActions: what the setting may cover, in the order the UI lists it.
var adminActions = []adminAction{
	{adminActionAdmins, "Admin accounts: make, raise, change or remove an admin, another admin's tokens and second factors, admin invites, this setting", true},
	{"users", "Delete user accounts", false},
	{"projects", "Delete projects and environments", false},
	{"purge", "Purge apps and databases (no trash, their data, emptying the trash)", false},
	{"security_policies", "Change the two-factor, session and password policies", false},
	{"hardening", "Change hardening (root token mode, admin allowlist, outbound requests)", false},
	{"backups", "Change the backup repository and rotate its keys", false},
}

func adminActionNames() []string {
	out := make([]string, len(adminActions))
	for i, a := range adminActions {
		out[i] = a.Name
	}
	return out
}

// adminClassifier decides whether a request is one the rule covers: its
// action ("" = not covered) and a line for the approvers.
type adminClassifier func(s *Server, r *http.Request, body []byte) (action, summary string)

func fixedAction(action string, summary func(r *http.Request) string) adminClassifier {
	return func(_ *Server, r *http.Request, _ []byte) (string, string) { return action, summary(r) }
}

// adminApprovalRoutes: the covered routes (ServeMux patterns, as in
// routeScopes). TestAdminApprovalRoutes checks each is a route behind need().
var adminApprovalRoutes = map[string]adminClassifier{
	"DELETE /api/projects/{project}": fixedAction("projects", func(r *http.Request) string {
		return "delete project " + r.PathValue("project") + dataNote(r)
	}),
	"DELETE /api/projects/{project}/environments/{env}": fixedAction("projects", func(r *http.Request) string {
		return "delete environment " + r.PathValue("env") + " of " + r.PathValue("project") + dataNote(r)
	}),
	"DELETE /api/apps/{name}": func(s *Server, r *http.Request, _ []byte) (string, string) {
		project := ""
		if a, err := s.store.Get(r.PathValue("name")); err == nil {
			project = a.Project
		}
		return purgeClass(s, r, "app", project)
	},
	"DELETE /api/addons/{name}": func(s *Server, r *http.Request, _ []byte) (string, string) {
		project := ""
		if d, err := s.store.GetDB(r.PathValue("name")); err == nil {
			project = d.Project
		}
		return purgeClass(s, r, "add-on", project)
	},
	"DELETE /api/projects/{project}/trash/{id}": fixedAction("purge", func(r *http.Request) string {
		return "purge " + idPath(r.PathValue("id")) + " from the trash of " + r.PathValue("project") + dataNote(r)
	}),
	"DELETE /api/addons/{name}/databases/{database}": fixedAction("purge", func(r *http.Request) string {
		return "delete the database " + r.PathValue("database") + " of " + idPath(r.PathValue("name"))
	}),
	"PUT /api/two-factor/policy":  fixedAction("security_policies", func(*http.Request) string { return "change the two-factor policy" }),
	"PUT /api/sessions/policy":    fixedAction("security_policies", func(*http.Request) string { return "change the session policy" }),
	"PUT /api/password-policy":    fixedAction("security_policies", func(*http.Request) string { return "change the password policy" }),
	"PUT /api/hardening":          fixedAction("hardening", func(*http.Request) string { return "change hardening" }),
	"PUT /api/backups/repository": fixedAction("backups", func(*http.Request) string { return "change the backup repository" }),
	"POST /api/backups/repositories/{repo}/rotate-key": fixedAction("backups", func(r *http.Request) string {
		return "rotate the key of the " + r.PathValue("repo") + " backup repository"
	}),
	"DELETE /api/users/{name}": func(s *Server, r *http.Request, _ []byte) (string, string) {
		name := r.PathValue("name")
		if s.isAdminUser(name) {
			return adminActionAdmins, "delete admin " + name
		}
		return "users", "delete user " + name
	},
	"PUT /api/users/{name}":             classifyPutUser,
	"POST /api/users/{name}/tokens":     otherAdmin("create an API token for admin "),
	"DELETE /api/users/{name}/totp":     otherAdmin("reset the two-factor code of admin "),
	"DELETE /api/users/{name}/passkeys": otherAdmin("remove the passkeys of admin "),
	"POST /api/invites":                 classifyInvite,
	"PUT /api/admin-approval":           fixedAction(adminActionAdmins, func(*http.Request) string { return "change the two-person rule" }),
}

func dataNote(r *http.Request) string {
	if r.URL.Query().Get("purge_data") == "true" {
		return " and delete its data"
	}
	return ""
}

func idPath(id string) string { return strings.ReplaceAll(id, app.Sep, "/") }

// purgeClass: deleting an app or a database is a purge when it skips the
// trash (?purge=true, or a project without one) or deletes the data. Only
// for who may purge (the project's admin): others get the handler's
// refusal.
func purgeClass(s *Server, r *http.Request, kind, project string) (string, string) {
	if !who(r).Role.Allows(auth.Admin) {
		return "", ""
	}
	if !purgeRequest(r) && (project == "" || s.trashDays(project) > 0) {
		return "", ""
	}
	return "purge", "purge " + kind + " " + idPath(r.PathValue("name")) + dataNote(r)
}

func (s *Server) isAdminUser(name string) bool {
	u, err := s.store.GetUser(name)
	return err == nil && u.Role == auth.Admin
}

// otherAdmin: a request about another user's account that is an admin.
func otherAdmin(what string) adminClassifier {
	return func(s *Server, r *http.Request, _ []byte) (string, string) {
		name := r.PathValue("name")
		if name == who(r).Name || !s.isAdminUser(name) {
			return "", ""
		}
		return adminActionAdmins, what + name
	}
}

// classifyPutUser: making an admin (new or raised), and changing an
// admin's role, password, single sign-on links or disabling them.
func classifyPutUser(s *Server, r *http.Request, body []byte) (string, string) {
	name := r.PathValue("name")
	var b struct {
		Role     auth.Role          `json:"role"`
		Password *string            `json:"password"`
		SSO      map[string]*string `json:"sso"`
		Disabled *bool              `json:"disabled"`
	}
	if json.Unmarshal(body, &b) != nil {
		return "", "" // the handler answers a bad body
	}
	u, err := s.store.GetUser(name)
	if err != nil {
		if b.Role == auth.Admin {
			return adminActionAdmins, "create admin " + name
		}
		return "", ""
	}
	if u.Role != auth.Admin {
		if b.Role == auth.Admin {
			return adminActionAdmins, "make " + name + " an admin"
		}
		return "", ""
	}
	var what []string
	if b.Role != "" && b.Role != auth.Admin {
		what = append(what, "role "+string(b.Role))
	}
	if b.Password != nil {
		what = append(what, "password")
	}
	if len(b.SSO) > 0 {
		what = append(what, "single sign-on")
	}
	if b.Disabled != nil && *b.Disabled != u.Disabled {
		what = append(what, map[bool]string{true: "disable", false: "enable"}[*b.Disabled])
	}
	if len(what) == 0 {
		return "", ""
	}
	return adminActionAdmins, "change admin " + name + ": " + strings.Join(what, ", ")
}

func classifyInvite(_ *Server, _ *http.Request, body []byte) (string, string) {
	var b struct {
		Role auth.Role `json:"role"`
	}
	if json.Unmarshal(body, &b) == nil && b.Role == auth.Admin {
		return adminActionAdmins, "invite an admin"
	}
	return "", ""
}

// covers: the setting holds requests of this action.
func adminCovers(st *store.AdminApprovalSettings, action string) bool {
	return st.Enabled && (action == adminActionAdmins || slices.Contains(st.Actions, action))
}

// adminApprovedKey marks a replayed (approved) request; its value is the
// approval.
type adminApprovedKey struct{}

// adminGate runs inside need() before a write's handler: true lets it run,
// false means it answered (held: 202, or an error).
func (s *Server) adminGate(w http.ResponseWriter, r *http.Request) bool {
	cls, ok := adminApprovalRoutes[r.Pattern]
	if !ok || readOnlyAllowed(r) || s.store == nil {
		return true
	}
	if a, ok := r.Context().Value(adminApprovedKey{}).(*store.AdminApproval); ok {
		addAuditNote(r, fmt.Sprintf("two-person rule: %s asked by %s, approved by %s", a.ID, a.RequestedBy, a.DecidedBy))
		return true
	}
	st, _, err := s.store.AdminApprovalSettings()
	if err != nil {
		httpErr(w, http.StatusServiceUnavailable, fmt.Errorf("the two-person rule's setting could not be read: %w", err))
		return false
	}
	if !st.Enabled {
		return true
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		httpErr(w, 400, err)
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	action, summary := cls(s, r, body)
	if action == "" || !adminCovers(st, action) {
		return true
	}
	id := who(r)
	if id.Via == "root" {
		addAuditNote(r, "two-person rule bypassed with the root token")
		s.adminApprovalEvent("admin_approval_bypassed", "", "root",
			fmt.Sprintf("the root token did without a second admin: %s (%s %s)%s", summary, r.Method, r.URL.Path, reasonNote(id.breakGlass)))
		return true
	}
	if n, err := s.enabledAdmins(); err == nil && n < 2 {
		addAuditNote(r, "two-person rule suspended: fewer than two enabled admins")
		return true
	}
	if len(body) > adminApprovalMaxBody {
		httpErr(w, http.StatusRequestEntityTooLarge, errors.New("the request is too large to wait for a second admin; a smaller one, or break glass with the root token"))
		return false
	}
	a, err := s.holdAdmin(r, action, summary, body)
	if err != nil {
		httpErr(w, 500, err)
		return false
	}
	addAuditNote(r, "held for a second admin: "+a.ID)
	writeJSONCode(w, http.StatusAccepted, map[string]any{"admin_approval": viewAdminApproval(a), "status": "pending admin approval",
		"message": fmt.Sprintf("the two-person rule is on: %s waits for another admin to approve it (%s)", summary, a.ID)})
	return false
}

func reasonNote(r string) string {
	if r == "" {
		return ""
	}
	return ", break glass: " + r
}

func newAdminApprovalID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return "aa-" + hex.EncodeToString(b)
}

// holdAdmin stores a request as a pending admin approval, the body sealed.
func (s *Server) holdAdmin(r *http.Request, action, summary string, body []byte) (*store.AdminApproval, error) {
	id := who(r)
	now := time.Now().UTC()
	a := &store.AdminApproval{ID: newAdminApprovalID(), Action: action, Route: r.Pattern, Summary: summary,
		Method: r.Method, Path: r.URL.RequestURI(), RequestedBy: id.Name, Via: id.Via,
		Requested: now, Expires: now.Add(adminApprovalTTL), Status: store.ApprovalPending}
	if len(body) > 0 {
		keys, err := s.store.EnsureSealKey()
		if err != nil {
			return nil, err
		}
		if len(keys) == 0 {
			return nil, errors.New("no seal key")
		}
		if a.Body, err = seal.Seal(keys[0].Public, adminApprovalSealKey, a.ID, string(body)); err != nil {
			return nil, err
		}
	}
	if err := s.store.PutAdminApproval(a); err != nil {
		return nil, err
	}
	s.adminApprovalEvent("admin_approval_requested", a.ID, id.Name,
		fmt.Sprintf("%s asks another admin to approve: %s (%s)", id.Name, summary, a.ID))
	return a, nil
}

// openAdminBody opens a held request's body.
func (s *Server) openAdminBody(a *store.AdminApproval) (string, error) {
	if a.Body == "" {
		return "", nil
	}
	keys, err := s.store.SealKeys()
	if err != nil {
		return "", err
	}
	p, _, err := seal.Open(keys, a.Body)
	if err != nil {
		return "", err
	}
	if p.Key != adminApprovalSealKey || p.Project != a.ID {
		return "", errors.New("the stored request belongs to another approval")
	}
	return p.Value, nil
}

// adminApprovalEvent records an event of the rule (cluster-wide: admins
// hear it) and sends it to the channels that subscribe.
func (s *Server) adminApprovalEvent(kind, id, user, detail string) {
	now := time.Now().UTC()
	s.emit(store.Event{Time: now, Type: kind, Name: id, User: user, Detail: detail})
	e := event{Key: "admin-approval/" + id + "/" + kind + "/" + now.Format(time.RFC3339Nano), Event: kind, Name: id, Detail: detail, Time: now, subject: user}
	go func() {
		chans, err := s.store.ListChannels()
		if err != nil {
			slog.Warn("admin approval event: channels", "err", err)
			return
		}
		s.dispatch(chans, e)
	}()
}

// ---------- API ----------

type adminApprovalView struct {
	store.AdminApproval
	Body string `json:"body,omitempty"` // never shown: may carry secrets
}

func viewAdminApproval(a *store.AdminApproval) adminApprovalView {
	return adminApprovalView{AdminApproval: *a}
}

// clusterAdmin: an admin of the whole cluster acting with their full role
// (not a token capped below it or limited to projects).
func clusterAdmin(id identity) bool {
	return id.baseAll && id.base == auth.Admin && !id.tokenCapped && !id.tokenLimited
}

// mayApproveAdmin: another cluster admin than who asked (the root token
// too, as break glass).
func mayApproveAdmin(id identity, a *store.AdminApproval) error {
	if id.Name == a.RequestedBy && id.Via != "root" {
		return errors.New("you asked for this: another admin approves it")
	}
	if !clusterAdmin(id) {
		return errors.New("only cluster admins approve requests under the two-person rule")
	}
	return nil
}

// expireAdmin marks a pending request past its time as expired.
func (s *Server) expireAdmin(a *store.AdminApproval, index uint64, now time.Time) {
	if a.Status != store.ApprovalPending || now.Before(a.Expires) {
		return
	}
	a.Status, a.Decided, a.Body = store.ApprovalExpired, a.Expires, ""
	if s.writable() == nil {
		if s.store.UpdateAdminApproval(a, index) == nil {
			s.adminApprovalEvent("admin_approval_decided", a.ID, a.RequestedBy,
				fmt.Sprintf("%s: expired, no admin approved it in %s (asked by %s, %s)", a.Summary, adminApprovalTTL, a.RequestedBy, a.ID))
		}
	}
}

// GET /api/admin-approvals[?status=]: cluster admins see every request,
// others their own; decided ones for 30 days.
func (s *Server) listAdminApprovals(w http.ResponseWriter, r *http.Request) {
	all, err := s.store.ListAdminApprovals()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	id, now, status := who(r), time.Now().UTC(), r.URL.Query().Get("status")
	out := []adminApprovalView{}
	for _, a := range all {
		if a.Status == store.ApprovalPending && !now.Before(a.Expires) {
			if cur, idx, err := s.store.GetAdminApproval(a.ID); err == nil {
				s.expireAdmin(cur, idx, now)
				a = cur
			}
		}
		if a.Status != store.ApprovalPending && now.Sub(a.Decided) > adminApprovalKeep {
			if s.writable() == nil {
				s.store.DeleteAdminApproval(a.ID)
			}
			continue
		}
		if !clusterAdmin(id) && a.RequestedBy != id.Name || status != "" && a.Status != status {
			continue
		}
		out = append(out, viewAdminApproval(a))
	}
	writeJSON(w, out)
}

func (s *Server) loadAdminApproval(w http.ResponseWriter, r *http.Request) (*store.AdminApproval, uint64, bool) {
	a, idx, err := s.store.GetAdminApproval(r.PathValue("id"))
	id := who(r)
	if errors.Is(err, store.ErrNotFound) || err == nil && !clusterAdmin(id) && a.RequestedBy != id.Name {
		httpErr(w, 404, errors.New("no such request"))
		return nil, 0, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, 0, false
	}
	s.expireAdmin(a, idx, time.Now().UTC())
	if a.Status == store.ApprovalExpired {
		a, idx, _ = s.store.GetAdminApproval(a.ID)
	}
	return a, idx, true
}

func (s *Server) getAdminApproval(w http.ResponseWriter, r *http.Request) {
	if a, _, ok := s.loadAdminApproval(w, r); ok {
		writeJSON(w, viewAdminApproval(a))
	}
}

// POST /api/admin-approvals/{id}/approve {"comment"}: another cluster
// admin approves; the request runs now, through the API, as them.
func (s *Server) approveAdminApproval(w http.ResponseWriter, r *http.Request) {
	d, err := readDecision(r)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	a, idx, ok := s.loadAdminApproval(w, r)
	if !ok {
		return
	}
	if a.Status != store.ApprovalPending {
		httpErr(w, 409, fmt.Errorf("the request is %s", a.Status))
		return
	}
	id := who(r)
	if err := mayApproveAdmin(id, a); err != nil {
		httpErr(w, 403, err)
		return
	}
	if s.mux == nil {
		httpErr(w, 500, errors.New("no routes to replay the request through"))
		return
	}
	body, err := s.openAdminBody(a)
	if err != nil {
		httpErr(w, 500, fmt.Errorf("the stored request does not open: %w", err))
		return
	}
	// Taken first (check-and-set), so two admins cannot both run it.
	a.Status, a.DecidedBy, a.Decided, a.Comment, a.Body = store.ApprovalApproved, id.Name, time.Now().UTC(), d.Comment, ""
	if err := s.store.UpdateAdminApproval(a, idx); errors.Is(err, store.ErrChanged) {
		httpErr(w, 409, errors.New("someone decided meanwhile"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	code, msg := s.replayAdmin(r, a, body)
	a.Code = code
	if code >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		a.Status, a.Error = store.ApprovalFailed, msg
		if json.Unmarshal([]byte(msg), &e) == nil && e.Error != "" {
			a.Error = e.Error
		}
		if len(a.Error) > 500 {
			a.Error = a.Error[:500]
		}
	}
	if cur, ci, err := s.store.GetAdminApproval(a.ID); err == nil {
		cur.Status, cur.Code, cur.Error = a.Status, a.Code, a.Error
		s.store.UpdateAdminApproval(cur, ci)
	}
	addAuditNote(r, fmt.Sprintf("%s: %s, asked by %s, answered %d", a.ID, a.Summary, a.RequestedBy, code))
	s.adminApprovalEvent("admin_approval_decided", a.ID, a.RequestedBy,
		fmt.Sprintf("%s: %s by %s (asked by %s, %s)%s", a.Summary, a.Status, id.Name, a.RequestedBy, a.ID, errNote(a.Error)))
	if code >= 300 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
	}
	writeJSON(w, map[string]any{"admin_approval": viewAdminApproval(a), "result": json.RawMessage(msgJSON(msg))})
}

// replayAdmin sends the stored request through the API's routes as the
// approver (need() checks their role and scopes again; the gate lets it
// pass) from the approver's address.
func (s *Server) replayAdmin(r *http.Request, a *store.AdminApproval, body string) (int, string) {
	rid := who(r)
	rid.Via += "+admin-approval"
	ctx := context.WithValue(context.WithoutCancel(r.Context()), hookIDKey{}, rid)
	ctx = context.WithValue(withInternal(ctx), adminApprovedKey{}, a)
	req := httptest.NewRequestWithContext(ctx, a.Method, a.Path, strings.NewReader(body))
	req.RemoteAddr = r.RemoteAddr
	for _, h := range []string{"X-Forwarded-For", "User-Agent"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// POST /api/admin-approvals/{id}/reject {"comment"}: another cluster admin
// refuses it, or who asked withdraws it.
func (s *Server) rejectAdminApproval(w http.ResponseWriter, r *http.Request) {
	d, err := readDecision(r)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	a, idx, ok := s.loadAdminApproval(w, r)
	if !ok {
		return
	}
	if a.Status != store.ApprovalPending {
		httpErr(w, 409, fmt.Errorf("the request is %s", a.Status))
		return
	}
	id := who(r)
	if id.Name != a.RequestedBy {
		if err := mayApproveAdmin(id, a); err != nil {
			httpErr(w, 403, err)
			return
		}
	}
	a.Status, a.DecidedBy, a.Decided, a.Comment, a.Body = store.ApprovalRejected, id.Name, time.Now().UTC(), d.Comment, ""
	if id.Name == a.RequestedBy && a.Comment == "" {
		a.Comment = "withdrawn"
	}
	if err := s.store.UpdateAdminApproval(a, idx); errors.Is(err, store.ErrChanged) {
		httpErr(w, 409, errors.New("someone decided meanwhile"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	s.adminApprovalEvent("admin_approval_decided", a.ID, a.RequestedBy,
		fmt.Sprintf("%s: rejected by %s (asked by %s, %s)%s", a.Summary, id.Name, a.RequestedBy, a.ID, errNote(a.Comment)))
	writeJSON(w, viewAdminApproval(a))
}

// ---------- the setting ----------

type adminApprovalSettingsView struct {
	store.AdminApprovalSettings
	Available []adminAction `json:"available"`
	// Admins: enabled admin users; Suspended: on, but fewer than two.
	Admins    int  `json:"admins"`
	Suspended bool `json:"suspended,omitempty"`
	Pending   int  `json:"pending"`
}

func (s *Server) adminApprovalView(st *store.AdminApprovalSettings) (adminApprovalSettingsView, error) {
	n, err := s.enabledAdmins()
	if err != nil {
		return adminApprovalSettingsView{}, err
	}
	v := adminApprovalSettingsView{AdminApprovalSettings: *st, Available: adminActions, Admins: n, Suspended: st.Enabled && n < 2}
	if all, err := s.store.ListAdminApprovals(); err == nil {
		now := time.Now()
		for _, a := range all {
			if a.Status == store.ApprovalPending && now.Before(a.Expires) {
				v.Pending++
			}
		}
	}
	return v, nil
}

// GET /api/admin-approval: the setting, what it may cover, the admins.
func (s *Server) getAdminApprovalSettings(w http.ResponseWriter, r *http.Request) {
	st, _, err := s.store.AdminApprovalSettings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	v, err := s.adminApprovalView(st)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// normalizeAdminActions checks the actions: known names, each once, in
// adminActions order; the always covered ones are left out.
func normalizeAdminActions(in []string) ([]string, error) {
	out := []string{}
	for _, a := range in {
		a = strings.TrimSpace(a)
		i := slices.IndexFunc(adminActions, func(x adminAction) bool { return x.Name == a })
		if i < 0 {
			return nil, fmt.Errorf("actions: %q is not one of %s", a, strings.Join(adminActionNames(), ", "))
		}
		if !adminActions[i].Always && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		return slices.Index(adminActionNames(), a) - slices.Index(adminActionNames(), b)
	})
	return out, nil
}

// PUT /api/admin-approval {"enabled","actions"}: while the rule is on, this
// change itself waits for another admin (adminGate). Turning it on needs
// two enabled admins.
func (s *Server) putAdminApprovalSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled *bool     `json:"enabled"`
		Actions *[]string `json:"actions"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	st, idx, err := s.store.AdminApprovalSettings()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	was := st.Enabled
	if body.Enabled != nil {
		st.Enabled = *body.Enabled
	}
	if body.Actions != nil {
		if st.Actions, err = normalizeAdminActions(*body.Actions); err != nil {
			httpErr(w, 422, err)
			return
		}
	} else if st.Enabled && !was && len(st.Actions) == 0 {
		st.Actions, _ = normalizeAdminActions(adminActionNames()) // turned on without a list: everything
	}
	if st.Enabled && !was {
		n, err := s.enabledAdmins()
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		if n < 2 {
			httpErr(w, 422, fmt.Errorf("the two-person rule needs at least two enabled admins (there are %d): add another admin first", n))
			return
		}
	}
	st.UpdatedBy, st.Updated = who(r).Name, time.Now().UTC()
	if err := s.store.PutAdminApprovalSettings(st, idx); errors.Is(err, store.ErrChanged) {
		httpErr(w, 409, errors.New("the setting changed meanwhile: reload and try again"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	switch {
	case st.Enabled && !was:
		addAuditNote(r, "two-person rule on: "+strings.Join(st.Actions, ", "))
	case !st.Enabled && was:
		addAuditNote(r, "two-person rule off")
	default:
		addAuditNote(r, "two-person rule actions: "+strings.Join(st.Actions, ", "))
	}
	v, err := s.adminApprovalView(st)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, v)
}

// adminApprovalsWaiting: pending requests the identity may approve (the
// in-app inbox).
func (s *Server) adminApprovalsWaiting(id identity, now time.Time) []*store.AdminApproval {
	if !clusterAdmin(id) {
		return nil
	}
	all, err := s.store.ListAdminApprovals()
	if err != nil {
		return nil
	}
	var out []*store.AdminApproval
	for _, a := range all {
		if a.Status == store.ApprovalPending && now.Before(a.Expires) && mayApproveAdmin(id, a) == nil {
			out = append(out, a)
		}
	}
	return out
}
