package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/store"
)

// Change sets in the audit log (#827): for writes of the records below,
// need() reads the record before the handler runs and again after it
// succeeded, flattens both like the deploy diff (paths, lists of named
// items by name) and keeps what differs with the audit event. Secret
// values never: env values, passwords, tokens, hashes and file contents
// only say that they changed. A write answered 202 (held for an approval)
// changed nothing yet; its replay (approvals.go, adminapproval.go) is
// audited with its own change set.

// auditSnap reads what a request changes, as JSON-like data (nil: there is
// none, e.g. before a create).
type auditSnap func(s *Server, r *http.Request) (any, error)

// auditDiffRoutes: ServeMux pattern → how to read the record it writes.
var auditDiffRoutes = map[string]auditSnap{
	"PUT /api/apps/{name}":           snapApp,
	"PATCH /api/apps/{name}":         snapApp,
	"DELETE /api/apps/{name}":        snapApp,
	"POST /api/apps/{name}/pause":    snapApp,
	"POST /api/apps/{name}/resume":   snapApp,
	"PUT /api/addons/{name}":         snapDB,
	"DELETE /api/addons/{name}":      snapDB,
	"PUT /api/projects/{project}":    snapProject,
	"DELETE /api/projects/{project}": snapProject,

	"PUT /api/projects/{project}/env-groups/{group}":    snapEnvGroup,
	"PATCH /api/projects/{project}/env-groups/{group}":  snapEnvGroup,
	"DELETE /api/projects/{project}/env-groups/{group}": snapEnvGroup,

	"PUT /api/alerts/rules/{name}":    snapAlertRule,
	"DELETE /api/alerts/rules/{name}": snapAlertRule,
	"PUT /api/users/{name}":           snapUser,
	"DELETE /api/users/{name}":        snapUser,
	"PUT /api/teams/{team}":           snapTeam,
	"DELETE /api/teams/{team}":        snapTeam,

	// Settings records: read through their own GET handler (which never
	// returns secrets), without what it adds that is not a setting.
	"PUT /api/policies":                  snapGet((*Server).getGlobalPolicies),
	"PUT /api/sessions/policy":           snapGet((*Server).getSessionPolicy),
	"PUT /api/rate-limits":               snapGet((*Server).getRateLimits, "defaults", "recent", "custom"),
	"PUT /api/hardening":                 snapGet((*Server).getHardening, "admins", "admin_domain", "edge_enforces", "your_address", "dev", "open_paths", "outbound_classes"),
	"PUT /api/two-factor/policy":         snapGet((*Server).getTwoFactorPolicy),
	"PUT /api/password-policy":           snapGet((*Server).getPasswordPolicy),
	"PUT /api/tokens/settings":           snapGet((*Server).getTokenSettings),
	"PUT /api/dormancy/policy":           snapGet((*Server).getDormancyPolicy, "checked", "actions"),
	"PUT /api/admin-approval":            snapGet((*Server).getAdminApprovalSettings, "available", "admins", "suspended", "pending"),
	"PUT /api/oncall/settings":           snapGet((*Server).getOncallSettings, "ack_base"),
	"PUT /api/recordings/settings":       snapGet((*Server).getRecordingSettings),
	"PUT /api/domain-settings":           snapGet((*Server).getDomainSettings),
	"PUT /api/security/anomalies/policy": snapGet((*Server).getAnomalyPolicy, "detectors"),
	"PUT /api/backups/repository":        snapGet((*Server).getBackupRepo, "snapshots", "snapshots_encrypted", "backups", "test"),
	"PUT /api/scanning":                  snapGet((*Server).getScanning, "default_image", "job", "scanning", "started", "requested"),
	"PUT /api/crowdsec":                  snapCrowdSec,
	"PUT /api/pricing":                   snapGet((*Server).getPricing),
	"DELETE /api/pricing":                snapGet((*Server).getPricing),
}

// snapCrowdSec: the setting without how it runs (the GET asks the Local API).
func snapCrowdSec(s *Server, r *http.Request) (any, error) {
	c, err := s.store.GetCrowdSec()
	if errors.Is(err, store.ErrNotFound) {
		return &store.CrowdSec{Community: true}, nil
	}
	return c, err
}

func snapApp(s *Server, r *http.Request) (any, error) {
	a, err := s.store.GetFresh(r.PathValue("name"))
	if err != nil {
		return nil, err
	}
	return deploySpec(a), nil // env and file contents as hashes, token out
}

func snapDB(s *Server, r *http.Request) (any, error) {
	d, err := s.store.GetDBFresh(r.PathValue("name"))
	if err != nil {
		return nil, err
	}
	return d, nil
}

func snapProject(s *Server, r *http.Request) (any, error) {
	return s.store.GetProject(r.PathValue("project"))
}

func snapEnvGroup(s *Server, r *http.Request) (any, error) {
	g, err := s.store.GetEnvGroup(r.PathValue("project"), r.URL.Query().Get("environment"), r.PathValue("group"))
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for k, v := range g.Env {
		env[k] = valueHash(v)
	}
	return map[string]any{"description": g.Description, "env": env}, nil
}

func snapAlertRule(s *Server, r *http.Request) (any, error) {
	return s.store.GetAlertRuleFresh(r.PathValue("name"))
}

func snapUser(s *Server, r *http.Request) (any, error) {
	u, err := s.store.GetUser(r.PathValue("name"))
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(u)
	var m map[string]any
	json.Unmarshal(b, &m)
	// Bookkeeping, not settings. The password hash, TOTP secrets and
	// recovery codes stay: their paths are secret (only "changed").
	for _, k := range []string{"gen", "created", "totp_last", "sso_subject", "sso_groups", "weak_password", "scim_external"} {
		delete(m, k)
	}
	return m, nil
}

func snapTeam(s *Server, r *http.Request) (any, error) {
	ts, err := s.store.ListTeamsFresh()
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		if t.Name == r.PathValue("team") {
			return t, nil
		}
	}
	return nil, store.ErrNotFound
}

// snapGet reads a settings record through its GET handler, as the caller,
// without the fields named in drop.
func snapGet(h func(*Server, http.ResponseWriter, *http.Request), drop ...string) auditSnap {
	return func(s *Server, r *http.Request) (any, error) {
		req := httptest.NewRequestWithContext(withInternal(r.Context()), http.MethodGet, r.URL.Path, nil)
		rec := httptest.NewRecorder()
		h(s, rec, req)
		if rec.Code != http.StatusOK {
			return nil, fmt.Errorf("read %s: %d", r.URL.Path, rec.Code)
		}
		var m map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			return nil, err
		}
		for _, k := range drop {
			delete(m, k)
		}
		return m, nil
	}
}

// auditDiff is a write's record as it was before the handler ran.
type auditDiff struct {
	snap   auditSnap
	before map[string]string
	ok     bool // the record could be read (absent counts)
}

// beginAuditDiff reads the record a covered write changes (nil: not
// covered, or it could not be read).
func (s *Server) beginAuditDiff(r *http.Request) *auditDiff {
	snap := auditDiffRoutes[r.Pattern]
	if snap == nil {
		return nil
	}
	before, ok := flatSnap(snap(s, r))
	if !ok {
		return nil
	}
	return &auditDiff{snap: snap, before: before, ok: true}
}

// finish reads the record again and lists what differs. A deleted record
// is one change; a created one lists what it was created with.
func (d *auditDiff) finish(s *Server, r *http.Request, status int) []store.Change {
	if d == nil || status >= 300 || status == http.StatusAccepted {
		return nil
	}
	after, ok := flatSnap(d.snap(s, r))
	if !ok {
		return nil
	}
	if after == nil {
		if d.before == nil {
			return nil
		}
		return []store.Change{{Path: "(record)", Kind: "removed"}}
	}
	return flatChanges(d.before, after)
}

// flatSnap flattens a snapshot (nil map: the record does not exist).
func flatSnap(v any, err error) (map[string]string, bool) {
	if errors.Is(err, store.ErrNotFound) {
		return nil, true
	}
	if err != nil || v == nil {
		return nil, err == nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var m any
	if json.Unmarshal(b, &m) != nil {
		return nil, false
	}
	if m == nil {
		return nil, true // a typed nil pointer
	}
	m = hideSecrets(m, false)
	out := map[string]string{}
	flatten("", m, out)
	return out, true
}

// hideSecrets replaces the values of fields named like a secret (and
// every header value) with a hash before flattening: a list of unnamed
// items is flattened as one JSON value whose inner fields secretPath
// never sees (basic auth's password hashes). The hash only tells that
// the value changed and is never shown (the path is secret).
func hideSecrets(v any, secret bool) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = hideSecrets(e, secret || k == "headers" || secretPathRe.MatchString(k))
		}
		return x
	case []any:
		for i, e := range x {
			x[i] = hideSecrets(e, secret)
		}
		return x
	case nil:
		return nil
	}
	if !secret {
		return v
	}
	b, _ := json.Marshal(v)
	return secretMark + valueHash(string(b)) + ")"
}

// secretMark starts a hidden value; a flattened value that holds one is
// shown only as changed.
const secretMark = "(secret "

// secretPathRe: settings whose values are never shown, by the last part
// of their path.
var secretPathRe = regexp.MustCompile(`(?i)(pass(word|wd)?|secret|token|hash|totp|recovery|private|credential|api_?key|sha256|content|cookie|signature)`)

// secretPath: an env value (an app's, a service's, a group's) or a field
// named like a secret.
func secretPath(p string) bool {
	if strings.HasPrefix(p, "env.") || strings.Contains(p, "].env.") || strings.Contains(p, "headers") {
		return true
	}
	last := p
	if i := strings.LastIndexAny(p, ".]"); i >= 0 {
		last = p[i+1:]
	}
	if last == "" { // a list item by name: services[web]
		return false
	}
	return secretPathRe.MatchString(last)
}

// flatChanges lists the paths that differ, sorted; secret values only as
// "(set)" or "(changed)".
func flatChanges(before, after map[string]string) []store.Change {
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	var out []store.Change
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		o, inOld := before[k]
		n, inNew := after[k]
		c := store.Change{Path: k}
		switch {
		case !inOld:
			c.Kind, c.To = "added", n
		case !inNew:
			c.Kind, c.From = "removed", o
		case o != n:
			c.Kind, c.From, c.To = "changed", o, n
		default:
			continue
		}
		if secretPath(k) || strings.Contains(o, secretMark) || strings.Contains(n, secretMark) {
			c.From, c.To = "", ""
			switch c.Kind {
			case "added":
				c.To = "(set)"
			case "changed":
				c.To = "(changed)"
			}
		}
		out = append(out, c)
	}
	return out
}

// changeMatches: whether an event changed a path containing field.
func changeMatches(e *store.Event, field string) bool {
	field = strings.ToLower(field)
	for _, c := range e.Changes {
		if strings.Contains(strings.ToLower(c.Path), field) {
			return true
		}
	}
	return false
}
