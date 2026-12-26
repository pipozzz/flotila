package server

// Scheduled deploys: a change of an app at a time. POST
// /api/apps/{name}/scheduled {"at", "patch" | "redeploy", "note"} stores
// the PATCH body (the same shape as PATCH /api/apps/{name}) or a redeploy
// in flotila/scheduled-deploys/<app>/<id>. A loop under a lease applies
// the due ones through the normal handler chain need() → gate() →
// patchApp, as their creator: the request carries the creator's name and
// their role in the project (the lower of the role when it was scheduled
// and now, for a user account), so approvals, freezes, policies,
// signatures and the audit log apply as if they sent it then.
//
// A change refused by a freeze (423) or a read-only control plane (503)
// stays pending and is retried every minute for up to a week after its
// time; a protected environment holds it as an approval (done, with the
// approval's ID); anything else refused marks it failed. Events
// deploy_scheduled, scheduled_deploy_done and scheduled_deploy_failed are
// read from the records by the notify loop.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

const (
	schedDeployMaxAhead = 30 * 24 * time.Hour
	schedDeployMaxPatch = 32 << 10
	schedDeployLease    = 2 * time.Minute
	schedDeployRetry    = time.Minute
	schedDeployGiveUp   = 7 * 24 * time.Hour  // a frozen one is retried this long after its time
	schedDeployKeep     = 30 * 24 * time.Hour // finished ones are listed this long
	schedDeployMaxNote  = 200
)

// ScheduledDeploys applies due scheduled deploys every interval until ctx
// ends.
func (s *Server) ScheduledDeploys(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("scheduled-deploys", func() { s.scheduledDeploysOnce(time.Now().UTC()) })
		}
	}
}

// schedDeployAction is what the loop does with a scheduled deploy now:
// "" nothing, "run" (it is due, or the replica running it died) or
// "purge" (finished long ago).
func schedDeployAction(d *store.ScheduledDeploy, now time.Time) string {
	switch d.Status {
	case "pending":
		if !now.Before(d.At) && !now.Before(d.LeaseUntil) {
			return "run"
		}
	case "running":
		if !now.Before(d.LeaseUntil) {
			return "run"
		}
	case "done", "failed", "cancelled":
		at := d.Finished
		if at.IsZero() {
			at = d.Created
		}
		if now.Sub(at) > schedDeployKeep {
			return "purge"
		}
	}
	return ""
}

func (s *Server) scheduledDeploysOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeScheduledDeploysLease(replicaID, now, now.Add(2*time.Minute)); err != nil || !held {
		return
	}
	ds, err := s.store.ScheduledDeploys("")
	if err != nil {
		slog.Warn("scheduled deploy: list", "err", err)
		return
	}
	for _, d := range ds {
		switch schedDeployAction(d, now) {
		case "run":
			s.runScheduledDeploy(d, now)
		case "purge":
			s.store.DeleteScheduledDeploy(d)
		}
	}
}

// runScheduledDeploy claims a due scheduled deploy (check-and-set: one
// replica wins) and sends its PATCH as its creator.
func (s *Server) runScheduledDeploy(d *store.ScheduledDeploy, now time.Time) {
	d.Status, d.Owner, d.LeaseUntil = "running", replicaID, now.Add(schedDeployLease)
	d.Attempts++
	if err := s.store.PutScheduledDeploy(d); err != nil {
		return // another replica has it, or it was cancelled
	}
	code, msg, approval, retry := s.sendScheduledDeploy(d)
	d.Owner, d.Code = "", code
	switch {
	case retry && now.Sub(d.At) < schedDeployGiveUp:
		d.Status, d.Waiting, d.LeaseUntil = "pending", msg, now.Add(schedDeployRetry)
	case retry:
		d.Status, d.Finished, d.Error, d.Waiting, d.LeaseUntil = "failed", now, "gave up a week after its time: "+msg, "", time.Time{}
	case code >= 200 && code < 300:
		d.Status, d.Finished, d.Approval, d.Waiting, d.Error, d.LeaseUntil = "done", now, approval, "", "", time.Time{}
	default:
		d.Status, d.Finished, d.Error, d.Waiting, d.LeaseUntil = "failed", now, msg, "", time.Time{}
	}
	if len(d.Error) > 500 {
		d.Error = d.Error[:500]
	}
	if err := s.store.PutScheduledDeploy(d); err != nil {
		slog.Warn("scheduled deploy: record", "app", d.App, "id", d.ID, "err", err)
		return
	}
	slog.Info("scheduled deploy "+d.Status, "app", d.App, "id", d.ID, "code", code)
}

// sendScheduledDeploy runs the PATCH through need() and gate(): its
// status code, error, the approval holding it, and whether to try again
// later (a freeze, a read-only control plane, a store error).
func (s *Server) sendScheduledDeploy(d *store.ScheduledDeploy) (code int, msg, approval string, retry bool) {
	if _, err := s.store.Get(d.App); errors.Is(err, store.ErrNotFound) {
		return 404, "the app is gone", "", false
	} else if err != nil {
		return 503, err.Error(), "", true
	}
	id, err := s.scheduledIdentity(d)
	if err != nil {
		var r retryable
		return 403, err.Error(), "", errors.As(err, &r)
	}
	body := []byte(d.Patch)
	if d.Redeploy {
		body, _ = json.Marshal(map[string]string{"restarted": time.Now().UTC().Format(time.RFC3339Nano)})
	}
	code, out := s.asHook(context.Background(), id, http.MethodPatch, "/api/apps/"+url.PathEscape(d.App), d.App, body,
		s.need(auth.Deployer, s.gate("app.patch", s.patchApp)))
	var v struct {
		Error    string          `json:"error"`
		Code     string          `json:"code"`
		Approval *store.Approval `json:"approval"`
	}
	json.Unmarshal(out, &v)
	if code == http.StatusAccepted && v.Approval != nil {
		approval = v.Approval.ID
	}
	if err := errOf(code, v.Error); err != nil {
		msg = err.Error()
	}
	// A freeze or lockdown ends; an archived project is parked for long,
	// so a deploy scheduled into it fails rather than firing on unarchive.
	return code, msg, approval, code == http.StatusLocked && v.Code != "archived" || code == http.StatusServiceUnavailable
}

// retryable: an error worth trying again (a store read failed).
type retryable struct{ error }

// scheduledIdentity is who a scheduled deploy runs as: its creator, in
// its project only, with the lower of their role there when it was
// scheduled and now (a user account that is gone, disabled or lost the
// role cannot deploy any more).
func (s *Server) scheduledIdentity(d *store.ScheduledDeploy) (identity, error) {
	role := auth.Role(d.Role)
	if d.ByUser {
		u, err := s.store.GetUser(d.By)
		switch {
		case errors.Is(err, store.ErrNotFound) || err == nil && u.Disabled:
			return identity{}, fmt.Errorf("its creator %s is no longer an active user", d.By)
		case err != nil:
			return identity{}, retryable{err}
		}
		role = auth.Min(role, s.identityFor(u, "scheduled", nil).roleIn(d.Project))
	}
	if !role.Allows(auth.Deployer) {
		return identity{}, fmt.Errorf("%s can no longer deploy in project %s", d.By, d.Project)
	}
	projects := []string{d.Project}
	return identity{Name: d.By, Role: role, Via: "scheduled deploy " + d.ID, Projects: projects, base: role, baseIn: projects}, nil
}

// scheduledDeployEvents: scheduled deploys created, done or failed since
// from.
func (s *Server) scheduledDeployEvents(from time.Time) []event {
	ds, err := s.store.ScheduledDeploys("")
	if err != nil {
		return nil
	}
	var out []event
	for _, d := range ds {
		key := "scheduled/" + d.App + "/" + d.ID
		if !d.Created.Before(from) {
			out = append(out, event{Key: key + "/created", Event: "deploy_scheduled", Name: d.App, Project: d.Project, Time: d.Created,
				Detail: fmt.Sprintf("%s scheduled %s for %s%s", d.By, d.Summary, d.At.Format(time.RFC3339), noteOf(d.Note))})
		}
		if d.Finished.Before(from) {
			continue
		}
		switch d.Status {
		case "done":
			detail := fmt.Sprintf("scheduled deploy %s applied: %s", d.ID, d.Summary)
			if d.Approval != "" {
				detail = fmt.Sprintf("scheduled deploy %s (%s) waits for approval %s", d.ID, d.Summary, d.Approval)
			}
			out = append(out, event{Key: key + "/done", Event: "scheduled_deploy_done", Name: d.App, Project: d.Project, Time: d.Finished, Detail: detail, subject: d.By})
		case "failed":
			out = append(out, event{Key: key + "/failed", Event: "scheduled_deploy_failed", Name: d.App, Project: d.Project, Time: d.Finished, subject: d.By,
				Detail: fmt.Sprintf("scheduled deploy %s (%s) failed: %s", d.ID, d.Summary, d.Error)})
		}
	}
	return out
}

func noteOf(n string) string {
	if n == "" {
		return ""
	}
	return " (" + n + ")"
}

// summarizePatch describes a PATCH body without env values or file
// contents.
func summarizePatch(patch map[string]any) string {
	keys := slices.Sorted(maps.Keys(patch))
	var parts []string
	for _, k := range keys {
		v := patch[k]
		switch k {
		case "image":
			parts = append(parts, fmt.Sprintf("image %v", v))
		case "env":
			m, _ := v.(map[string]any)
			var set, removed []string
			for ek, ev := range m {
				if ev == nil {
					removed = append(removed, ek)
				} else {
					set = append(set, ek)
				}
			}
			sort.Strings(set)
			sort.Strings(removed)
			p := "env"
			if len(set) > 0 {
				p += " " + strings.Join(set, ", ")
			}
			if len(removed) > 0 {
				p += " (removed " + strings.Join(removed, ", ") + ")"
			}
			parts = append(parts, p)
		case "env_restore":
			parts = append(parts, fmt.Sprintf("env of version %v", v))
		case "env_import":
			parts = append(parts, "env from a .env file")
		case "services", "cron":
			if m, ok := v.(map[string]any); ok {
				parts = append(parts, k+" "+strings.Join(slices.Sorted(maps.Keys(m)), ", "))
			} else {
				parts = append(parts, k)
			}
		case "restarted":
			parts = append(parts, "redeploy")
		default:
			parts = append(parts, k)
		}
	}
	out := strings.Join(parts, "; ")
	if len(out) > 300 {
		out = out[:297] + "..."
	}
	return out
}

// ---------- API ----------

// listScheduledDeploys: GET /api/apps/{name}/scheduled (by time; the
// patch itself is never returned).
func (s *Server) listScheduledDeploys(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	ds, err := s.store.ScheduledDeploys(a.ID)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, ds)
}

// createScheduledDeploy: POST /api/apps/{name}/scheduled {"at": RFC 3339,
// "patch": {...} | "redeploy": true, "note": "..."}.
func (s *Server) createScheduledDeploy(w http.ResponseWriter, r *http.Request) {
	a, ok := s.loadApp(w, r.PathValue("name"))
	if !ok {
		return
	}
	var b struct {
		At       string          `json:"at"`
		Patch    json.RawMessage `json:"patch"`
		Redeploy bool            `json:"redeploy"`
		Note     string          `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, schedDeployMaxPatch+4096)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	now := time.Now().UTC()
	at, err := time.Parse(time.RFC3339, b.At)
	switch {
	case err != nil:
		httpErr(w, 422, errors.New("at: an RFC 3339 time such as 2026-12-24T02:00:00Z"))
		return
	case !at.After(now):
		httpErr(w, 422, errors.New("at: a time in the future"))
		return
	case at.Sub(now) > schedDeployMaxAhead:
		httpErr(w, 422, errors.New("at: at most 30 days ahead"))
		return
	}
	b.Note = strings.TrimSpace(b.Note)
	if len(b.Note) > schedDeployMaxNote || strings.ContainsAny(b.Note, "\r\n") {
		httpErr(w, 422, errors.New("note: one line, at most 200 characters"))
		return
	}
	hasPatch := len(b.Patch) > 0 && string(b.Patch) != "null"
	d := &store.ScheduledDeploy{ID: randomHex(4), App: a.ID, Project: a.Project, Environment: a.Environment, At: at.UTC().Truncate(time.Second),
		Note: b.Note, Created: now, Status: "pending"}
	switch {
	case hasPatch == b.Redeploy:
		httpErr(w, 422, errors.New("patch (a PATCH body) or redeploy: one of them"))
		return
	case b.Redeploy:
		d.Redeploy, d.Summary = true, "redeploy"
	default:
		patch, err := checkScheduledPatch(a, b.Patch)
		if err != nil {
			httpErr(w, 422, err)
			return
		}
		d.Patch, d.Summary = string(b.Patch), summarizePatch(patch)
	}
	id := who(r)
	d.By, d.Role = id.Name, string(id.roleIn(a.Project))
	d.ByUser = strings.HasPrefix(id.Via, "session") || strings.HasPrefix(id.Via, "token")
	ds, err := s.store.ScheduledDeploys(a.ID)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	pending := 0
	for _, o := range ds {
		if o.Status == "pending" || o.Status == "running" {
			pending++
		}
	}
	if pending >= store.ScheduledDeploysMax {
		httpErr(w, 422, fmt.Errorf("an app takes at most %d pending scheduled deploys", store.ScheduledDeploysMax))
		return
	}
	if err := s.store.PutScheduledDeploy(d); err != nil {
		httpErr(w, 502, err)
		return
	}
	addAuditNote(r, "scheduled deploy "+d.ID+" at "+d.At.Format(time.RFC3339)+": "+d.Summary)
	writeJSONCode(w, http.StatusCreated, d)
}

// checkScheduledPatch: the patch is a JSON object a PATCH would take
// (the address cannot change; the merged app must decode). What the app
// looks like when it runs is checked then, by the PATCH itself.
func checkScheduledPatch(a *app.App, raw json.RawMessage) (map[string]any, error) {
	if len(raw) > schedDeployMaxPatch {
		return nil, fmt.Errorf("patch: at most %d KiB", schedDeployMaxPatch>>10)
	}
	var patch map[string]any
	if err := json.Unmarshal(raw, &patch); err != nil || patch == nil {
		return nil, errors.New("patch: a JSON object, the body of PATCH /api/apps/{id}")
	}
	if len(patch) == 0 {
		return nil, errors.New("patch: empty (redeploy: true redeploys)")
	}
	for _, k := range []string{"id", "name", "project", "environment"} {
		if _, ok := patch[k]; ok {
			return nil, fmt.Errorf("patch: %s is part of the address and cannot change", k)
		}
	}
	_, restore := patch["env_restore"]
	_, imp := patch["env_import"]
	if restore || imp {
		return patch, nil // resolved against the env when it runs
	}
	body, err := mergedApp(a, patch)
	if err != nil {
		return nil, err
	}
	var merged app.App
	if err := json.Unmarshal(body, &merged); err != nil {
		return nil, fmt.Errorf("patch: %w", err)
	}
	return patch, nil
}

// cancelScheduledDeploy: DELETE /api/apps/{name}/scheduled/{id}: a
// pending one is cancelled (and kept in the list), a finished one is
// removed from it.
func (s *Server) cancelScheduledDeploy(w http.ResponseWriter, r *http.Request) {
	d, err := s.store.GetScheduledDeploy(r.PathValue("name"), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, errors.New("no such scheduled deploy"))
		return
	} else if err != nil {
		httpErr(w, 502, err)
		return
	}
	switch d.Status {
	case "running":
		httpErr(w, 409, errors.New("it is running now"))
	case "pending":
		d.Status, d.Finished, d.CancelledBy, d.Waiting = "cancelled", time.Now().UTC(), who(r).Name, ""
		if err := s.store.PutScheduledDeploy(d); err != nil {
			httpErr(w, 409, fmt.Errorf("it changed meanwhile; try again: %w", err))
			return
		}
		addAuditNote(r, "cancelled scheduled deploy "+d.ID)
		writeJSON(w, d)
	default:
		if err := s.store.DeleteScheduledDeploy(d); err != nil {
			httpErr(w, 502, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
