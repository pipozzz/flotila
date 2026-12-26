package server

// Scheduled secret rotation (#863): a project's secrets.auto_rotate rules
// (app/autorotate.go) name env keys of its apps that get a new generated
// value every few days. A loop under a lease looks at every key a rule
// covers: once it has not changed for the rule's every_days (its last
// change from the env history's key times, or the loop's own last
// rotation), it sends the same request as POST /api/apps/{id}/env/rotate
// (a gated PATCH env_rotate, envrotate.go) in-process as
// rotation:<project>, a deployer of the project: a protected environment
// holds it as an approval, a freeze, a lockdown or an archived project
// holds it (423, tried again on the next pass), any other failure is
// retried hourly and raises secret_rotation_failed once. Keys whose value
// cannot be generated again (references, sealed and external secrets,
// keys and certificates, a provider's credentials without a format) are
// skipped with the reason. What the loop did per app and key is kept in
// flotila/secret-rotations/<project>; never a value.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

const (
	secretRotationLease = 5 * time.Minute
	// secretRotationRetry: a failed rotation is tried again after this.
	secretRotationRetry = time.Hour
)

// SecretRotations runs scheduled rotations every interval until ctx ends.
func (s *Server) SecretRotations(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.loopRun("secret-rotations", func() { s.secretRotationsOnce(time.Now().UTC()) })
		}
	}
}

// secretRotationsOnce rotates every project's due keys once, as of now
// (tests pass a later time instead of waiting days).
func (s *Server) secretRotationsOnce(now time.Time) {
	if s.writable() != nil {
		return
	}
	if held, err := s.store.TakeSecretRotationsLease(replicaID, time.Now(), time.Now().Add(secretRotationLease)); err != nil || !held {
		return
	}
	ps, err := s.store.ListProjects()
	if err != nil {
		slog.Warn("secret rotations: projects", "err", err)
		return
	}
	for _, p := range ps {
		if p.Secrets == nil || len(p.Secrets.AutoRotate) == 0 {
			continue
		}
		if err := s.runSecretRotations(p, now); err != nil {
			slog.Warn("secret rotations", "project", p.Name, "err", err)
		}
	}
}

// ---------- the plan: which keys rotate when ----------

// rotationItem is one env key of one app a rule covers; never its value.
type rotationItem struct {
	App         string `json:"app"` // the app's ID
	Environment string `json:"environment"`
	Name        string `json:"name"`
	Key         string `json:"key"` // flat: "<service>:KEY" for a service's own
	Rule        int    `json:"rule"`
	EveryDays   int    `json:"every_days"`
	Format      string `json:"format,omitempty"`
	// Changed: the key's last change (Estimated: at least that old).
	Changed   time.Time `json:"changed,omitzero"`
	Estimated bool      `json:"estimated,omitempty"`
	// Next: when it rotates (zero: skipped or waiting for an approval).
	Next time.Time `json:"next,omitzero"`
	Due  bool      `json:"due"`
	// Skip: why it never rotates by the schedule.
	Skip string `json:"skip,omitempty"`
	// What the loop last did (store.SecretRotation).
	Last     time.Time `json:"last,omitzero"`
	Status   string    `json:"status,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Approval string    `json:"approval,omitempty"`
}

// rotationPlan: every key of the project's apps (only: one app's ID) a
// rule covers, sorted by app and key.
func (s *Server) rotationPlan(p *app.Project, st *store.SecretRotationState, now time.Time, only string) ([]rotationItem, error) {
	out := []rotationItem{}
	pol := p.Secrets
	if pol == nil || len(pol.AutoRotate) == 0 {
		return out, nil
	}
	var ids []string
	if only != "" {
		ids = []string{only}
	} else {
		all, err := s.store.List()
		if err != nil {
			return nil, err
		}
		for _, id := range all {
			if inProject(p.Name, id) {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
	}
	for _, id := range ids {
		a, err := s.store.Get(id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		flat := app.FlatEnv(a.Env, a.ServiceEnv())
		if len(flat) == 0 {
			continue
		}
		var changes map[string]store.EnvKeyChange
		for _, k := range slices.Sorted(maps.Keys(flat)) {
			svc, bare := app.SplitServiceEnvKey(k)
			idx, rule := pol.RotateRule(a.Environment, bare)
			if rule == nil {
				continue
			}
			if changes == nil {
				if changes, err = s.store.EnvKeyChanges(id); err != nil {
					return nil, err
				}
			}
			c := changes[k]
			it := rotationItem{App: id, Environment: a.Environment, Name: a.Name, Key: k, Rule: idx, EveryDays: rule.EveryDays,
				Format: rule.Format, Changed: c.Time, Estimated: c.Estimated, Skip: a.RotateSkip(svc, bare, flat[k], rule.Format)}
			var last, retry time.Time
			if rec := st.Items[store.RotationKey(id, k)]; rec != nil {
				it.Last, it.Status, it.Reason, it.Approval = rec.Last, rec.Status, rec.Reason, rec.Approval
				last = rec.Last
				if rec.Status == "failed" {
					retry = rec.Retry
				}
			}
			if it.Skip == "" && it.Status != "pending_approval" {
				it.Next = app.NextRotation(c.Time, last, retry, rule.EveryDays)
				it.Due = !now.Before(it.Next)
			}
			out = append(out, it)
		}
	}
	return out, nil
}

// ---------- the loop ----------

// rotationIdentity: scheduled rotations run as a deployer of the project.
func rotationIdentity(project string) identity {
	ps := []string{project}
	return identity{Name: "rotation:" + project, Role: auth.Deployer, Via: "rotation", Projects: ps, base: auth.Deployer, baseIn: ps}
}

// rotateAs sends POST /api/apps/{id}/env/rotate as the project's rotation
// identity through need(), as a person's request would go.
func (s *Server) rotateAs(project, appID string, in rotateBody) (int, map[string]any) {
	body, _ := json.Marshal(in)
	path := "/api/apps/" + url.PathEscape(appID) + "/env/rotate"
	req := httptest.NewRequestWithContext(context.WithValue(context.Background(), hookIDKey{}, rotationIdentity(project)), http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("name", appID)
	rec := httptest.NewRecorder()
	s.need(auth.Deployer, s.rotateAppEnv)(rec, req)
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// runSecretRotations settles approvals the loop asked for, then rotates
// the project's due keys (one request per app, service and format).
func (s *Server) runSecretRotations(p *app.Project, now time.Time) error {
	st, err := s.store.GetSecretRotations(p.Name)
	if err != nil {
		return err
	}
	if st.Items == nil {
		st.Items = map[string]*store.SecretRotation{}
	}
	stamp := time.Now().UTC() // recorded times: the clock, even when now is a test's
	set := func(rec *store.SecretRotation, status, reason string) {
		if rec.Status != status {
			rec.Since = stamp
		}
		rec.Status, rec.Reason = status, clipReason(reason)
	}
	// Approvals asked for earlier: applied, declined, expired or failed.
	for _, rec := range st.Items {
		if rec.Status != "pending_approval" {
			continue
		}
		if rec.Approval == "" { // no approval to follow: ask again
			set(rec, "", "")
			continue
		}
		ap, _, err := s.store.GetApproval(rec.Approval)
		switch {
		case errors.Is(err, store.ErrNotFound):
			set(rec, "", "")
			rec.Approval = ""
		case err != nil:
			continue
		case ap.Status == store.ApprovalApproved:
			set(rec, "rotated", "")
			rec.Last, rec.Approval, rec.Retry, rec.FailedSince = cmp.Or(ap.Decided, stamp), "", time.Time{}, time.Time{}
		case ap.Status == store.ApprovalRejected:
			// Declined: not asked again until the next period.
			set(rec, "", "the approval was declined: asked again after the next period")
			rec.Last, rec.Approval = stamp, ""
		case ap.Status == store.ApprovalFailed:
			set(rec, "failed", "applying the approved rotation failed: "+ap.Error)
			rec.Approval, rec.Retry = "", stamp.Add(secretRotationRetry)
			if rec.FailedSince.IsZero() {
				rec.FailedSince = stamp
			}
		case ap.Status == store.ApprovalExpired || (ap.Status == store.ApprovalPending && stamp.Sub(ap.Requested) >= approvalTTL):
			// Expired: like a declined one, asked again after the next period.
			set(rec, "", "the approval expired: asked again after the next period")
			rec.Last, rec.Approval = stamp, ""
		}
	}
	plan, err := s.rotationPlan(p, st, now, "")
	if err != nil {
		return err
	}
	live := map[string]bool{}
	type group struct {
		app, service, format string
		keys                 []string // bare
		flat                 []string
	}
	var groups []*group
	byKey := map[string]*group{}
	for _, it := range plan {
		k := store.RotationKey(it.App, it.Key)
		live[k] = true
		if !it.Due {
			continue
		}
		svc, bare := app.SplitServiceEnvKey(it.Key)
		gk := it.App + "\x00" + svc + "\x00" + it.Format
		g := byKey[gk]
		if g == nil {
			g = &group{app: it.App, service: svc, format: it.Format}
			byKey[gk] = g
			groups = append(groups, g)
		}
		g.keys, g.flat = append(g.keys, bare), append(g.flat, it.Key)
	}
	locked := s.lockedFor(p.Name)
	for _, g := range groups {
		recs := make([]*store.SecretRotation, len(g.flat))
		for i, fk := range g.flat {
			k := store.RotationKey(g.app, fk)
			if st.Items[k] == nil {
				st.Items[k] = &store.SecretRotation{App: g.app, Key: fk}
			}
			recs[i] = st.Items[k]
		}
		each := func(f func(*store.SecretRotation)) {
			for _, r := range recs {
				f(r)
			}
		}
		if locked != "" {
			each(func(r *store.SecretRotation) { set(r, "held", locked) })
			continue
		}
		// A deploy freeze: held without a request (each one is audited).
		env := ""
		if parts := strings.SplitN(g.app, app.Sep, 3); len(parts) == 3 {
			env = parts[1]
		}
		if f := s.frozenIn(p.Name, env, stamp); f != nil && env != "" {
			why := "deploy freeze until " + f.Until.UTC().Format(time.RFC3339)
			if f.Reason != "" {
				why += ": " + f.Reason
			}
			each(func(r *store.SecretRotation) { set(r, "held", why) })
			continue
		}
		code, out := s.rotateAs(p.Name, g.app, rotateBody{Keys: g.keys, Service: g.service, Format: g.format})
		msg, _ := out["error"].(string)
		switch {
		case code == http.StatusOK:
			each(func(r *store.SecretRotation) {
				set(r, "rotated", "")
				r.Last, r.Retry, r.FailedSince, r.Approval = stamp, time.Time{}, time.Time{}, ""
			})
		case code == http.StatusAccepted:
			id := ""
			if ap, ok := out["approval"].(map[string]any); ok {
				id, _ = ap["id"].(string)
			}
			if id == "" {
				each(func(r *store.SecretRotation) {
					set(r, "failed", "held for an approval, but its ID was not returned")
					r.Retry = stamp.Add(secretRotationRetry)
					if r.FailedSince.IsZero() {
						r.FailedSince = stamp
					}
				})
				break
			}
			each(func(r *store.SecretRotation) {
				set(r, "pending_approval", "waits for approval "+id)
				r.Approval = id
			})
		case code == http.StatusLocked:
			each(func(r *store.SecretRotation) { set(r, "held", cmp.Or(msg, "held")) })
		default:
			each(func(r *store.SecretRotation) {
				set(r, "failed", cmp.Or(msg, fmt.Sprintf("the rotation answered %d", code)))
				r.Retry = stamp.Add(secretRotationRetry)
				if r.FailedSince.IsZero() {
					r.FailedSince = stamp
				}
			})
		}
		slog.Info("secret rotation", "project", p.Name, "app", g.app, "keys", strings.Join(g.flat, ","), "code", code, "error", msg)
	}
	for k := range st.Items {
		if !live[k] {
			delete(st.Items, k) // the key or the rule is gone
		}
	}
	st.Checked = stamp
	return s.store.PutSecretRotations(st)
}

// secretRotationEvents: secret_rotation_failed once per run of failures
// of a key.
func (s *Server) secretRotationEvents(from time.Time) []event {
	states, err := s.store.SecretRotationStates()
	if err != nil {
		return nil
	}
	var out []event
	for _, st := range states {
		for _, k := range slices.Sorted(maps.Keys(st.Items)) {
			r := st.Items[k]
			if r.Status != "failed" || r.FailedSince.IsZero() || r.FailedSince.Before(from) {
				continue
			}
			out = append(out, event{Key: fmt.Sprintf("secret-rotation/%s/%s/%d", st.Project, k, r.FailedSince.UnixNano()),
				Event: "secret_rotation_failed", Name: r.App, Project: st.Project, Time: r.FailedSince,
				Detail: fmt.Sprintf("the scheduled rotation of %s failed (tried again hourly): %s", r.Key, r.Reason)})
		}
	}
	return out
}

// ---------- API ----------

// rotationPreview is GET /api/projects/{project}/secret-rotations.
type rotationPreview struct {
	Project string               `json:"project"`
	Rules   []app.AutoRotateRule `json:"rules"`
	Checked time.Time            `json:"checked,omitzero"`
	Items   []rotationItem       `json:"items"`
	Counts  map[string]int       `json:"counts"` // due, scheduled, skipped, pending_approval, held, failed
}

// getSecretRotations: what the project's rules rotate and when.
func (s *Server) getSecretRotations(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	st, err := s.store.GetSecretRotations(p.Name)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	items, err := s.rotationPlan(p, st, time.Now().UTC(), "")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := rotationPreview{Project: p.Name, Rules: []app.AutoRotateRule{}, Checked: st.Checked, Items: items,
		Counts: map[string]int{"due": 0, "scheduled": 0, "skipped": 0, "pending_approval": 0, "held": 0, "failed": 0}}
	if p.Secrets != nil && p.Secrets.AutoRotate != nil {
		out.Rules = p.Secrets.AutoRotate
	}
	for _, it := range items {
		switch {
		case it.Skip != "":
			out.Counts["skipped"]++
		case it.Status == "pending_approval" || it.Status == "held" || it.Status == "failed":
			out.Counts[it.Status]++
		case it.Due:
			out.Counts["due"]++
		default:
			out.Counts["scheduled"]++
		}
	}
	writeJSON(w, out)
}

// nextRotations: an app's keys by flat key with their next scheduled
// rotation or why they are skipped (env/ages, stale secrets).
func (s *Server) nextRotations(p *app.Project, appID string) map[string]rotationItem {
	if p == nil || p.Secrets == nil || len(p.Secrets.AutoRotate) == 0 {
		return nil
	}
	st, err := s.store.GetSecretRotations(p.Name)
	if err != nil {
		return nil
	}
	items, err := s.rotationPlan(p, st, time.Now().UTC(), appID)
	if err != nil {
		return nil
	}
	out := map[string]rotationItem{}
	for _, it := range items {
		out[it.Key] = it
	}
	return out
}

// ---------- digest ----------

// digestRotations sums up the rotation schedule's period.
type digestRotations struct {
	Rotated int      `json:"rotated"` // keys rotated on schedule in the period
	Waiting int      `json:"waiting"` // waiting for an approval or held
	Failed  []string `json:"failed"`  // "<p/e/app> KEY" failing now
}

// digestSecretRotations: nil when nothing happened and nothing waits.
func digestSecretRotations(st *store.SecretRotationState, from, to time.Time) *digestRotations {
	out := &digestRotations{Failed: []string{}}
	for _, k := range slices.Sorted(maps.Keys(st.Items)) {
		r := st.Items[k]
		if !r.Last.IsZero() && !r.Last.Before(from) && r.Last.Before(to) {
			out.Rotated++
		}
		switch r.Status {
		case "pending_approval", "held":
			out.Waiting++
		case "failed":
			out.Failed = append(out.Failed, strings.ReplaceAll(r.App, app.Sep, "/")+" "+r.Key)
		}
	}
	if out.Rotated == 0 && out.Waiting == 0 && len(out.Failed) == 0 {
		return nil
	}
	return out
}
