package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Bulk actions on apps. POST /api/apps/bulk runs one action on up to
// bulkMax apps, each as its own in-process call of the single-app route,
// wrapped in need() with the caller's identity: the role in each app's
// project, the read-only guard and the audit log apply per app, and the
// PATCHes (redeploy, scale, env) pass the approvals gate, so a protected
// environment holds them (202, an approval per app), a freeze refuses
// them and policies and quotas check each app like any PATCH. Pause,
// resume and restart are the routes the app page uses, not gated, like
// there. The answer is a result per app; the request itself succeeds
// when the body is valid.
//
// restart vs redeploy: a restart restarts the tasks of every running
// instance in place (Nomad's allocation restart): no new job version, the
// same image and env, every instance at once. A redeploy is PATCH
// "restarted": a new job version that Nomad rolls out instance by
// instance like a deploy, picking up changed link variables and files.

const (
	bulkMax         = 50
	bulkParallelism = 4
)

var bulkActions = []string{"redeploy", "restart", "pause", "resume", "scale", "env_set", "env_unset"}

// bulkBody is POST /api/apps/bulk.
type bulkBody struct {
	IDs    []string `json:"ids"`
	Action string   `json:"action"`
	// SuspendCron: pause also suspends the apps' cron entries.
	SuspendCron bool `json:"suspend_cron,omitempty"`
	// Counts: scale, instances per service name (apps without a service
	// of that name skip it).
	Counts map[string]int `json:"counts,omitempty"`
	// Env: env_set, keys and values. Keys: env_unset.
	Env  map[string]string `json:"env,omitempty"`
	Keys []string          `json:"keys,omitempty"`
}

// bulkResult is what happened to one app.
type bulkResult struct {
	ID       string `json:"id"`
	Status   string `json:"status"` // done | pending approval | skipped | failed
	Code     int    `json:"code"`   // the single-app route's status code
	Error    string `json:"error,omitempty"`
	Approval string `json:"approval,omitempty"`
}

func (b *bulkBody) check() error {
	if len(b.IDs) == 0 {
		return errors.New("ids: at least one app")
	}
	seen := map[string]bool{}
	ids := b.IDs[:0:0]
	for _, id := range b.IDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) > bulkMax {
		return fmt.Errorf("ids: at most %d apps at once", bulkMax)
	}
	b.IDs = ids
	if !slices.Contains(bulkActions, b.Action) {
		return fmt.Errorf("action: one of %s", strings.Join(bulkActions, ", "))
	}
	switch b.Action {
	case "scale":
		if len(b.Counts) == 0 {
			return errors.New("counts: instances per service name, e.g. {\"web\": 2}")
		}
		for n, c := range b.Counts {
			if n == "" || c < 0 || c > 100 {
				return fmt.Errorf("counts: service %q: count must be 0-100", n)
			}
		}
	case "env_set":
		if len(b.Env) == 0 {
			return errors.New("env: the keys and values to set")
		}
		for k := range b.Env {
			if !app.ValidEnvName(k) {
				return fmt.Errorf("env: invalid name %q", k)
			}
		}
	case "env_unset":
		if len(b.Keys) == 0 {
			return errors.New("keys: the env keys to remove")
		}
		for _, k := range b.Keys {
			if !app.ValidEnvName(k) {
				return fmt.Errorf("keys: invalid name %q", k)
			}
		}
	}
	return nil
}

// bulkPatch is the PATCH an action makes of a (nil: none; skip says why
// the app has nothing to change).
func bulkPatch(b *bulkBody, a *app.App, now time.Time) (patch map[string]any, skip string) {
	switch b.Action {
	case "redeploy":
		return map[string]any{"restarted": now.UTC().Format(time.RFC3339Nano)}, ""
	case "scale":
		svcs := map[string]any{}
		for _, sv := range a.Services {
			if c, ok := b.Counts[sv.Name]; ok && c != sv.Count {
				svcs[sv.Name] = map[string]any{"count": c}
			}
		}
		if len(svcs) == 0 {
			has := slices.ContainsFunc(a.Services, func(sv app.Service) bool { _, ok := b.Counts[sv.Name]; return ok })
			if has {
				return nil, "the counts are already these"
			}
			return nil, "no service of these names"
		}
		return map[string]any{"services": svcs}, ""
	case "env_set":
		env := map[string]any{}
		for k, v := range b.Env {
			if old, ok := a.Env[k]; !ok || old != v {
				env[k] = v
			}
		}
		if len(env) == 0 {
			return nil, "the env has these values already"
		}
		return map[string]any{"env": env}, ""
	case "env_unset":
		env := map[string]any{}
		for _, k := range b.Keys {
			if _, ok := a.Env[k]; ok {
				env[k] = nil
			}
		}
		if len(env) == 0 {
			return nil, "none of these keys is set"
		}
		return map[string]any{"env": env}, ""
	}
	return nil, ""
}

// bulkApps: POST /api/apps/bulk[?override_freeze=true].
func (s *Server) bulkApps(w http.ResponseWriter, r *http.Request) {
	var b bulkBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := b.check(); err != nil {
		httpErr(w, 422, err)
		return
	}
	id := who(r)
	id.Via = strings.TrimSuffix(id.Via, "+mcp") // need() adds it again per app
	q := ""
	if r.URL.Query().Get("override_freeze") == "true" {
		q = "?override_freeze=true"
	}
	now := time.Now()
	out := make([]bulkResult, len(b.IDs))
	sem := make(chan struct{}, bulkParallelism)
	var wg sync.WaitGroup
	for i, appID := range b.IDs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			out[i] = s.bulkOne(r.Context(), id, &b, appID, q, now)
		}()
	}
	wg.Wait()
	sum := map[string]int{"done": 0, "pending approval": 0, "skipped": 0, "failed": 0}
	for _, res := range out {
		sum[res.Status]++
	}
	slog.Info("bulk", "action", b.Action, "apps", len(out), "done", sum["done"], "failed", sum["failed"], "by", id.Name)
	writeJSON(w, map[string]any{"action": b.Action, "results": out, "summary": sum})
}

// bulkOne runs the action on one app through its single-app route.
func (s *Server) bulkOne(ctx context.Context, id identity, b *bulkBody, appID, q string, now time.Time) bulkResult {
	res := bulkResult{ID: appID}
	fail := func(code int, err string) bulkResult {
		res.Status, res.Code, res.Error = "failed", code, err
		return res
	}
	// Apps of projects the caller does not see answer alike, existing or not.
	a, err := s.store.Get(appID)
	project := ""
	if err == nil {
		project = a.Project
	} else {
		project, _, _ = splitID(appID)
	}
	if project != "" && !id.sees(project) {
		return fail(http.StatusForbidden, "not in your projects")
	}
	if errors.Is(err, store.ErrNotFound) {
		return fail(http.StatusNotFound, "no such app")
	} else if err != nil {
		return fail(http.StatusInternalServerError, err.Error())
	}
	path := "/api/apps/" + url.PathEscape(a.ID)
	var code int
	var body []byte
	switch b.Action {
	case "pause", "resume", "restart":
		h := map[string]http.HandlerFunc{"pause": s.pauseApp, "resume": s.resumeApp, "restart": s.restartApp}[b.Action]
		in := []byte("{}")
		if b.Action == "pause" && b.SuspendCron {
			in = []byte(`{"suspend_cron":true}`)
		}
		code, body = s.asHook(ctx, id, http.MethodPost, path+"/"+b.Action+q, a.ID, in, s.need(auth.Deployer, h))
	default:
		patch, skip := bulkPatch(b, a, now)
		if patch == nil {
			res.Status, res.Code, res.Error = "skipped", http.StatusOK, skip
			return res
		}
		in, _ := json.Marshal(patch)
		code, body = s.asHook(ctx, id, http.MethodPatch, path+q, a.ID, in, s.need(auth.Deployer, s.gate("app.patch", s.patchApp)))
	}
	var v struct {
		Error    string          `json:"error"`
		Approval *store.Approval `json:"approval"`
	}
	json.Unmarshal(body, &v)
	res.Code = code
	switch {
	case code == http.StatusAccepted && v.Approval != nil:
		res.Status, res.Approval = "pending approval", v.Approval.ID
	case code < 300:
		res.Status = "done"
	case code == http.StatusConflict && b.Action != "restart":
		// Paused already, or not paused: nothing to do.
		res.Status, res.Error = "skipped", v.Error
	default:
		res.Status, res.Error = "failed", errOf(code, v.Error).Error()
	}
	return res
}

var errNotRunning = errors.New("the app has no running instance")

// restartApp: POST /api/apps/{name}/restart restarts the tasks of every
// running instance in place (Nomad's allocation restart): no new job
// version, same image and env. A redeploy (PATCH "restarted") rolls new
// instances instead.
func (s *Server) restartApp(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	if a.IsPaused() {
		httpErr(w, 409, errPaused)
		return
	}
	n, err := s.restartAllocs(a.ID)
	switch {
	case errors.Is(err, errNotRunning):
		httpErr(w, 409, err)
		return
	case err != nil:
		httpErr(w, 502, err)
		return
	}
	slog.Info("app restarted", "app", a.ID, "instances", n, "by", who(r).Name)
	writeJSON(w, map[string]any{"app": a.ID, "restarted": n})
}

// restartAllocs restarts the running allocations of a job; the count.
func (s *Server) restartAllocs(job string) (int, error) { return s.restartGroup(job, "") }

// restartGroup is restartAllocs of one task group ("": all).
func (s *Server) restartGroup(job, group string) (int, error) {
	stubs, _, err := s.nomad.Jobs().Allocations(job, false, nil)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, st := range stubs {
		if st.ClientStatus != api.AllocClientStatusRunning || st.DesiredStatus != api.AllocDesiredStatusRun || group != "" && st.TaskGroup != group {
			continue
		}
		if err := s.nomad.Allocations().Restart(&api.Allocation{ID: st.ID, NodeID: st.NodeID}, "", nil); err != nil {
			errs = append(errs, fmt.Errorf("instance %s: %w", st.ID[:8], err))
			continue
		}
		n++
	}
	if n == 0 && len(errs) == 0 {
		return 0, errNotRunning
	}
	return n, errors.Join(errs...)
}
