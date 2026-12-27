package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Undo the last change of an app (#728). Nothing new is stored: the last
// change is the newest deploy record (store.Deploy), and what it replaced
// is the record before it. Undo is offered while the app is still what the
// newest record deployed; it is then a PATCH of the difference, sent
// through the gated PATCH handler as the caller (approvals, freezes,
// policies, quotas, scopes) with If-Match, so a change made in between is
// never overwritten: that is a 412 that points to the deploy history.
//
// The records keep env values and config file contents only as hashes.
// The values come back from the current env and the env history (store/
// envhistory.go), file contents from the current files with the same
// hash; when one is no longer there, undo is refused and says which. The
// values stay on the server: the API answers key names only.
//
// A pause or a resume is undone with the other one; a new build of a git
// app is rolled back from the deploy history (it redeploys that build).

// undoKept are the record fields an undo leaves as they are: the address,
// what the platform owns (putApp keeps these from the stored record too),
// and the redeploy marker.
var undoKept = append(append([]string(nil), deployVolatile...), "released", "repo_config", "signature", "sleeping", "woken",
	"slept", "scheduled", "restoring", "restarted", "filling", "paused", "paused_counts", "resumed")

// undoPlan is what undoing the last change would do.
type undoPlan struct {
	Available bool   `json:"available"`
	Code      string `json:"code,omitempty"`   // why not: none, changed_since, nothing, build, env_gone, file_gone
	Reason    string `json:"reason,omitempty"` // why not, for people
	// Action: patch (the settings and env the change replaced), pause or
	// resume.
	Action  string        `json:"action,omitempty"`
	Reverts *store.Deploy `json:"reverts,omitempty"` // the change undone (the newest deploy)
	To      *store.Deploy `json:"to,omitempty"`      // the deploy whose settings come back
	Changes []specChange  `json:"changes"`           // from the change to what comes back; env values never
	ETag    string        `json:"etag,omitempty"`    // the app's ETag the plan was made against
	patch   map[string]any
}

// specDoc decodes a record (deploySpec form, or an app's JSON) without
// the fields an undo keeps.
func specDoc(spec json.RawMessage) map[string]any {
	m := map[string]any{}
	json.Unmarshal(spec, &m)
	app.UpgradeAppMap(m) // records from before the add-on rename
	for _, k := range undoKept {
		delete(m, k)
	}
	return m
}

// planUndo works out the undo of cur's last change from its deploy records
// (oldest first) and env history (newest first).
func planUndo(cur *app.App, rs []*store.Deploy, hist []store.EnvVersion) undoPlan {
	p := undoPlan{Changes: []specChange{}}
	if len(rs) < 2 {
		p.Code, p.Reason = "none", "nothing to undo: no earlier deploy of the app is recorded"
		return p
	}
	last, prev := rs[len(rs)-1], rs[len(rs)-2]
	p.Reverts, p.To = last, prev
	curDoc, lastDoc, prevDoc := specDoc(deploySpec(cur)), specDoc(last.Spec), specDoc(prev.Spec)
	if len(docChanges(lastDoc, curDoc)) > 0 {
		p.Code, p.Reason = "changed_since", fmt.Sprintf("app %s changed since its last deploy (#%d): open the deploy history to see what changed and roll back from there", cur.Name, last.Seq)
		return p
	}
	p.Changes = docChanges(lastDoc, prevDoc)
	if len(p.Changes) == 0 {
		wasPaused, isPaused := pausedIn(prev.Spec), pausedIn(last.Spec)
		switch {
		case isPaused && !wasPaused && cur.IsPaused():
			p.Action = "resume"
			p.Changes = []specChange{{Path: "paused", Kind: "removed"}}
		case wasPaused && !isPaused && !cur.IsPaused():
			p.Action = "pause"
			p.Changes = []specChange{{Path: "paused", Kind: "added"}}
		default:
			p.Code, p.Reason = "nothing", "nothing to undo: the last deploy changed no settings (a redeploy, or the platform's own change)"
			return p
		}
		p.Available = true
		return p
	}
	if cur.Source != nil && fmt.Sprint(lastDoc["image"]) != fmt.Sprint(prevDoc["image"]) {
		p.Code, p.Reason = "build", "the last change deployed another build: roll back to the earlier build from the deploy history"
		return p
	}
	target, err := undoTarget(cur, prevDoc, hist)
	if err != nil {
		p.Code, p.Reason = err.code, err.msg
		return p
	}
	full, _ := json.Marshal(cur) // with env values and file contents
	have := specDoc(full)
	p.patch, _ = diffPatch(have, target).(map[string]any)
	if len(p.patch) == 0 {
		p.Code, p.Reason = "nothing", "nothing to undo: the app already has the settings the last change replaced"
		return p
	}
	p.Action, p.Available = "patch", true
	return p
}

// docChanges: specChanges of two decoded docs.
func docChanges(from, to map[string]any) []specChange {
	a, _ := json.Marshal(from)
	b, _ := json.Marshal(to)
	return specChanges(a, b)
}

func pausedIn(spec json.RawMessage) bool {
	var m struct {
		Paused json.RawMessage `json:"paused"`
	}
	json.Unmarshal(spec, &m)
	return len(m.Paused) > 0 && string(m.Paused) != "null"
}

type undoErr struct{ code, msg string }

// undoTarget turns a deploy record's doc back into a record to send: env
// hashes become values (the current ones or the env history's), config
// file hashes become contents (a current file with that content).
func undoTarget(cur *app.App, doc map[string]any, hist []store.EnvVersion) (map[string]any, *undoErr) {
	contents := map[string]string{}
	for _, sv := range cur.Services {
		for _, f := range sv.Files {
			contents[app.ContentHash(f.Content)] = f.Content
		}
	}
	envOf := func(svc string, hashes map[string]any) (map[string]any, *undoErr) {
		out := map[string]any{}
		for k, h := range hashes {
			v, ok := envValue(cur, hist, svc, k, fmt.Sprint(h))
			if !ok {
				name := k
				if svc != "" {
					name = svc + ": " + k
				}
				return nil, &undoErr{"env_gone", fmt.Sprintf("the earlier value of env %s is no longer in the env history: open the deploy history and change it by hand", name)}
			}
			out[k] = v
		}
		return out, nil
	}
	if hashes, ok := doc["env"].(map[string]any); ok {
		env, err := envOf("", hashes)
		if err != nil {
			return nil, err
		}
		doc["env"] = env
	}
	svcs, _ := doc["services"].([]any)
	for _, x := range svcs {
		sm, _ := x.(map[string]any)
		name, _ := sm["name"].(string)
		if hashes, ok := sm["env"].(map[string]any); ok {
			env, err := envOf(name, hashes)
			if err != nil {
				return nil, err
			}
			sm["env"] = env
		}
		files, _ := sm["files"].([]any)
		for _, f := range files {
			fm, _ := f.(map[string]any)
			h, _ := fm["content_sha256"].(string)
			c, ok := contents[h]
			if !ok {
				return nil, &undoErr{"file_gone", fmt.Sprintf("the earlier content of config file %s (service %s) is no longer stored: open the deploy history and change it by hand", fm["path"], name)}
			}
			fm["content"] = c
		}
	}
	return doc, nil
}

// envValue finds the value with hash h of env key k (of service svc, ""
// the app's): the current one, else the newest env history version's.
func envValue(cur *app.App, hist []store.EnvVersion, svc, k, h string) (string, bool) {
	now := cur.Env
	if svc != "" {
		now = nil
		if sv := cur.Service(svc); sv != nil {
			now = sv.Env
		}
	}
	if v, ok := now[k]; ok && valueHash(v) == h {
		return v, true
	}
	fk := k
	if svc != "" {
		fk = app.ServiceEnvKey(svc, k)
	}
	for _, ver := range hist {
		if v, ok := ver.Env[fk]; ok && valueHash(v) == h {
			return v, true
		}
	}
	return "", false
}

// diffPatch is the JSON merge patch (RFC 7396) that turns have into want:
// objects key by key (null for a key want lacks), anything else whole.
func diffPatch(have, want any) any {
	hm, ok1 := have.(map[string]any)
	wm, ok2 := want.(map[string]any)
	if !ok1 || !ok2 {
		if reflect.DeepEqual(have, want) {
			return nil
		}
		return want
	}
	out := map[string]any{}
	for k := range hm {
		if _, ok := wm[k]; !ok {
			out[k] = nil
		}
	}
	for k, w := range wm {
		h, ok := hm[k]
		if !ok {
			out[k] = w
			continue
		}
		if _, isMap := w.(map[string]any); isMap {
			if _, hMap := h.(map[string]any); hMap {
				if d, _ := diffPatch(h, w).(map[string]any); len(d) > 0 {
					out[k] = d
				}
				continue
			}
		}
		if !reflect.DeepEqual(h, w) {
			out[k] = w
		}
	}
	return out
}

// loadUndo plans the undo of an app's last change; the plan carries the
// app's ETag read from the leader.
func (s *Server) loadUndo(w http.ResponseWriter, name string) (*app.App, undoPlan, bool) {
	a, ok := s.loadApp(w, name)
	if !ok {
		return nil, undoPlan{}, false
	}
	rs, err := s.store.Deploys(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return nil, undoPlan{}, false
	}
	hist, err := s.store.EnvHistory(a.ID)
	if err != nil {
		httpErr(w, 500, err)
		return nil, undoPlan{}, false
	}
	v, err := s.recordVersion("app", a.ID, nil)
	if err != nil {
		httpErr(w, 500, err)
		return nil, undoPlan{}, false
	}
	p := planUndo(a, rs, hist)
	p.ETag = v.ETag
	return a, p, true
}

// getUndo: GET /api/apps/{name}/undo, whether the last change can be
// undone and what would come back.
func (s *Server) getUndo(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.loadUndo(w, r.PathValue("name"))
	if !ok {
		return
	}
	writeJSON(w, p)
}

// undoChanged answers 412: the app is not what the caller saw.
func undoChanged(w http.ResponseWriter, a *app.App, etag string) {
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusPreconditionFailed)
	json.NewEncoder(w).Encode(map[string]string{"code": "etag_mismatch", "etag": etag,
		"error": fmt.Sprintf("app %s changed since: nothing was undone; open its deploy history to see what changed and roll back from there", a.Name)})
}

// undoApp: POST /api/apps/{name}/undo {"etag": "…"} (or If-Match): undo
// the last change. The ETag is the one the caller saw after its change;
// without one, the app as it is now.
func (s *Server) undoApp(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ETag string `json:"etag"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<12)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	if req.ETag == "" {
		req.ETag = r.Header.Get("If-Match")
	}
	a, p, ok := s.loadUndo(w, r.PathValue("name"))
	if !ok {
		return
	}
	if req.ETag != "" && !etagMatches(req.ETag, p.ETag) {
		undoChanged(w, a, p.ETag)
		return
	}
	if !p.Available {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"error": p.Reason, "code": p.Code})
		return
	}
	out := map[string]any{"app": a.ID, "action": p.Action, "status": "undone", "reverts": p.Reverts, "to": p.To, "changes": p.Changes}
	by := who(r).Name
	switch p.Action {
	case "pause":
		if _, err := s.pause(a.ID, by, false, time.Now().UTC()); err != nil {
			httpErr(w, 409, err)
			return
		}
	case "resume":
		_, err := s.resume(a.ID, by, time.Now().UTC())
		var qe quotaErr
		switch {
		case errors.As(err, &qe):
			httpErr(w, 422, qe.error)
			return
		case err != nil:
			httpErr(w, 409, err)
			return
		}
	default:
		body, _ := json.Marshal(p.patch)
		q := url.Values{}
		if r.URL.Query().Get("override_freeze") == "true" {
			q.Set("override_freeze", "true")
		}
		target := "/api/apps/" + a.ID
		if len(q) > 0 {
			target += "?" + q.Encode()
		}
		// Not an in-process call (withInternal): If-Match applies, so the
		// write is check-and-set on the version the plan was made against.
		sub := httptest.NewRequestWithContext(context.WithoutCancel(r.Context()), http.MethodPatch, target, bytes.NewReader(body))
		sub.SetPathValue("name", a.ID)
		sub.Header.Set("If-Match", p.ETag)
		rec := httptest.NewRecorder()
		var held *store.Approval
		s.gated("app.patch", s.patchApp, &held)(rec, sub)
		switch {
		case rec.Code == http.StatusPreconditionFailed:
			v, _ := s.recordVersion("app", a.ID, nil)
			undoChanged(w, a, v.ETag)
			return
		case rec.Code >= 300 && rec.Code != http.StatusAccepted:
			var e struct {
				Error string `json:"error"`
			}
			msg := strings.TrimSpace(rec.Body.String())
			if json.Unmarshal(rec.Body.Bytes(), &e) == nil && e.Error != "" {
				msg = e.Error
			}
			httpErr(w, rec.Code, errors.New(msg))
			return
		case held != nil:
			out["status"], out["approval"] = "pending approval", held.ID
		default:
			var res map[string]any
			json.Unmarshal(rec.Body.Bytes(), &res)
			for _, k := range []string{"warnings", "eval_id"} {
				if v, ok := res[k]; ok {
					out[k] = v
				}
			}
		}
	}
	if e := s.setETag(w, "app", a.ID, nil); e != "" {
		out["etag"] = e
	}
	slog.Info("undo", "app", a.ID, "action", p.Action, "reverts", p.Reverts.Seq, "by", by, "status", out["status"])
	if out["status"] == "pending approval" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(out)
		return
	}
	writeJSON(w, out)
}
