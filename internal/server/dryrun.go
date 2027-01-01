package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
)

// Review before saving (#744): PUT and PATCH /api/apps/{name}?dry_run=true
// run the request through the gate and putApp like a save, every check
// included, and stop before the first write: the answer says what the save
// would change (the deploy diff's settings, env keys without values), what
// happens to the instances (a Nomad plan of the job the save would
// register), the warnings, and whether an approval or a freeze stands in
// the way. Nothing is stored, registered, built, held or audited.

// dryRunRoutes are the routes whose handlers honour ?dry_run=true: only
// these pass the read-only guard and skip the audit log as dry runs.
var dryRunRoutes = map[string]bool{
	"PUT /api/apps/{name}":               true,
	"PATCH /api/apps/{name}":             true,
	"POST /api/apps/{name}/env/rotate":   true, // = PATCH env_rotate (envrotate.go)
	"POST /api/autoscaling/{name}/check": true,
	"POST /api/watches/{name}/check":     true,
	// Impact previews of deletes (deleteimpact.go).
	"DELETE /api/apps/{name}":                           true,
	"DELETE /api/addons/{name}":                         true,
	"DELETE /api/projects/{project}":                    true,
	"DELETE /api/projects/{project}/environments/{env}": true,
}

func isDryRun(r *http.Request) bool {
	return r.URL.Query().Get("dry_run") == "true" && dryRunRoutes[r.Pattern]
}

type dryRunKey struct{}

// dryGate is what the gate found for a dry run.
type dryGate struct {
	Approval *dryApproval `json:"approval,omitempty"`
	Freeze   *dryFreeze   `json:"freeze,omitempty"`
}

// dryApproval: the save would wait for approvals in a protected environment.
type dryApproval struct {
	Environment string `json:"environment"`
	Required    int    `json:"required"`
	Message     string `json:"message"`
}

// dryFreeze: a deploy freeze is in force where the app lives. Blocks: the
// save would be refused (423); else it waits for an approval, which checks
// the freeze again.
type dryFreeze struct {
	Message string    `json:"message"`
	Until   time.Time `json:"until"`
	Blocks  bool      `json:"blocks"`
}

// dryRunGate is the gate's step for a dry run: it looks at the protection
// and the freeze, holds nothing and refuses nothing, and lets the handler
// run with what it found.
func (s *Server) dryRunGate(w http.ResponseWriter, r *http.Request, op string, body []byte, h http.HandlerFunc) {
	id := who(r)
	g := &dryGate{}
	project, env, pe, err := s.protection(id, op, r, body)
	if err != nil {
		httpErr(w, 403, err)
		return
	}
	if pe != nil {
		n := pe.RequiredApprovals()
		g.Approval = &dryApproval{Environment: env, Required: n,
			Message: fmt.Sprintf("environment %s is protected: the change waits for %d approval(s)", env, n)}
	}
	if f, fp, fe := s.freezeOf(id, op, body, project, env); f != nil && !(op == "app.patch" && onlyCounts(body)) {
		admin := id.roleIn(fp).Allows(auth.Admin)
		if !(admin && r.URL.Query().Get("override_freeze") == "true") {
			g.Freeze = &dryFreeze{Message: frozenMsg(f, fp, fe), Until: f.Until, Blocks: !(pe != nil && !admin)}
		}
	}
	h(w, r.WithContext(context.WithValue(r.Context(), dryRunKey{}, g)))
}

// dryRunOf is the gate's finding when putApp runs as a dry run.
func dryRunOf(r *http.Request) (*dryGate, bool) {
	g, ok := r.Context().Value(dryRunKey{}).(*dryGate)
	if !ok && isDryRun(r) {
		return &dryGate{}, true // not behind the gate (in-process callers)
	}
	return g, ok
}

// envKeyChanges are the env keys a save adds, changes and removes
// (a service's as "<service>:<KEY>"), never values.
type envKeyChanges struct {
	Added   []string `json:"added"`
	Changed []string `json:"changed"`
	Removed []string `json:"removed"`
}

func diffEnvKeys(old, new map[string]string) envKeyChanges {
	c := envKeyChanges{Added: []string{}, Changed: []string{}, Removed: []string{}}
	for _, k := range slices.Sorted(maps.Keys(new)) {
		if ov, ok := old[k]; !ok {
			c.Added = append(c.Added, k)
		} else if ov != new[k] {
			c.Changed = append(c.Changed, k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(old)) {
		if _, ok := new[k]; !ok {
			c.Removed = append(c.Removed, k)
		}
	}
	return c
}

// serviceImpact is what a Nomad plan says happens to a service's instances.
type serviceImpact struct {
	Service   string `json:"service"`
	Start     int    `json:"start,omitempty"`     // new instances
	Stop      int    `json:"stop,omitempty"`      // instances that go
	Restart   int    `json:"restart,omitempty"`   // replaced by new ones (destructive update)
	InPlace   int    `json:"in_place,omitempty"`  // updated without a restart
	Canary    int    `json:"canary,omitempty"`    // canaries started first
	Unchanged int    `json:"unchanged,omitempty"` // left alone
}

// deployImpact: what the save does to the running app.
//
//	none      nothing to deploy: the job stays as it is (settings outside it)
//	in_place  instances updated without a restart (count, meta)
//	restart   instances are replaced (image, env, resources, ...)
//	create    the first deploy
//	replace   the job is replaced (switching to or from a global service)
//	build     a git app's first build starts; it deploys when it succeeds
//	waiting   nothing deploys yet (a follower's source or an upload)
//	unknown   the plan could not be made (the reason in summary)
type deployImpact struct {
	Kind     string          `json:"kind"`
	Summary  string          `json:"summary"`
	Release  bool            `json:"release,omitempty"` // the release command runs first
	Services []serviceImpact `json:"services,omitempty"`
}

// planImpact asks Nomad what registering the app would do, without
// registering it. a is putApp's record, checked and resolved; it may be
// changed here (a dry run throws it away).
func (s *Server) planImpact(a, old *app.App, follow *app.App) deployImpact {
	switch {
	case a.Image == "" && follow != nil:
		return deployImpact{Kind: "waiting", Summary: "app " + follow.Name + " has no build yet: its first build deploys here too"}
	case a.Image == "" && a.Source != nil && a.Source.Upload:
		return deployImpact{Kind: "waiting", Summary: "built from uploads: nothing deploys until the first upload"}
	case a.Image == "":
		return deployImpact{Kind: "build", Summary: "the first build starts; the app deploys when it succeeds"}
	}
	imp := deployImpact{Release: a.NeedsRelease()}
	a.Tracing = s.tracingOn()
	a.Profiling = s.profilingAddr()
	if err := s.setShellEntrypoint(a); err != nil {
		return deployImpact{Kind: "unknown", Summary: err.Error(), Release: imp.Release}
	}
	cur, _, err := s.nomad.Jobs().Info(a.ID, nil)
	switch {
	case isNotFound(err):
		a.FirstVersion, cur = true, nil
	case err != nil:
		return deployImpact{Kind: "unknown", Summary: "the job could not be read: " + err.Error(), Release: imp.Release}
	case cur.Type != nil && *cur.Type != jobTypeOf(a):
		imp.Kind, imp.Summary = "replace", "the app switches between one instance per node and a count: every instance stops before the new job starts"
		return imp
	}
	// The job meta flotila.env is the env variable's index, which only
	// the save's store.Put sets: without it every plan would differ in its
	// meta, which Nomad treats as a destructive change (a restart and a
	// canary for a count alone).
	v, err := s.store.PlannedEnvVersion(a)
	if err != nil {
		return deployImpact{Kind: "unknown", Summary: "the app's env could not be read: " + err.Error(), Release: imp.Release}
	}
	a.EnvVersion = v
	if err := s.setLinkPorts(a); err != nil {
		return deployImpact{Kind: "unknown", Summary: err.Error(), Release: imp.Release}
	}
	a.WaitLinks = s.startingLinks(a)
	s.resolveAppDepends(a)
	s.setImageArchs(a)
	job := render.AppJob(a)
	if cur != nil { // autoscaled counts stay as they are (registerApp)
		keepScaledCounts(a, job, cur)
	}
	res, _, err := s.nomad.Jobs().Plan(job, false, nil)
	if err != nil {
		return deployImpact{Kind: "unknown", Summary: "Nomad could not plan the job: " + err.Error(), Release: imp.Release}
	}
	var ann map[string]*api.DesiredUpdates
	if res.Annotations != nil {
		ann = res.Annotations.DesiredTGUpdates
	}
	imp.Services = impactOf(ann)
	imp.Kind, imp.Summary = summarizeImpact(imp.Services, cur == nil)
	if imp.Release {
		imp.Summary = "the release command runs first; then " + imp.Summary
	}
	return imp
}

// impactOf turns a plan's task group updates into services, by name.
func impactOf(ann map[string]*api.DesiredUpdates) []serviceImpact {
	out := []serviceImpact{}
	for _, name := range slices.Sorted(maps.Keys(ann)) {
		u := ann[name]
		if u == nil {
			continue
		}
		out = append(out, serviceImpact{Service: name, Start: int(u.Place), Stop: int(u.Stop),
			Restart: int(u.DestructiveUpdate), InPlace: int(u.InPlaceUpdate), Canary: int(u.Canary),
			Unchanged: int(u.Ignore)})
	}
	return out
}

func summarizeImpact(svcs []serviceImpact, first bool) (string, string) {
	if first {
		n := 0
		for _, sv := range svcs {
			n += sv.Start
		}
		return "create", fmt.Sprintf("the first deploy: %d instance(s) start", n)
	}
	var restart, inPlace, start, stop []string
	for _, sv := range svcs {
		if sv.Restart > 0 || sv.Canary > 0 {
			restart = append(restart, fmt.Sprintf("%s (%d)", sv.Service, sv.Restart+sv.Canary))
		}
		if sv.InPlace > 0 {
			inPlace = append(inPlace, sv.Service)
		}
		if sv.Start > 0 {
			start = append(start, fmt.Sprintf("%s +%d", sv.Service, sv.Start))
		}
		if sv.Stop > 0 {
			stop = append(stop, fmt.Sprintf("%s -%d", sv.Service, sv.Stop))
		}
	}
	var parts []string
	if len(restart) > 0 {
		parts = append(parts, "instances restart: "+strings.Join(restart, ", "))
	}
	if len(inPlace) > 0 {
		parts = append(parts, "updated in place without a restart: "+strings.Join(inPlace, ", "))
	}
	if len(start) > 0 {
		parts = append(parts, "instances start: "+strings.Join(start, ", "))
	}
	if len(stop) > 0 {
		parts = append(parts, "instances stop: "+strings.Join(stop, ", "))
	}
	switch {
	case len(restart) > 0:
		return "restart", strings.Join(parts, "; ")
	case len(parts) > 0:
		return "in_place", strings.Join(parts, "; ")
	}
	return "none", "no instance restarts: the running job stays as it is"
}

// dryRunAnswer is putApp's answer to a dry run, made where putApp would
// start writing.
func (s *Server) dryRunAnswer(w http.ResponseWriter, g *dryGate, a, old, follow *app.App, viol app.Violations) {
	var was json.RawMessage = []byte("{}")
	var oldEnv map[string]string
	if old != nil {
		was = deploySpec(old)
		oldEnv = app.FlatEnv(old.Env, old.ServiceEnv())
	}
	changes := []specChange{}
	for _, c := range specChanges(was, deploySpec(a)) {
		if !strings.HasPrefix(c.Path, "env.") && !strings.Contains(c.Path, "].env.") {
			changes = append(changes, c) // env keys come apart, below
		}
	}
	env := diffEnvKeys(oldEnv, app.FlatEnv(a.Env, a.ServiceEnv()))
	unchanged := old != nil && len(changes) == 0 && len(env.Added)+len(env.Changed)+len(env.Removed) == 0
	impact := s.planImpact(a, old, follow)
	if unchanged && impact.Kind == "in_place" {
		// Settings the same: what Nomad would update in place is the
		// platform's own (deadlines of a first deploy), nothing to tell.
		impact = deployImpact{Kind: "none", Summary: "no instance restarts: the running job stays as it is", Release: impact.Release}
	}
	out := map[string]any{
		"dry_run": true, "app": a.ID, "new": old == nil,
		"changes": changes, "env": env,
		"unchanged": unchanged,
		"impact":    impact,
		"warnings":  append([]string{}, viol.Warn...),
	}
	if g.Approval != nil {
		out["approval"] = g.Approval
	}
	if g.Freeze != nil {
		out["freeze"] = g.Freeze
	}
	writeJSON(w, out)
}
