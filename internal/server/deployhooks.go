package server

// Deploy hooks: secret URLs that deploy one app, for CI systems without
// OIDC and cron jobs elsewhere. POST /hooks/deploy/<token>:
//
//   - a git app builds its branch (or ?ref=) and deploys the build like a
//     push does;
//   - an image app with ?tag= gets that tag (or @sha256 digest) of its
//     image repository;
//   - an image app without a tag is redeployed (new instances; a tag of
//     latest is pulled again).
//
// The call runs the normal API handler as the identity hook:<app>/<name>
// (a deployer of the app's project), so approvals, freezes, policies,
// signatures, the read-only guard and the audit log apply unchanged.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const hookTokenPrefix = "fdh_"

// hookIDKey carries the identity of a hook call into need().
type hookIDKey struct{}

var (
	deployHookNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)
	hookTagRe        = regexp.MustCompile(`^([A-Za-z0-9_][A-Za-z0-9_.-]{0,127}|sha256:[a-f0-9]{64})$`)
	hookRefRe        = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,200}$`)
)

type hookView struct {
	*store.DeployHook
	URL string `json:"url,omitempty"` // only when created (it holds the token)
}

// listDeployHooks: GET /api/apps/{name}/hooks.
func (s *Server) listDeployHooks(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	hs, err := s.store.DeployHooks(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, hs)
}

// createDeployHook: POST /api/apps/{name}/hooks {"name"} → the hook, its
// token and URL (shown once).
func (s *Server) createDeployHook(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	var b struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if !deployHookNameRe.MatchString(b.Name) {
		httpErr(w, 422, errors.New("name: lowercase letters, digits and dashes, at most 40 characters"))
		return
	}
	hs, err := s.store.DeployHooks(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if len(hs) >= store.DeployHooksMax {
		httpErr(w, 422, fmt.Errorf("an app takes at most %d deploy hooks", store.DeployHooksMax))
		return
	}
	for _, h := range hs {
		if h.Name == b.Name {
			httpErr(w, 409, fmt.Errorf("deploy hook %q exists; delete it to make a new token", b.Name))
			return
		}
	}
	token := hookTokenPrefix + randomHex(20)
	h := &store.DeployHook{Hash: store.HookHash(token), ID: randomHex(6), App: a.ID, Name: b.Name, Created: time.Now().UTC(), By: who(r).Name}
	if err := s.store.PutDeployHook(h); err != nil {
		httpErr(w, 500, err)
		return
	}
	addAuditNote(r, "deploy hook "+b.Name)
	writeJSON(w, map[string]any{"hook": h, "token": token, "url": s.hookURL(token)})
}

// hookURL is where a hook is called: flotila's public URL if set, else
// the path alone.
func (s *Server) hookURL(token string) string {
	return s.ackBase() + "/hooks/deploy/" + token
}

// deleteDeployHook: DELETE /api/apps/{name}/hooks/{hook} (name or ID).
func (s *Server) deleteDeployHook(w http.ResponseWriter, r *http.Request) {
	hs, err := s.store.DeployHooks(r.PathValue("name"))
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, h := range hs {
		if h.ID == r.PathValue("hook") || h.Name == r.PathValue("hook") {
			if err := s.store.DeleteDeployHook(h); err != nil {
				httpErr(w, 500, err)
				return
			}
			addAuditNote(r, "deploy hook "+h.Name)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	httpErr(w, 404, store.ErrNotFound)
}

// hookResult is what a hook call answers: no app record (the token is
// not a sign-in).
type hookResult struct {
	App      string `json:"app"`
	Hook     string `json:"hook"`
	Action   string `json:"action"` // build | deploy | redeploy
	Image    string `json:"image,omitempty"`
	BuildID  string `json:"build_id,omitempty"`
	Approval string `json:"approval,omitempty"` // waiting for approval (202)
	Error    string `json:"error,omitempty"`
}

// callDeployHook: POST /hooks/deploy/{token}[?ref=|?tag=] (also as a JSON
// body {"ref"} or {"tag"}), no sign-in: the token is the secret.
func (s *Server) callDeployHook(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if !strings.HasPrefix(token, hookTokenPrefix) || len(token) > 80 {
		httpErr(w, 404, errors.New("no such deploy hook"))
		return
	}
	h, err := s.store.DeployHookByToken(token)
	if err != nil {
		httpErr(w, 503, err)
		return
	}
	if h == nil {
		httpErr(w, 404, errors.New("no such deploy hook"))
		return
	}
	a, err := s.store.Get(h.App)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("the hook's app is gone"))
		return
	} else if err != nil {
		httpErr(w, 503, err)
		return
	}
	var b struct {
		Ref string `json:"ref"`
		Tag string `json:"tag"`
	}
	if r.Header.Get("Content-Type") == "application/json" {
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&b)
	}
	q := r.URL.Query()
	b.Ref, b.Tag = cmp.Or(q.Get("ref"), b.Ref), cmp.Or(q.Get("tag"), b.Tag)
	res := hookResult{App: a.ID, Hook: h.Name}
	code, err := s.runHook(r.Context(), h, a, b.Ref, b.Tag, &res)
	if err != nil {
		res.Error = err.Error()
	}
	h.LastUsed, h.LastAction, h.LastStatus, h.LastError = time.Now().UTC(), res.Action, code, res.Error
	if len(h.LastError) > 300 {
		h.LastError = h.LastError[:300]
	}
	s.store.PutDeployHook(h) // best effort
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(res)
}

// runHook does the hook's action through the API handler; the status
// code and error are the handler's.
func (s *Server) runHook(ctx context.Context, h *store.DeployHook, a *app.App, ref, tag string, res *hookResult) (int, error) {
	id := worker("hook:"+a.ID+"/"+h.Name, "deploy hook", []string{a.Project})
	if a.Source != nil {
		res.Action = "build"
		if tag != "" {
			return 422, errors.New("tag: a git app builds its own image; give a ref")
		}
		if ref != "" && !hookRefRe.MatchString(ref) {
			return 422, errors.New("ref: a branch, tag or commit")
		}
		body, _ := json.Marshal(map[string]string{"ref": ref})
		code, out := s.asHook(ctx, id, http.MethodPost, "/api/apps/"+url.PathEscape(a.ID)+"/build", a.ID, body, s.need(auth.Deployer, s.triggerBuild))
		var v struct {
			BuildID string `json:"build_id"`
			Error   string `json:"error"`
		}
		json.Unmarshal(out, &v)
		res.BuildID = v.BuildID
		return code, errOf(code, v.Error)
	}
	if ref != "" {
		return 422, errors.New("ref: an image app has no repository; give a tag")
	}
	patch := map[string]any{}
	if tag != "" {
		res.Action = "deploy"
		if !hookTagRe.MatchString(tag) {
			return 422, errors.New("tag: an image tag or a sha256: digest")
		}
		res.Image = imageWithTag(a.Image, tag)
		patch["image"] = res.Image
	} else {
		res.Action = "redeploy"
		patch["restarted"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	body, _ := json.Marshal(patch)
	code, out := s.asHook(ctx, id, http.MethodPatch, "/api/apps/"+url.PathEscape(a.ID), a.ID, body, s.need(auth.Deployer, s.gate("app.patch", s.patchApp)))
	var v struct {
		Error    string          `json:"error"`
		Approval *store.Approval `json:"approval"`
	}
	json.Unmarshal(out, &v)
	if code == http.StatusAccepted && v.Approval != nil {
		res.Approval = v.Approval.ID
	}
	return code, errOf(code, v.Error)
}

func errOf(code int, msg string) error {
	if code < 300 {
		return nil
	}
	if msg == "" {
		msg = http.StatusText(code)
	}
	return errors.New(msg)
}

// asHook runs an API handler (wrapped in need()) as the hook's identity.
func (s *Server) asHook(ctx context.Context, id identity, method, path, appID string, body []byte, h http.HandlerFunc) (int, []byte) {
	req := httptest.NewRequestWithContext(context.WithValue(context.WithoutCancel(ctx), hookIDKey{}, id), method, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("name", appID)
	rec := httptest.NewRecorder()
	h(rec, req)
	out, _ := io.ReadAll(rec.Body)
	return rec.Code, out
}

// imageWithTag is image's repository with tag (or a sha256: digest).
func imageWithTag(image, tag string) string {
	repo := image
	if i := strings.Index(repo, "@"); i >= 0 {
		repo = repo[:i]
	}
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo = repo[:i]
	}
	if strings.HasPrefix(tag, "sha256:") {
		return repo + "@" + tag
	}
	return repo + ":" + tag
}
