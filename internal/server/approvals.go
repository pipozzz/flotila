package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Protected environments (app.Project.Protected). A change a deployer
// asks for there (app and database writes, rollouts, release retries,
// deploying a build, env groups, flotila apply) is stored as an approval
// instead of being applied; an admin of the project, or a member of the
// environment's approvers team, approves it (the request is replayed
// through the same handler, as it was) or rejects it. Admins deploy
// directly. Pending approvals expire after approvalTTL.

const (
	approvalTTL     = 7 * 24 * time.Hour
	approvalKeep    = 30 * 24 * time.Hour // decided ones are listed this long
	approvalMaxBody = 48 << 10            // a variable holds 64 KiB
)

// approvedKey marks a replayed (approved) request: the gate lets it pass.
type approvedKey struct{}

// gateOps: the handlers behind gated routes, for the replay.
func (s *Server) gateOps() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"app.put": s.putApp, "app.patch": s.patchApp, "app.delete": s.deleteApp,
		"db.put":  s.putDB,
		"rollout": s.createRollout, "release": s.retryRelease, "build.deploy": s.deployBuild,
		"group.put": s.putEnvGroup, "group.patch": s.patchEnvGroup, "group.delete": s.deleteEnvGroup,
	}
}

// gate wraps a deployer route of a protected environment (inside need()).
func (s *Server) gate(op string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(approvedKey{}) != nil {
			h(w, r)
			return
		}
		if op == "upload" { // a source archive: not read here, the app exists
			project, env, pe, _ := s.protection(who(r), op, r, nil)
			if !s.lockdownGate(w, r, who(r), project, project != "") || !s.archiveGate(w, r, who(r), project, project != "") {
				return
			}
			if pe != nil {
				httpErr(w, 403, fmt.Errorf("environment %s of %s is protected: uploads are deployed by its admins", env, project))
				return
			}
			if !s.checkFreeze(w, r, op, nil, project, env, false) {
				return
			}
			h(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			httpErr(w, 400, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if isDryRun(r) {
			s.dryRunGate(w, r, op, body, h) // reports approvals and freezes, holds nothing
			return
		}
		project, env, pe, err := s.protection(who(r), op, r, body)
		if err != nil {
			httpErr(w, 403, err)
			return
		}
		// The project a change lands in, which need() may not have known
		// (apply, templates, clones name it in the body; lockdown.go).
		if !s.lockdownGate(w, r, who(r), project, project != "") || !s.archiveGate(w, r, who(r), project, project != "") {
			return
		}
		if !s.checkFreeze(w, r, op, body, project, env, pe != nil) {
			return
		}
		if pe == nil {
			h(w, r)
			return
		}
		pv := map[string]string{}
		for _, k := range []string{"name", "id", "project", "group"} {
			if v := r.PathValue(k); v != "" {
				pv[k] = v
			}
		}
		a, err := s.hold(r, op, project, env, r.Method, r.URL.RequestURI(), pv, body)
		if err != nil {
			httpErr(w, approvalErrCode(err), err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		writeJSON(w, map[string]any{"approval": s.viewOf(a), "status": "pending approval",
			"message": fmt.Sprintf("environment %s is protected: the change waits for an approval (%s)", env, a.ID)})
	}
}

// gated is gate for an in-process call (flotila apply): a held change
// sets *held.
func (s *Server) gated(op string, h http.HandlerFunc, held **store.Approval) http.HandlerFunc {
	g := s.gate(op, h)
	return func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		g(rec, r)
		if rec.Code == http.StatusAccepted {
			var b struct {
				Approval *store.Approval `json:"approval"`
			}
			if json.Unmarshal(rec.Body.Bytes(), &b) == nil && b.Approval != nil && b.Approval.Status == store.ApprovalPending {
				*held = b.Approval
			}
		}
		w.WriteHeader(rec.Code)
		w.Write(rec.Body.Bytes())
	}
}

func approvalErrCode(err error) int {
	if errors.Is(err, errTooBig) {
		return http.StatusRequestEntityTooLarge
	}
	return 500
}

var errTooBig = errors.New("the change is too large to wait for an approval; ask an admin to apply it")

// protection finds the project and environment a gated request is about
// and, when the identity has to ask, the environment's protection.
func (s *Server) protection(id identity, op string, r *http.Request, body []byte) (project, env string, pe *app.ProtectedEnv, err error) {
	switch {
	case strings.HasPrefix(op, "app.") || op == "release" || op == "build.deploy" || op == "upload":
		project, env = s.appWhere(r.PathValue("name"), body)
	case op == "db.put":
		name := r.PathValue("name")
		if d, err := s.store.GetDB(name); err == nil {
			project, env = d.Project, d.Environment
		} else {
			project, env = whereFromBody(name, body)
		}
	case strings.HasPrefix(op, "group."):
		project, env = r.PathValue("project"), r.URL.Query().Get("environment")
	case op == "rollout":
		return s.rolloutProtection(id, body)
	}
	if project == "" {
		return "", "", nil, nil
	}
	p, err := s.store.GetProject(project)
	if err != nil || len(p.Protected) == 0 || id.roleIn(project).Allows(auth.Admin) {
		return project, env, nil, nil
	}
	if env == "" && strings.HasPrefix(op, "group.") {
		// A project-wide env group reaches every environment.
		return project, p.Protected[0].Environment, &p.Protected[0], nil
	}
	return project, env, p.ProtectionOf(env), nil
}

func (s *Server) appWhere(name string, body []byte) (string, string) {
	if a, err := s.store.Get(name); err == nil {
		return a.Project, a.Environment
	}
	return whereFromBody(name, body)
}

// whereFromBody: a new app or database, by its ID or the body's fields.
func whereFromBody(name string, body []byte) (string, string) {
	if p, e, _ := splitID(name); e != "" {
		return p, e
	}
	var b struct {
		Project     string `json:"project"`
		Environment string `json:"environment"`
	}
	json.Unmarshal(body, &b)
	return b.Project, b.Environment
}

// rolloutProtection: a rollout waits when one of its targets is in a
// protected environment of a project where the identity is not admin.
func (s *Server) rolloutProtection(id identity, body []byte) (string, string, *app.ProtectedEnv, error) {
	var b rolloutBody
	if err := json.Unmarshal(body, &b); err != nil || b.DryRun {
		return "", "", nil, nil // the handler answers bad bodies; dry runs change nothing
	}
	b.DryRun = true
	_, preview, _, err := s.newRollout(id, b)
	if err != nil {
		return "", "", nil, nil
	}
	type hit struct {
		project, env string
		pe           *app.ProtectedEnv
	}
	var hits []hit
	for _, t := range preview {
		a, err := s.store.Get(t.ID)
		if err != nil || id.roleIn(a.Project).Allows(auth.Admin) {
			continue
		}
		p, err := s.store.GetProject(a.Project)
		if err != nil {
			continue
		}
		if pe := p.ProtectionOf(a.Environment); pe != nil && !slices.ContainsFunc(hits, func(h hit) bool { return h.project == a.Project && h.env == a.Environment }) {
			hits = append(hits, hit{a.Project, a.Environment, pe})
		}
	}
	switch len(hits) {
	case 0:
		return "", "", nil, nil
	case 1:
		return hits[0].project, hits[0].env, hits[0].pe, nil
	}
	return "", "", nil, errors.New("the rollout reaches more than one protected environment: narrow its labels to one, or ask an admin")
}

// hold stores a change as a pending approval. The same change asked for
// again by the same user, with the target unchanged, is the one that waits
// already.
func (s *Server) hold(r *http.Request, op, project, env, method, path string, pv map[string]string, body []byte) (*store.Approval, error) {
	if len(body) > approvalMaxBody {
		return nil, errTooBig
	}
	id := who(r)
	a := &store.Approval{ID: newApprovalID(), Project: project, Environment: env, Kind: approvalKind(op), Action: actionOf(op, method),
		Method: method, Path: path, PathValues: pv, Body: string(body), RequestedBy: id.Name, Via: id.Via,
		Requested: time.Now().UTC(), Status: store.ApprovalPending}
	a.Target = cmpOr(pv["name"], pv["group"])
	a.Summary, a.Fields = s.describe(op, a, body)
	if a.Action == "create" && a.Kind == "app" {
		if _, err := s.store.Get(a.Target); err == nil {
			a.Action = "update"
		}
	}
	a.Base = s.fingerprint(a)
	if all, err := s.store.ListApprovals(); err == nil {
		for _, b := range all {
			if sameRequest(a, b) {
				return b, nil
			}
		}
	}
	if err := s.store.PutApproval(a); err != nil {
		return nil, err
	}
	return a, nil
}

// sameRequest: b waits for the very change a asks for.
func sameRequest(a, b *store.Approval) bool {
	return b.Status == store.ApprovalPending && b.RequestedBy == a.RequestedBy && b.Project == a.Project && b.Environment == a.Environment &&
		b.Method == a.Method && b.Path == a.Path && b.Body == a.Body && b.Base == a.Base
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func newApprovalID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return "ap-" + hex.EncodeToString(b)
}

func approvalKind(op string) string {
	switch {
	case strings.HasPrefix(op, "app."):
		return "app"
	case op == "db.put":
		return "addon"
	case strings.HasPrefix(op, "group."):
		return "env_group"
	case op == "build.deploy":
		return "build"
	}
	return op // rollout, release
}

func actionOf(op, method string) string {
	switch {
	case method == http.MethodDelete:
		return "delete"
	case op == "rollout":
		return "rollout"
	case op == "release":
		return "release"
	case op == "build.deploy":
		return "deploy"
	case method == http.MethodPatch:
		return "update"
	}
	return "create" // PUT: hold() turns it into update for an existing app
}

// describe: a line and the fields a change touches (names only: env
// values are secrets).
func (s *Server) describe(op string, a *store.Approval, body []byte) (string, []string) {
	var m map[string]any
	json.Unmarshal(body, &m)
	app.UpgradeAppMap(m)
	for _, k := range []string{"id", "name", "project", "environment"} {
		delete(m, k)
	}
	target := strings.ReplaceAll(a.Target, app.Sep, "/")
	switch op {
	case "app.put":
		if cur, err := s.store.Get(a.Target); err == nil {
			old := canonApp(cur, "")
			for k := range old {
				if _, ok := m[k]; !ok {
					delete(old, k) // omitted in a PUT: kept
				}
			}
			if e, ok := m["env"].(map[string]any); ok {
				oe, _ := old["env"].(map[string]any)
				for k := range oe {
					if _, ok := e[k]; !ok {
						delete(oe, k)
					}
				}
			}
			fields := diff(old, m)
			return imageOr("update app "+target, target, m, fields), fields
		}
		return "create app " + target, slices.Sorted(maps.Keys(m))
	case "app.patch", "group.patch", "group.put":
		var fields []string
		for k, v := range m {
			if e, ok := v.(map[string]any); ok && (k == "env" || k == "vars") {
				for ek := range e {
					fields = append(fields, k+"."+ek)
				}
				continue
			}
			if k == "env_rotate" { // envrotate.go: the keys to get new values
				if in, err := decodeRotate(v); err == nil {
					for _, ek := range in.Keys {
						if in.Service != "" {
							ek = in.Service + app.ServiceEnvSep + ek
						}
						fields = append(fields, k+"."+ek)
					}
					continue
				}
			}
			fields = append(fields, k)
		}
		slices.Sort(fields)
		what := "app"
		if strings.HasPrefix(op, "group.") {
			what = "env group"
		}
		return imageOr("change "+what+" "+target, target, m, fields), fields
	case "db.put":
		if cur, err := s.store.GetDB(a.Target); err == nil {
			old := canonDB(cur)
			for k := range old {
				if _, ok := m[k]; !ok {
					delete(old, k)
				}
			}
			return "update add-on " + target, diff(old, m)
		}
		return "create add-on " + target, slices.Sorted(maps.Keys(m))
	case "app.delete":
		return "delete app " + target, nil
	case "group.delete":
		return "delete env group " + target, nil
	case "release":
		return "retry the release command of " + target, nil
	case "build.deploy":
		return "deploy build " + a.PathValues["id"] + " of " + target, nil
	case "rollout":
		var b rolloutBody
		json.Unmarshal(body, &b)
		var sel []string
		for k, v := range b.Selector.Labels {
			sel = append(sel, k+"="+v)
		}
		slices.Sort(sel)
		a.Target = strings.Join(sel, ",")
		return "rollout to apps labeled " + a.Target, slices.Sorted(maps.Keys(b.Patch))
	}
	return op + " " + target, nil
}

// imageOr: a change of nothing but the image says which one is deployed.
func imageOr(line, target string, body map[string]any, fields []string) string {
	if img, _ := body["image"].(string); img != "" && len(img) <= 200 && slices.Equal(fields, []string{"image"}) {
		return "deploy " + img + " to " + target
	}
	return line
}

// fingerprint of the record a change applies to (its spec as flotila.yaml
// has it): "absent" when it does not exist, "" when not tracked (rollouts,
// releases and builds apply to whatever is there when approved).
func (s *Server) fingerprint(a *store.Approval) string {
	var v any
	var err error
	switch a.Kind {
	case "app":
		var cur *app.App
		if cur, err = s.store.Get(a.Target); err == nil {
			v = canonApp(cur, "")
		}
	case "addon":
		var cur *app.Database
		if cur, err = s.store.GetDB(a.Target); err == nil {
			v = canonDB(cur)
		}
	case "env_group":
		env := ""
		if u, perr := url.Parse(a.Path); perr == nil {
			env = u.Query().Get("environment")
		}
		var cur *app.EnvGroup
		if cur, err = s.store.GetEnvGroup(a.PathValues["project"], env, a.PathValues["group"]); err == nil {
			v = canonGroup(cur)
		}
	default:
		return ""
	}
	if errors.Is(err, store.ErrNotFound) {
		return "absent"
	} else if err != nil {
		return ""
	}
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}

// stale: the target changed since the change was asked for.
func (s *Server) stale(a *store.Approval) bool {
	if a.Base == "" || a.Status != store.ApprovalPending {
		return false
	}
	now := s.fingerprint(a)
	return now != "" && now != a.Base
}

// holdBuild: a pushed build of an app in a protected environment is not
// deployed by the reconciler; deploying it waits as an approval (one per
// build, the same ID on every replica). Older builds of the app still
// waiting are superseded.
func (s *Server) holdBuild(a *app.App, buildID string) bool {
	p, err := s.store.GetProject(a.Project)
	if err != nil || p.ProtectionOf(a.Environment) == nil {
		return false
	}
	h := sha256.Sum256([]byte(a.ID + "/" + buildID))
	by := "git push"
	if f := a.FollowsApp(); f != "" {
		by = "build of " + f // source.from_app
	}
	ap := &store.Approval{ID: "ap-" + hex.EncodeToString(h[:6]), Project: a.Project, Environment: a.Environment,
		Kind: "build", Target: a.ID, Action: "deploy", Method: "POST", Path: "/api/apps/" + a.ID + "/builds/" + buildID + "/deploy",
		PathValues: map[string]string{"name": a.ID, "id": buildID}, RequestedBy: by, Via: "git",
		Requested: time.Now().UTC(), Status: store.ApprovalPending}
	if _, _, err := s.store.GetApproval(ap.ID); err == nil {
		return true
	}
	ap.Summary, ap.Fields = s.describe("build.deploy", ap, nil)
	if err := s.store.PutApproval(ap); err != nil {
		slog.Warn("hold build", "app", a.ID, "err", err)
		return true // try again next time, but never deploy unapproved
	}
	all, _ := s.store.ListApprovals()
	for _, o := range all {
		if o.ID == ap.ID || o.Kind != "build" || o.Target != a.ID || o.Via != "git" || o.Status != store.ApprovalPending {
			continue
		}
		if cur, idx, err := s.store.GetApproval(o.ID); err == nil && cur.Status == store.ApprovalPending {
			cur.Status, cur.DecidedBy, cur.Decided, cur.Comment = store.ApprovalRejected, "flotila", time.Now().UTC(), "superseded by build "+buildID
			s.store.UpdateApproval(cur, idx)
		}
	}
	slog.Info("build waits for an approval", "app", a.ID, "build", buildID, "approval", ap.ID)
	return true
}

// ---------- API ----------

type approvalView struct {
	store.Approval
	Body       string            `json:"body,omitempty"` // hidden: may carry env values
	PathValues map[string]string `json:"path_values,omitempty"`
	Base       string            `json:"base,omitempty"` // hidden: a hash of the spec, env values too
	Approvers  string            `json:"approvers,omitempty"`
	Expires    time.Time         `json:"expires,omitzero"`
	// Stale: the app, database or env group changed since the request;
	// approving needs "force".
	Stale bool `json:"stale,omitempty"`
	// Missing: approvals still needed (pending ones).
	Missing int `json:"missing,omitempty"`
}

func viewApproval(a *store.Approval) approvalView {
	v := approvalView{Approval: *a}
	if a.Status == store.ApprovalPending {
		v.Expires = a.Requested.Add(approvalTTL)
	}
	return v
}

// expire marks a pending approval past its time as expired.
func (s *Server) expire(a *store.Approval, index uint64, now time.Time) {
	if a.Status != store.ApprovalPending || now.Sub(a.Requested) < approvalTTL {
		return
	}
	a.Status, a.Decided, a.Body = store.ApprovalExpired, a.Requested.Add(approvalTTL), ""
	if s.writable() == nil {
		s.store.UpdateApproval(a, index)
	}
}

// listApprovals: GET /api/approvals[?status=pending&project=&target=]: the
// approvals of the projects the caller sees, newest first; decided ones
// for 30 days.
func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request) {
	all, err := s.store.ListApprovals()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	q := r.URL.Query()
	id, now := who(r), time.Now().UTC()
	out := []approvalView{}
	for _, a := range all {
		if a.Status == store.ApprovalPending && now.Sub(a.Requested) >= approvalTTL {
			if cur, idx, err := s.store.GetApproval(a.ID); err == nil {
				s.expire(cur, idx, now)
				a = cur
			}
		}
		if a.Status != store.ApprovalPending && now.Sub(a.Decided) > approvalKeep {
			if s.writable() == nil {
				s.store.DeleteApproval(a.ID)
			}
			continue
		}
		if !id.sees(a.Project) || q.Get("status") != "" && a.Status != q.Get("status") ||
			q.Get("project") != "" && a.Project != q.Get("project") || q.Get("target") != "" && a.Target != q.Get("target") {
			continue
		}
		out = append(out, s.viewOf(a))
	}
	writeJSON(w, out)
}

func (s *Server) approversOf(a *store.Approval) string {
	if pe := s.protectionFor(a); pe != nil {
		return pe.Approvers
	}
	return ""
}

// protectionFor: the protection of the approval's environment now (nil:
// no longer protected, one approval applies it).
func (s *Server) protectionFor(a *store.Approval) *app.ProtectedEnv {
	if p, err := s.store.GetProject(a.Project); err == nil {
		return p.ProtectionOf(a.Environment)
	}
	return nil
}

// viewOf: the API's view with the approvers team, the approvals still
// missing and staleness.
func (s *Server) viewOf(a *store.Approval) approvalView {
	v := viewApproval(a)
	pe := s.protectionFor(a)
	if pe != nil {
		v.Approvers = pe.Approvers
	}
	if a.Status == store.ApprovalPending {
		v.Required = pe.RequiredApprovals()
		v.Missing = max(0, v.Required-len(a.Approvals))
		v.Stale = s.stale(a)
	} else if v.Required == 0 {
		v.Required = max(1, len(a.Approvals))
	}
	return v
}

func (s *Server) loadApproval(w http.ResponseWriter, r *http.Request) (*store.Approval, uint64, bool) {
	a, idx, err := s.store.GetApproval(r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || err == nil && !who(r).sees(a.Project) {
		httpErr(w, 404, errors.New("no such approval"))
		return nil, 0, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, 0, false
	}
	s.expire(a, idx, time.Now().UTC())
	if a.Status == store.ApprovalExpired {
		a, idx, _ = s.store.GetApproval(a.ID)
	}
	return a, idx, true
}

func (s *Server) getApproval(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.loadApproval(w, r)
	if !ok {
		return
	}
	writeJSON(w, s.viewOf(a))
}

// mayApprove: an admin of the project, or a member of the environment's
// approvers team; never the one who asked.
func (s *Server) mayApprove(id identity, a *store.Approval) error {
	if id.Name == a.RequestedBy && id.Via != "root" {
		return errors.New("you asked for this change: someone else approves it")
	}
	if id.roleIn(a.Project).Allows(auth.Admin) {
		return nil
	}
	if t := s.approversOf(a); t != "" && slices.Contains(id.Teams, t) {
		return nil
	}
	return fmt.Errorf("approvals in %s/%s: admins of the project%s", a.Project, a.Environment, teamNote(s.approversOf(a)))
}

func teamNote(t string) string {
	if t == "" {
		return ""
	}
	return " or the team " + t
}

type decisionReq struct {
	Comment string `json:"comment"`
	Force   bool   `json:"force"` // approve a stale change anyway
}

func readDecision(r *http.Request) (decisionReq, error) {
	var d decisionReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&d); err != nil && !errors.Is(err, io.EOF) {
		return d, err
	}
	d.Comment = strings.TrimSpace(d.Comment)
	if len(d.Comment) > 500 {
		return d, errors.New("comment: at most 500 characters")
	}
	return d, nil
}

// approve: POST /api/approvals/{id}/approve {"comment","force"}: one
// user's approval. Below the environment's required count it is recorded
// (check-and-set: concurrent approvers retry, none is lost); the approval
// that reaches it applies the change as it was asked for, through its
// handler, as that approver.
func (s *Server) approve(w http.ResponseWriter, r *http.Request) {
	d, err := readDecision(r)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	id := who(r)
	noted := false
	for attempt := 0; ; attempt++ {
		a, idx, ok := s.loadApproval(w, r)
		if !ok {
			return
		}
		if a.Status != store.ApprovalPending {
			httpErr(w, 409, fmt.Errorf("the change is %s", a.Status))
			return
		}
		if err := s.mayApprove(id, a); err != nil {
			httpErr(w, 403, err)
			return
		}
		need := s.protectionFor(a).RequiredApprovals()
		if a.ApprovedBy(id.Name) {
			httpErr(w, 409, fmt.Errorf("you approved this change already (%d of %d): %s", len(a.Approvals), need, missingNote(need-len(a.Approvals))))
			return
		}
		// During a lockdown of its project only a cluster admin approves
		// (lockdown.go; the approve route itself is a viewer's write).
		if !s.lockdownGate(w, r, id, a.Project, true) {
			return
		}
		// Nothing lands in an archived project (archive.go).
		if s.projectArchived(a.Project) {
			writeJSONCode(w, http.StatusLocked, map[string]any{"code": "archived", "project": a.Project, "error": errArchived.Error() + ": unarchive it first"})
			return
		}
		// During a deploy freeze only an admin of the project approves.
		if f := s.frozenIn(a.Project, a.Environment, time.Now()); f != nil {
			if !id.roleIn(a.Project).Allows(auth.Admin) {
				writeFrozen(w, f, a.Project, a.Environment)
				return
			}
			if !noted {
				addAuditNote(r, "approved during a freeze: "+frozenMsg(f, a.Project, a.Environment))
				noted = true
			}
		}
		final := len(a.Approvals)+1 >= need
		if final && !d.Force && s.stale(a) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(409)
			json.NewEncoder(w).Encode(map[string]any{"stale": true,
				"error": fmt.Sprintf("%s changed since %s asked for this change: review it again and approve with force to apply it anyway", strings.ReplaceAll(a.Target, app.Sep, "/"), a.RequestedBy)})
			return
		}
		h := s.gateOps()[opOf(a)]
		if h == nil {
			httpErr(w, 500, fmt.Errorf("no handler for %s %s", a.Kind, a.Action))
			return
		}
		now := time.Now().UTC()
		a.Approvals = append(a.Approvals, store.ApprovalVote{User: id.Name, At: now, Comment: d.Comment})
		a.Required = need
		if !final {
			if err := s.store.UpdateApproval(a, idx); errors.Is(err, store.ErrChanged) && attempt < 5 {
				continue // another approver at the same time: count again
			} else if errors.Is(err, store.ErrChanged) {
				httpErr(w, 409, errors.New("the change was being decided meanwhile: try again"))
				return
			} else if err != nil {
				httpErr(w, 500, err)
				return
			}
			left := need - len(a.Approvals)
			addAuditNote(r, fmt.Sprintf("approval %d of %d", len(a.Approvals), need))
			v := s.viewOf(a)
			writeJSON(w, map[string]any{"approval": v, "status": "partially approved", "approvals": len(a.Approvals),
				"required": need, "missing": left, "message": fmt.Sprintf("approved %d of %d: %s", len(a.Approvals), need, missingNote(left))})
			return
		}
		// Taken first (check-and-set), so two approvers cannot both apply
		// it. The body may carry env values: kept only while the change
		// waits.
		body := a.Body
		a.Status, a.DecidedBy, a.Decided, a.Comment, a.Body = store.ApprovalApproved, id.Name, now, d.Comment, ""
		if err := s.store.UpdateApproval(a, idx); errors.Is(err, store.ErrChanged) && attempt < 5 {
			continue
		} else if errors.Is(err, store.ErrChanged) {
			httpErr(w, 409, errors.New("someone decided meanwhile"))
			return
		} else if err != nil {
			httpErr(w, 500, err)
			return
		}
		code, msg := s.replay(r, a, body, h)
		if code >= 300 {
			var e struct {
				Error string `json:"error"`
			}
			a.Status, a.Error = store.ApprovalFailed, msg
			if json.Unmarshal([]byte(msg), &e) == nil && e.Error != "" {
				a.Error = e.Error
			}
			if cur, ci, err := s.store.GetApproval(a.ID); err == nil {
				cur.Status, cur.Error = a.Status, a.Error
				s.store.UpdateApproval(cur, ci)
			}
		}
		if code >= 300 {
			w.WriteHeader(code)
		}
		writeJSON(w, map[string]any{"approval": s.viewOf(a), "result": json.RawMessage(msgJSON(msg))})
		return
	}
}

// pendingID: the approval's ID while it waits (Slack's buttons act on it).
func pendingID(a *store.Approval) string {
	if a.Status == store.ApprovalPending {
		return a.ID
	}
	return ""
}

func missingNote(n int) string {
	if n == 1 {
		return "1 more approval needed"
	}
	return fmt.Sprintf("%d more approvals needed", n)
}

func errNote(e string) string {
	if e == "" {
		return ""
	}
	return ": " + e
}

// opOf: the gated operation an approval replays.
func opOf(a *store.Approval) string {
	switch a.Kind {
	case "app", "env_group":
		pre := map[string]string{"app": "app.", "env_group": "group."}[a.Kind]
		return pre + strings.ToLower(a.Method)
	case "addon":
		return "db.put"
	case "build":
		return "build.deploy"
	}
	return a.Kind
}

func msgJSON(s string) []byte {
	if json.Valid([]byte(s)) {
		return []byte(s)
	}
	b, _ := json.Marshal(s)
	return b
}

// replay runs the stored request through its handler as the approver,
// with at least the deployer role in the project (what the request
// needed), and records it in the audit log.
func (s *Server) replay(r *http.Request, a *store.Approval, body string, h http.HandlerFunc) (int, string) {
	id := who(r)
	rid := id
	rid.ProjectRoles = maps.Clone(id.ProjectRoles)
	if rid.ProjectRoles == nil {
		rid.ProjectRoles = map[string]auth.Role{}
	}
	rid.ProjectRoles[a.Project] = auth.Max(rid.ProjectRoles[a.Project], auth.Deployer)
	if len(rid.Projects) > 0 && !slices.Contains(rid.Projects, a.Project) {
		rid.Projects = append(slices.Clone(rid.Projects), a.Project)
	}
	rid.Role, rid.need, rid.tokenLimited = auth.Max(rid.roleIn(a.Project), auth.Deployer), auth.Deployer, false
	rid.Via = id.Via + "+approval"
	ctx := context.WithValue(context.WithValue(context.WithoutCancel(r.Context()), idKey{}, rid), approvedKey{}, a.ID)
	ctx = context.WithValue(ctx, requesterKey{}, a.RequestedBy) // a build it starts is the requester's (starter)
	req := httptest.NewRequestWithContext(ctx, a.Method, a.Path, strings.NewReader(body))
	for k, v := range a.PathValues {
		req.SetPathValue(k, v)
	}
	rec := httptest.NewRecorder()
	if s.mux != nil { // the route's pattern: what the change set reads (auditdiff.go)
		_, req.Pattern = s.mux.Handler(req)
	}
	diff := s.beginAuditDiff(req)
	h(rec, req)
	s.auditChanges(id.Name, a.Method, req, rec.Code, fmt.Sprintf("via %s, approval %s asked by %s, approved by %s", rid.Via, a.ID, a.RequestedBy, strings.Join(a.ApproverNames(), ", ")), diff.finish(s, req, rec.Code))
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

// reject: POST /api/approvals/{id}/reject {"comment"}: drop the change
// (an approver), or withdraw it (who asked).
func (s *Server) reject(w http.ResponseWriter, r *http.Request) {
	d, err := readDecision(r)
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	a, idx, ok := s.loadApproval(w, r)
	if !ok {
		return
	}
	id := who(r)
	if a.Status != store.ApprovalPending {
		httpErr(w, 409, fmt.Errorf("the change is %s", a.Status))
		return
	}
	if id.Name != a.RequestedBy {
		if err := s.mayApprove(id, a); err != nil {
			httpErr(w, 403, err)
			return
		}
	}
	a.Status, a.DecidedBy, a.Decided, a.Comment, a.Body = store.ApprovalRejected, id.Name, time.Now().UTC(), d.Comment, ""
	if id.Name == a.RequestedBy && a.Comment == "" {
		a.Comment = "withdrawn"
	}
	if err := s.store.UpdateApproval(a, idx); errors.Is(err, store.ErrChanged) {
		httpErr(w, 409, errors.New("someone decided meanwhile"))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, s.viewOf(a))
}

// approvalEvents: requested, partly approved and decided approvals since
// from, for the notifications (events approval_requested,
// approval_partial, approval_decided).
func (s *Server) approvalEvents(from time.Time) []event {
	all, err := s.store.ListApprovals()
	if err != nil {
		return nil
	}
	return approvalEventsOf(all, from)
}

func approvalEventsOf(all []*store.Approval, from time.Time) []event {
	var out []event
	for _, a := range all {
		if !a.Requested.Before(from) {
			out = append(out, event{Key: "approval/" + a.ID + "/requested", Event: "approval_requested", Name: a.Target, Project: a.Project,
				Detail: fmt.Sprintf("%s in %s, asked by %s; approve or reject it in flotila (%s)", a.Summary, a.Environment, a.RequestedBy, a.ID), Time: a.Requested,
				approval: pendingID(a)})
		}
		for i, v := range a.Approvals {
			// The approval that applied it is the decision.
			if v.At.Before(from) || (a.Status == store.ApprovalApproved || a.Status == store.ApprovalFailed) && i == len(a.Approvals)-1 {
				continue
			}
			need := max(a.Required, i+2)
			out = append(out, event{Key: "approval/" + a.ID + "/approved/" + v.User, Event: "approval_partial", Name: a.Target, Project: a.Project,
				Detail: fmt.Sprintf("%s in %s: approved by %s (%d of %d), %s (%s; asked by %s)", a.Summary, a.Environment, v.User, i+1, need, missingNote(need-i-1), a.ID, a.RequestedBy), Time: v.At,
				approval: pendingID(a)})
		}
		if a.Status != store.ApprovalPending && !a.Decided.IsZero() && !a.Decided.Before(from) {
			by := a.DecidedBy
			if by == "" {
				by = "nobody in 7 days"
			} else if a.Status != store.ApprovalRejected && len(a.Approvals) > 1 {
				by = strings.Join(a.ApproverNames(), ", ")
			}
			out = append(out, event{Key: "approval/" + a.ID + "/decided", Event: "approval_decided", Name: a.Target, Project: a.Project,
				Detail: fmt.Sprintf("%s in %s: %s (%s; asked by %s)%s", a.Summary, a.Environment, a.Status, by, a.RequestedBy, errNote(cmpOr(a.Error, a.Comment))), Time: a.Decided, subject: a.RequestedBy})
		}
	}
	return out
}
