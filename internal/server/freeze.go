package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// Deploy freeze windows (app/freeze.go). The approvals gate checks them
// for every gated write: during a window a deployer's change is refused
// with 423, or held as an approval in a protected environment; an admin
// of the project passes ?override_freeze=true, which the audit log
// records. Rollouts started by people and image watches wait before each
// batch; the build reconciler deploys a pushed build after the window.

type auditNoteKey struct{}

// withAuditNote lets a handler add to the audit record need() writes.
func withAuditNote(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), auditNoteKey{}, new(string)))
}

func addAuditNote(r *http.Request, note string) {
	if p, ok := r.Context().Value(auditNoteKey{}).(*string); ok {
		*p += "; " + note
	}
}

func auditNote(r *http.Request) string {
	if p, ok := r.Context().Value(auditNoteKey{}).(*string); ok {
		return *p
	}
	return ""
}

// frozenIn is the freeze in force where a change lands (env "" is a
// project-wide env group: any environment).
func (s *Server) frozenIn(project, env string, now time.Time) *app.FreezeState {
	if project == "" {
		return nil
	}
	p, err := s.store.GetProject(project)
	if err != nil || len(p.Freezes) == 0 {
		return nil
	}
	if env == "" {
		return p.FrozenAny(now)
	}
	return p.FrozenAt(env, now)
}

// freezeOf: the freeze a gated request runs into, and where.
func (s *Server) freezeOf(id identity, op string, body []byte, project, env string) (*app.FreezeState, string, string) {
	now := time.Now()
	if op != "rollout" {
		return s.frozenIn(project, env, now), project, env
	}
	var b rolloutBody
	if err := json.Unmarshal(body, &b); err != nil || b.DryRun {
		return nil, "", ""
	}
	b.DryRun = true
	_, preview, _, err := s.newRollout(id, b)
	if err != nil {
		return nil, "", ""
	}
	for _, t := range preview {
		if a, err := s.store.Get(t.ID); err == nil {
			if f := s.frozenIn(a.Project, a.Environment, now); f != nil {
				return f, a.Project, a.Environment
			}
		}
	}
	return nil, "", ""
}

func frozenMsg(f *app.FreezeState, project, env string) string {
	where := "environment " + env + " of " + project
	if env == "" {
		where = "project " + project
	}
	msg := fmt.Sprintf("%s is frozen until %s", where, f.Until.UTC().Format("2006-01-02 15:04 MST"))
	if f.Reason != "" {
		msg += " (" + f.Reason + ")"
	}
	return msg
}

// writeFrozen answers 423 with the window.
func writeFrozen(w http.ResponseWriter, f *app.FreezeState, project, env string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusLocked)
	json.NewEncoder(w).Encode(map[string]any{"frozen": f,
		"error": frozenMsg(f, project, env) + ": deploys wait for the window to end; an admin of the project can override it"})
}

// checkFreeze is the gate's freeze step: true when the request may go on
// (not frozen, overridden by an admin, or to be held as an approval).
func (s *Server) checkFreeze(w http.ResponseWriter, r *http.Request, op string, body []byte, project, env string, protected bool) bool {
	if op == "app.patch" && onlyCounts(body) {
		return true // scaling is not a deploy
	}
	id := who(r)
	f, fp, fe := s.freezeOf(id, op, body, project, env)
	if f == nil {
		return true
	}
	admin := id.roleIn(fp).Allows(auth.Admin)
	switch {
	case admin && r.URL.Query().Get("override_freeze") == "true":
		addAuditNote(r, "freeze override: "+frozenMsg(f, fp, fe))
		return true
	case protected && !admin:
		return true // waits for an approval; approving checks the freeze again
	}
	writeFrozen(w, f, fp, fe)
	return false
}

// rolloutFrozen: a batch of a rollout waits while one of its targets'
// environments is frozen. Platform redeploys (env group changes, which
// passed the gate) and rollouts an admin started with the override go on.
func (s *Server) rolloutFrozen(ro *store.Rollout, batch int) string {
	if ro.Reason != "" || ro.OverrideFreeze {
		return ""
	}
	now := time.Now()
	for _, t := range ro.Targets {
		if t.Batch != batch || t.Status != "pending" {
			continue
		}
		if a, err := s.store.Get(t.ID); err == nil {
			if f := s.frozenIn(a.Project, a.Environment, now); f != nil {
				return "waiting: " + frozenMsg(f, a.Project, a.Environment)
			}
		}
	}
	return ""
}

// overrideFreezeQuery is how an admin of the project goes through a freeze.
const overrideFreezeQuery = "override_freeze=true"

func overridesFreeze(r *http.Request) bool { return r.URL.Query().Get("override_freeze") == "true" }

// freezeNotes: the environments with changes in a plan that are frozen now.
func (s *Server) freezeNotes(pl *plan) []string {
	now := time.Now()
	envs := map[string]bool{}
	for _, c := range pl.Changes {
		switch c.Kind {
		case "app", "addon":
			_, env, _ := splitID(c.ID)
			envs[env] = true
		case "env_group":
			if c.group == nil {
				continue
			}
			envs[c.group.Environment] = true
		}
	}
	var out []string
	for _, env := range slices.Sorted(maps.Keys(envs)) {
		if f := s.frozenIn(pl.Project, env, now); f != nil {
			out = append(out, frozenMsg(f, pl.Project, env)+": its changes are not applied before that, unless an admin of the project overrides the freeze (flotila apply with FLOTILA_OVERRIDE_FREEZE=true)")
		}
	}
	return out
}

// onlyCounts: a PATCH that changes nothing but instance counts of services.
func onlyCounts(body []byte) bool {
	var m map[string]json.RawMessage
	var svcs map[string]map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil || len(m) != 1 || json.Unmarshal(m["services"], &svcs) != nil || len(svcs) == 0 {
		return false
	}
	for _, sv := range svcs {
		if _, ok := sv["count"]; !ok || len(sv) != 1 {
			return false
		}
	}
	return true
}
