package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// migrateProjects registers the projects and environments that older
// records name only as labels. A new install starts without a project: the
// Setup page and the empty Overview ask for the first one by name.
func (s *Server) migrateProjects() error {
	seen := map[[2]string]bool{}
	ids, err := s.store.List()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if a, err := s.store.Get(id); err == nil {
			seen[[2]string{a.Project, a.Environment}] = true
		}
	}
	if ids, err = s.store.ListDBs(); err != nil {
		return err
	}
	for _, id := range ids {
		if d, err := s.store.GetDB(id); err == nil {
			seen[[2]string{d.Project, d.Environment}] = true
		}
	}
	for pe := range seen {
		if err := s.store.EnsureEnvironment(pe[0], pe[1]); err != nil {
			return err
		}
	}
	return nil
}

type projectView struct {
	*app.Project
	Apps map[string]int `json:"apps"` // per environment
	DBs  map[string]int `json:"addons"`
	// Frozen: the deploy freeze in force per environment; NextFreeze: the
	// next window to start per environment (within a year).
	Frozen     map[string]*app.FreezeState `json:"frozen,omitempty"`
	NextFreeze map[string]*app.FreezeState `json:"next_freeze,omitempty"`
	// Ephemeral: environments with an expiry (ephemeral.go).
	Ephemeral map[string]ephemeralView `json:"ephemeral,omitempty"`
	// BranchPreviews: the branch each branch preview environment shows
	// (branchpreviews.go).
	BranchPreviews map[string]store.BranchPreview `json:"branch_previews,omitempty"`
	// ETag: for If-Match on PUT/DELETE (etag.go).
	ETag string `json:"etag,omitempty"`
}

// contents lists the apps and databases of a project per environment.
func (s *Server) contents(project string) (apps, dbs map[string][]string, err error) {
	all, err := s.allContents()
	if err != nil {
		return nil, nil, err
	}
	c := all[project]
	if c.apps == nil {
		c.apps = map[string][]string{}
	}
	if c.dbs == nil {
		c.dbs = map[string][]string{}
	}
	return c.apps, c.dbs, nil
}

// projectContents: a project's app and database IDs per environment.
type projectContents struct{ apps, dbs map[string][]string }

// allContents: the contents of every project from one pass over the
// records (specs only, read a few at a time). The project list used to
// read every app and database once per project.
func (s *Server) allContents() (map[string]projectContents, error) {
	ids, err := s.store.List()
	if err != nil {
		return nil, err
	}
	out := map[string]projectContents{}
	get := func(p string) projectContents {
		c, ok := out[p]
		if !ok {
			c = projectContents{apps: map[string][]string{}, dbs: map[string][]string{}}
			out[p] = c
		}
		return c
	}
	for _, a := range s.store.GetSpecs(ids) {
		if a != nil {
			c := get(a.Project)
			c.apps[a.Environment] = append(c.apps[a.Environment], a.ID)
		}
	}
	if ids, err = s.store.ListDBs(); err != nil {
		return nil, err
	}
	for _, d := range s.store.GetDBs(ids) {
		if d != nil {
			c := get(d.Project)
			c.dbs[d.Environment] = append(c.dbs[d.Environment], d.ID)
		}
	}
	return out, nil
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.ListProjects()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	eph := s.ephemeralByProject()
	all, err := s.allContents()
	if err != nil {
		all = nil // counted per project, as projectViewOf does alone
	}
	// ?archived=true: archived projects only; false: the others.
	arch := r.URL.Query().Get("archived")
	out := []projectView{}
	for _, p := range ps {
		if !who(r).sees(p.Name) || (arch == "true" && !p.IsArchived()) || (arch == "false" && p.IsArchived()) {
			continue
		}
		out = append(out, s.projectViewWith(p, eph, all))
	}
	writeJSON(w, out)
}

// getProject is one project as in the list, with its ETag (etag.go).
func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("project"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	v := s.projectViewOf(p, s.ephemeralByProject())
	if v.ETag != "" {
		w.Header().Set("ETag", v.ETag)
	}
	writeJSON(w, v)
}

// ephemeralByProject: the environments with an expiry, per project.
func (s *Server) ephemeralByProject() map[string]map[string]ephemeralView {
	eph := map[string]map[string]ephemeralView{}
	if recs, err := s.store.ListEphemeral(""); err == nil {
		for _, e := range recs {
			if e.Status == "removed" {
				continue
			}
			if eph[e.Project] == nil {
				eph[e.Project] = map[string]ephemeralView{}
			}
			eph[e.Project][e.Environment] = viewEphemeral(e)
		}
	}
	return eph
}

func (s *Server) projectViewOf(p *app.Project, eph map[string]map[string]ephemeralView) projectView {
	return s.projectViewWith(p, eph, nil)
}

// projectViewWith: all, from allContents, holds every project's contents
// (nil: read this project's).
func (s *Server) projectViewWith(p *app.Project, eph map[string]map[string]ephemeralView, all map[string]projectContents) projectView {
	v := projectView{Project: p, Apps: map[string]int{}, DBs: map[string]int{}, Ephemeral: eph[p.Name], BranchPreviews: s.branchPreviewsOf(p)}
	if pv, err := s.store.ProjectVersion(p.Name, store.Stale); err == nil {
		v.ETag = pv.ETag
	}
	if len(p.Freezes) > 0 {
		now := time.Now()
		v.Frozen, v.NextFreeze = map[string]*app.FreezeState{}, map[string]*app.FreezeState{}
		for _, e := range p.Environments {
			if f := p.FrozenAt(e, now); f != nil {
				v.Frozen[e] = f
			}
			if f := p.NextFreeze(e, now); f != nil {
				v.NextFreeze[e] = f
			}
		}
	}
	if all != nil {
		for e, l := range all[p.Name].apps {
			v.Apps[e] = len(l)
		}
		for e, l := range all[p.Name].dbs {
			v.DBs[e] = len(l)
		}
	} else if apps, dbs, err := s.contents(p.Name); err == nil {
		for e, l := range apps {
			v.Apps[e] = len(l)
		}
		for e, l := range dbs {
			v.DBs[e] = len(l)
		}
	}
	return v
}

// putProject creates a project or changes its description and environments.
// An environment can only be removed when it is empty.
func (s *Server) putProject(w http.ResponseWriter, r *http.Request) {
	expect, ok := s.ifMatch(w, r, "project", r.PathValue("project"))
	if !ok {
		return
	}
	var p app.Project
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	p.Name = r.PathValue("project")
	if len(p.Environments) == 0 {
		p.Environments = []string{"production"}
		if old, err := s.store.GetProject(p.Name); err == nil {
			p.Environments = old.Environments // omitted: keep
		}
	}
	// Quota: omitted keeps it (IaC and Terraform do not send one), all
	// zero removes it.
	if p.Quota == nil {
		if old, err := s.store.GetProject(p.Name); err == nil {
			p.Quota = old.Quota
		}
	} else if p.Quota.Empty() {
		p.Quota = nil
	}
	// Quotas bound what a project's admins may use: only a global admin
	// sets them.
	if !who(r).global().Allows(auth.Admin) {
		var oldQ *app.Quota
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldQ = old.Quota
		}
		if (oldQ == nil) != (p.Quota == nil) || (oldQ != nil && *oldQ != *p.Quota) {
			httpErr(w, 403, errors.New("quota: only a global admin can change it"))
			return
		}
	}
	// Protected environments: omitted keeps them; only an admin of the
	// project changes them (flotila apply runs this for deployers too).
	{
		var oldP []app.ProtectedEnv
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldP = old.Protected
		}
		if p.Protected == nil {
			// Kept, but not for an environment this change removes.
			for _, pe := range oldP {
				if slices.Contains(p.Environments, pe.Environment) {
					p.Protected = append(p.Protected, pe)
				}
			}
			oldP = p.Protected
		} else if len(p.Protected) == 0 {
			p.Protected = nil
		}
		if !slices.Equal(oldP, p.Protected) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("protected: only an admin of the project can change it"))
			return
		}
	}
	// Freeze windows: like protected, omitted keeps them; admins only.
	for i := range p.Freezes {
		p.Freezes[i].From, p.Freezes[i].Until = p.Freezes[i].From.UTC(), p.Freezes[i].Until.UTC()
	}
	{
		var oldF []app.Freeze
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldF = old.Freezes
		}
		if p.Freezes == nil {
			kept := &app.Project{Freezes: slices.Clone(oldF)}
			if old, err := s.store.GetProject(p.Name); err == nil {
				for _, e := range old.Environments {
					if !slices.Contains(p.Environments, e) {
						kept.DropFreezeEnv(e)
					}
				}
			}
			p.Freezes, oldF = kept.Freezes, kept.Freezes
		} else if len(p.Freezes) == 0 {
			p.Freezes = nil
		}
		if !reflect.DeepEqual(oldF, p.Freezes) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("freezes: only an admin of the project can change them"))
			return
		}
	}
	// Guardrail policies: omitted keeps them; admins only.
	{
		var oldP []app.Policy
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldP = old.Policies
		}
		if p.Policies == nil {
			p.Policies = keepPolicies(oldP, p.Environments)
			oldP = p.Policies
		} else if len(p.Policies) == 0 {
			p.Policies = nil
		}
		if !reflect.DeepEqual(oldP, p.Policies) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("policies: only an admin of the project can change them"))
			return
		}
	}
	// Signature policy: omitted keeps it; admins only; the project's own
	// public key is set here (made when the policy signs builds).
	{
		var oldS *app.SignaturePolicy
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldS = old.Signatures
		}
		if p.Signatures == nil {
			p.Signatures = oldS
		} else if !p.Signatures.Require && !p.Signatures.SignBuilds && len(p.Signatures.Keys) == 0 && len(p.Signatures.Environments) == 0 {
			p.Signatures = nil // {} removes it
		}
		if p.Signatures != nil {
			p.Signatures.PublicKey = ""
			if oldS != nil {
				p.Signatures.PublicKey = oldS.PublicKey
			}
		}
		if !reflect.DeepEqual(oldS, p.Signatures) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("signatures: only an admin of the project can change them"))
			return
		}
		if p.Signatures != nil && p.Signatures.SignBuilds && p.Signatures.PublicKey == "" && app.ValidProject(p.Name) == nil {
			_, pub, err := s.projectKey(p.Name, true)
			if err != nil {
				httpErr(w, 502, err)
				return
			}
			p.Signatures.PublicKey = pub
		}
	}
	// Just-in-time access policy: omitted keeps it, {} removes it; admins
	// only.
	{
		var oldA *app.AccessPolicy
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldA = old.Access
		}
		if p.Access == nil {
			p.Access = oldA
		} else if *p.Access == (app.AccessPolicy{}) {
			p.Access = nil
		}
		if !reflect.DeepEqual(oldA, p.Access) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("access: only an admin of the project can change it"))
			return
		}
	}
	// Cost budget: omitted keeps it (without environments this change
	// removes), {} removes it; admins of the project only.
	{
		var oldB *app.Budget
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldB = old.Budget
		}
		if p.Budget == nil && oldB != nil {
			kept := *oldB
			kept.Environments = maps.Clone(oldB.Environments)
			maps.DeleteFunc(kept.Environments, func(e string, _ float64) bool { return !slices.Contains(p.Environments, e) })
			p.Budget = &kept
			if p.Budget.Empty() {
				p.Budget = nil
			}
		} else if p.Budget != nil && p.Budget.Empty() {
			p.Budget = nil
		}
		p.Budget.Normalize()
		if !reflect.DeepEqual(oldB, p.Budget) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("budget: only an admin of the project can change it"))
			return
		}
	}
	// Terminal policy: omitted keeps it, {} removes it; admins of the
	// project only.
	{
		var oldT *app.TerminalPolicy
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldT = old.Terminal
		}
		if p.Terminal == nil {
			p.Terminal = oldT
		} else if *p.Terminal == (app.TerminalPolicy{}) {
			p.Terminal = nil
		}
		if !reflect.DeepEqual(oldT, p.Terminal) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("terminal: only an admin of the project can change it"))
			return
		}
	}
	// Backup settings: omitted keep them, {} removes them; admins of
	// the project only.
	{
		var oldB *app.BackupPolicy
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldB = old.Backups
		}
		if p.Backups == nil {
			p.Backups = oldB
		} else if *p.Backups == (app.BackupPolicy{}) {
			p.Backups = nil
		}
		if !reflect.DeepEqual(oldB, p.Backups) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("backups: only an admin of the project can change them"))
			return
		}
	}
	// Trash days: omitted keeps them; admins of the project only.
	{
		var oldT *int
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldT = old.TrashDays
		}
		if p.TrashDays == nil {
			p.TrashDays = oldT
		}
		if p.TrashDays != nil && *p.TrashDays == app.DefaultTrashDays {
			p.TrashDays = nil // the default
		}
		if !reflect.DeepEqual(oldT, p.TrashDays) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("trash_days: only an admin of the project can change it"))
			return
		}
	}
	// Cost settings: omitted keep them, {} removes them; admins of the
	// project only.
	{
		var oldC *app.CostSettings
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldC = old.Costs
		}
		if p.Costs == nil {
			p.Costs = oldC
		} else if p.Costs.Empty() {
			p.Costs = nil
		}
		if !reflect.DeepEqual(oldC, p.Costs) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("costs: only an admin of the project can change them"))
			return
		}
	}
	// Build settings: omitted keeps them, {} removes them; admins of the
	// project only. (Checked against the nodes and policies below.)
	buildsChanged := false
	{
		var oldB *app.BuildSettings
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldB = old.Builds
		}
		if p.Builds == nil {
			p.Builds = oldB
		} else if p.Builds.Empty() {
			p.Builds = nil
		}
		buildsChanged = !reflect.DeepEqual(oldB, p.Builds)
		if buildsChanged && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("builds: only an admin of the project can change them"))
			return
		}
	}
	// Idle days: omitted keeps them; admins of the project only.
	{
		var oldI *int
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldI = old.IdleDays
		}
		if p.IdleDays == nil {
			p.IdleDays = oldI
		}
		if p.IdleDays != nil && *p.IdleDays == app.DefaultIdleDays {
			p.IdleDays = nil // the default
		}
		if !reflect.DeepEqual(oldI, p.IdleDays) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("idle_days: only an admin of the project can change it"))
			return
		}
	}
	// Stale secret policy: omitted keeps it, {} removes it; admins of
	// the project only.
	{
		var oldS *app.SecretAge
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldS = old.Secrets
		}
		if p.Secrets == nil {
			p.Secrets = oldS
		} else if p.Secrets.Empty() {
			p.Secrets = nil
		}
		if !reflect.DeepEqual(oldS, p.Secrets) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("secrets: only an admin of the project can change it"))
			return
		}
	}
	// Release pipeline: omitted keeps it (stages of environments this
	// change removes dropped), {} removes it; admins of the project only.
	{
		var oldP *app.Pipeline
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldP = old.Pipeline
		}
		if p.Pipeline == nil && oldP != nil {
			p.Pipeline = oldP
			for _, st := range oldP.Stages {
				if !slices.Contains(p.Environments, st.Environment) {
					p.DropPipelineEnv(st.Environment)
				}
			}
		} else if p.Pipeline.Empty() {
			p.Pipeline = nil
		}
		if !reflect.DeepEqual(oldP, p.Pipeline) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("pipeline: only an admin of the project can change it"))
			return
		}
	}
	// Log exclusions: omitted keep them, {} removes them; admins of the
	// project only (logexclusions.go).
	var logsBefore *app.ProjectLogs
	{
		if old, err := s.store.GetProject(p.Name); err == nil {
			logsBefore = old.Logs
		}
		p.Logs = keepLogs(p.Logs, logsBefore, p.Environments)
		if !reflect.DeepEqual(logsBefore, p.Logs) && !who(r).roleIn(p.Name).Allows(auth.Admin) {
			httpErr(w, 403, errors.New("logs: only an admin of the project can change them"))
			return
		}
	}
	// Digest: omitted keeps it, {} removes it; its channels must exist,
	// take the project and not be PagerDuty or Opsgenie.
	{
		var oldD *app.Digest
		if old, err := s.store.GetProject(p.Name); err == nil {
			oldD = old.Digest
		}
		if p.Digest == nil {
			p.Digest = oldD
		} else if p.Digest.Frequency == "" && len(p.Digest.Channels) == 0 {
			p.Digest = nil
		}
		if p.Digest != nil && !reflect.DeepEqual(oldD, p.Digest) {
			if err := s.digestChannels(p.Name, p.Digest.Channels); err != nil {
				httpErr(w, 422, err)
				return
			}
		}
	}
	if p.Previews != nil && p.Previews.Max == 0 {
		p.Previews.Max = 5
	}
	if p.Previews != nil && len(p.Previews.Branches) > 0 && p.Previews.MaxBranches == 0 {
		p.Previews.MaxBranches = app.DefaultMaxBranches
	}
	if err := p.Validate(); err != nil {
		httpErr(w, 422, err)
		return
	}
	if buildsChanged {
		if err := s.checkProjectBuilds(&p); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	old, oldErr := s.store.GetProject(p.Name)
	// The archive is set and cleared by its own routes only (archive.go).
	p.Archived, p.Unarchived = nil, nil
	if oldErr == nil {
		p.Archived, p.Unarchived = old.Archived, old.Unarchived
	}
	for _, e := range p.Environments {
		if app.IsBranchPreviewEnv(e) && (oldErr != nil || !slices.Contains(old.Environments, e)) {
			httpErr(w, 422, fmt.Errorf("environment %s: names starting with %s are kept for branch previews", e, app.BranchEnvPrefix))
			return
		}
	}
	if err := oldErr; err == nil {
		apps, dbs, err := s.contents(p.Name)
		if err != nil {
			httpErr(w, 500, err)
			return
		}
		for _, e := range old.Environments {
			if !slices.Contains(p.Environments, e) && len(apps[e])+len(dbs[e]) > 0 {
				httpErr(w, 409, fmt.Errorf("environment %s is not empty: %s", e, strings.Join(append(apps[e], dbs[e]...), ", ")))
				return
			}
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if p.Previews != nil && p.Previews.Domain != "" {
		var had []string
		if old, err := s.store.GetProject(p.Name); err == nil && old.Previews != nil && old.Previews.Domain != "" {
			had = []string{"*." + old.Previews.Domain}
		}
		if err := s.checkDomainNames(p.Name, []string{"*." + p.Previews.Domain}, had); err != nil {
			httpErr(w, 422, fmt.Errorf("previews.domain: %w", err))
			return
		}
	}
	if p.Previews != nil && p.Previews.Domain == "" && s.appsDomain() == "" {
		// Only when it changes: turning the apps domain off later must not
		// block other changes of the project.
		if old, err := s.store.GetProject(p.Name); err != nil || old.Previews == nil || old.Previews.Domain != "" {
			httpErr(w, 422, errors.New("previews.domain: needed while the cluster has no apps domain (previews get names under it otherwise)"))
			return
		}
	}
	p.Expect = expect
	if err := s.store.PutProject(&p); err != nil {
		if !s.writeConflict(w, "project", p.Name, err) {
			httpErr(w, 500, err)
		}
		return
	}
	s.syncLogExclusionsAfter(logsBefore, p.Logs)
	s.setETag(w, "project", p.Name, nil)
	writeJSON(w, p)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("project")
	if _, ok := s.ifMatch(w, r, "project", name); !ok {
		return
	}
	gone, err := s.store.GetProject(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	if isDryRun(r) { // what the delete would do (deleteimpact.go)
		s.projectImpact(w, r, name)
		return
	}
	apps, dbs, err := s.contents(name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var left []string
	for _, l := range apps {
		left = append(left, l...)
	}
	for _, l := range dbs {
		left = append(left, l...)
	}
	if len(left) > 0 {
		slices.Sort(left)
		httpErr(w, 409, fmt.Errorf("project is not empty: %s", strings.Join(left, ", ")))
		return
	}
	if err := s.purgeTrashOf(who(r).Name, name, ""); err != nil { // its trash goes with it
		httpErr(w, 502, fmt.Errorf("trash: %w", err))
		return
	}
	groups, err := s.store.ListEnvGroups(name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, g := range groups {
		if err := s.store.DeleteEnvGroup(g.Project, g.Environment, g.Name); err != nil {
			httpErr(w, 500, err)
			return
		}
	}
	if err := s.store.DeleteGitOps(name); err != nil && !errors.Is(err, store.ErrNotFound) {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.DeleteSigningKey(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.DeleteBranchPreviews(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	hooks, err := s.store.ListWebhooks()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, h := range hooks {
		if h.Project == name {
			if err := s.store.DeleteWebhook(h.ID); err != nil {
				httpErr(w, 500, err)
				return
			}
		}
	}
	if err := s.deleteProjectWatching(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.store.DeleteDomainClaims(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := s.deleteProjectDrains(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.deleteBadgesOf(name, "", "")
	if err := s.store.DropProjectSizes(name); err != nil {
		slog.Warn("projects: size preset overrides not removed", "project", name, "err", err)
	}
	if err := s.store.DeleteSQLQueries(store.SQLQueryPath(name, "")); err != nil {
		slog.Warn("projects: saved queries not removed", "project", name, "err", err)
	}
	s.store.DeleteSharesOf(name, "") // share links (shares.go)
	if err := s.deleteProjectCertificates(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.store.DeletePipelineState(name)
	s.store.DeleteSecretRotations(name) // secretrotations.go
	if err := s.store.DeleteProject(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	s.dropRequests(name, "")
	s.store.DeleteDigestState(name)
	s.store.DeleteIdleState(name)
	s.store.DeleteAccessReviews(name)
	s.deleteEnvSchedules(name, "")
	s.store.DeleteLogSearches(store.LogSearchPath(name, "")) // shared saved log searches (logsearches.go)
	// The project's dashboards (dashboards.go).
	if err := s.store.DeleteDashboards(name); err != nil {
		slog.Warn("delete project: dashboards", "project", name, "err", err)
	}
	// Its logins in the managed build registry (registry_projects.go).
	if err := s.removeRegistryProject(name); err != nil {
		slog.Warn("delete project: registry logins", "project", name, "err", err)
	}
	if gone != nil {
		s.syncLogExclusionsAfter(gone.Logs, nil) // its exclusion filters leave the collector's config
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteProjectWatching removes what watches a deleted project or lets
// something into it: status pages, uptime checks, its own alert rules,
// alert endpoints, on-call policies and schedules, image watches, CI trust
// rules and secret stores. A later project of the same name must not find
// them.
func (s *Server) deleteProjectWatching(name string) error {
	pages, err := s.store.ListStatusPages()
	if err != nil {
		return err
	}
	for _, p := range pages {
		if p.Project == name {
			if err := s.removeStatusPage(p); err != nil {
				return err
			}
		}
	}
	checks, err := s.store.ListChecks()
	if err != nil {
		return err
	}
	for _, c := range checks {
		if c.Project == name {
			if err := s.store.DeleteCheck(c.ID); err != nil {
				return err
			}
		}
	}
	rules, err := s.store.ListAlertRules()
	if err != nil {
		return err
	}
	for _, x := range rules {
		if x.Project == name {
			err = s.store.DeleteAlertRule(x.Name)
		} else if strings.HasPrefix(x.Escalation, name+app.Sep) { // a rule for every project paging its policy
			x.Escalation = ""
			err = s.store.PutAlertRule(x)
		}
		if err != nil {
			return err
		}
	}
	ends, err := s.store.AlertEndpoints(name)
	if err != nil {
		return err
	}
	for _, e := range ends {
		if err := s.store.DeleteAlertEndpoint(e); err != nil {
			return err
		}
	}
	policies, err := s.store.ListPolicies()
	if err != nil {
		return err
	}
	for _, p := range policies {
		if p.Project == name {
			if err := s.store.DeletePolicy(p.ID); err != nil {
				return err
			}
		}
	}
	schedules, err := s.store.ListSchedules()
	if err != nil {
		return err
	}
	for _, sc := range schedules {
		if sc.Project == name {
			if err := s.store.DeleteSchedule(sc.ID); err != nil {
				return err
			}
		}
	}
	watches, err := s.store.ListWatches()
	if err != nil {
		return err
	}
	for _, wt := range watches {
		if wt.Selector.Project == name {
			if err := s.store.DeleteWatch(wt.Name); err != nil {
				return err
			}
		}
	}
	trust, err := s.store.ListCITrust(name)
	if err != nil {
		return err
	}
	for _, t := range trust {
		if err := s.store.DeleteCITrust(name, t.Name); err != nil {
			return err
		}
	}
	stores, err := s.store.ListSecretStores(name)
	if err != nil {
		return err
	}
	for _, st := range stores {
		if err := s.store.DeleteSecretStore(name, st.Name); err != nil {
			return err
		}
	}
	return nil
}

type cloneResult struct {
	Kind  string `json:"kind"` // app | db
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
	// Dropped: settings of an app's copy left out with its domains
	// ("service <name>: <setting>", copyServices).
	Dropped []string `json:"dropped,omitempty"`
	// Domains the app's copy has (the automatic names under the apps
	// domain, a preview's).
	Domains []string `json:"domains,omitempty"`
}

// cloneEnvironment creates an environment as a copy of another.
func (s *Server) cloneEnvironment(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		From string `json:"from"`
		// TTL makes it ephemeral (ephemeral.go): removed when it runs out.
		TTL string `json:"ttl"`
		// Data: what the copied databases start with, like a preview's
		// ("previews": the project's previews.data, or a list).
		Data json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	var ttl time.Duration
	if body.TTL != "" {
		var err error
		if ttl, err = app.ParseEnvTTL(body.TTL); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	var data []app.PreviewData
	if len(body.Data) > 0 && string(body.Data) != "null" {
		var named string
		if json.Unmarshal(body.Data, &named) == nil {
			if named != "previews" || p.Previews == nil || len(p.Previews.Data) == 0 {
				httpErr(w, 422, errors.New(`data: "previews" needs the project's previews.data, or give a list`))
				return
			}
			data = p.Previews.Data
		} else if err := json.Unmarshal(body.Data, &data); err != nil {
			httpErr(w, 422, fmt.Errorf("data: %w", err))
			return
		} else if err := app.ValidatePreviewData(data); err != nil {
			httpErr(w, 422, err)
			return
		}
	}
	if app.IsBranchPreviewEnv(body.Name) {
		httpErr(w, 422, fmt.Errorf("environment %s: names starting with %s are kept for branch previews", body.Name, app.BranchEnvPrefix))
		return
	}
	var vdata map[string]string
	if len(data) > 0 && app.ValidSegment("environment", body.Name) == nil && !slices.Contains(p.Environments, body.Name) {
		vdata = s.queueVolumeData(p, data, body.From, body.Name) // before the copy: its apps start held
	}
	out, status, err := s.copyEnvironment(r, p, body.From, body.Name, copyOpts{AutoDomains: s.appsDomain() != ""})
	if err != nil {
		httpErr(w, status, err)
		return
	}
	resp := map[string]any{"environment": body.Name, "created": out}
	if ttl > 0 {
		e, err := s.startEphemeral(r, p, body.From, body.Name, ttl)
		if err != nil {
			httpErr(w, 500, fmt.Errorf("the environment was created, its expiry not: %w", err))
			return
		}
		resp["ephemeral"] = viewEphemeral(e)
	}
	if len(data) > 0 {
		d := s.queueEnvData(p, data, body.From, body.Name)
		maps.Copy(d, vdata)
		resp["data"] = d
	}
	writeJSON(w, resp)
}

func (s *Server) loadProject(w http.ResponseWriter, name string) (*app.Project, bool) {
	p, err := s.store.GetProject(name)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return nil, false
	} else if err != nil {
		httpErr(w, 500, err)
		return nil, false
	}
	return p, true
}

// copyOpts adjusts a copy: previews build the request's branch and get
// their own domains.
type copyOpts struct {
	Refs    map[string]string              // git repo → ref to build instead of source.ref
	Domains func(app, svc string) []string // domains of a service with a port
	// AutoDomains: without Domains, a web service that has a domain gets its
	// own name under the apps domain.
	AutoDomains bool
	// SleepAfter: the copies' web services sleep after this long without
	// requests, unless they set their own (previews).
	SleepAfter string
}

// copyEnvironment adds environment to and fills it with copies of from:
// the same databases (empty, new passwords), and the same apps with their
// env, image and services, linked to the new databases. Domains are left
// out unless opts gives them (or automatic ones), with the settings that need one (reported
// per app as dropped), as are backups; cron entries are suspended. Creation goes through the
// normal handlers as the calling user, so validation and scoping apply.
func (s *Server) copyEnvironment(r *http.Request, p *app.Project, from, to string, opts copyOpts) ([]cloneResult, int, error) {
	if err := app.ValidSegment("environment", to); err != nil {
		return nil, 422, err
	}
	if slices.Contains(p.Environments, to) {
		return nil, 409, fmt.Errorf("environment %s exists", to)
	}
	if !slices.Contains(p.Environments, from) {
		return nil, 422, fmt.Errorf("no environment %q to copy", from)
	}
	apps, dbs, err := s.contents(p.Name)
	if err != nil {
		return nil, 500, err
	}
	p.Environments = append(p.Environments, to)
	if err := s.store.PutProject(p); err != nil {
		return nil, 500, err
	}
	slog.Info("environment copied", "project", p.Name, "from", from, "to", to)

	out := []cloneResult{}
	newID := func(name string) string { return app.MakeID(p.Name, to, name) }
	// The environment's own env groups first: the apps take them.
	groups, err := s.store.ListEnvGroups(p.Name)
	if err != nil {
		return nil, 500, err
	}
	for _, g := range groups {
		if g.Environment == from {
			c := *g
			c.Environment = to
			if err := s.store.PutEnvGroup(&c); err != nil {
				return nil, 500, err
			}
		}
	}
	for _, id := range dbs[from] {
		d, err := s.store.GetDB(id)
		if err != nil {
			out = append(out, cloneResult{Kind: "addon", ID: id, Error: err.Error()})
			continue
		}
		c := app.Database{Name: d.Name, Kind: d.Kind, Version: d.Version, CPU: d.CPU, MemoryMB: d.MemoryMB, PGExtensions: d.PGExtensions, Params: maps.Clone(d.Params)}
		out = append(out, cloneResult{Kind: "addon", ID: newID(d.Name), Error: s.internal(r, http.MethodPut, s.putDB, "/api/addons/", newID(d.Name), "", c)})
	}
	var tcpUsed map[int]string // loaded when a TCP service is copied
	var refFailed []app.App    // apps referencing (or waiting for) an app not copied yet
	droppedBy := map[string][]string{}
	for _, id := range apps[from] {
		a, err := s.store.Get(id)
		if err != nil {
			out = append(out, cloneResult{Kind: "app", ID: id, Error: err.Error()})
			continue
		}
		c := *a
		c.ID, c.Environment, c.Backup, c.Build, c.Released = "", to, nil, "", ""
		// Cron entries come along suspended: a copy (or a preview) should
		// not start sending mails or charging cards on its own schedule.
		c.Cron = slices.Clone(a.Cron)
		for i := range c.Cron {
			c.Cron[i].Suspended = true
		}
		var dropped []string
		c.Services, dropped = copyServices(a, opts)
		droppedBy[a.Name] = dropped
		for i := range c.Services {
			// A TCP or UDP service gets its own ports, as web services get
			// their own domains.
			for _, slot := range c.Services[i].EdgePortSlots() {
				p := slot.Port
				if *p == 0 {
					continue
				}
				if tcpUsed == nil {
					if tcpUsed, err = s.tcpPorts(""); err != nil {
						return nil, 502, err
					}
				}
				n, err := freeTCPPort(tcpUsed, newID(a.Name))
				if err != nil {
					return nil, 409, err
				}
				*p = app.EdgePortNum(n)
			}
		}
		c.Databases = nil
		for _, l := range a.Databases {
			src, err := s.store.GetDB(l.DB)
			if err != nil || src.Project != p.Name || src.Environment != from {
				continue // a link out of the environment is not copied
			}
			c.Databases = append(c.Databases, app.DBLink{DB: newID(src.Name), Env: l.Env,
				EnvParts: maps.Clone(l.EnvParts), Role: l.Role, Database: l.Database})
		}
		c.DropUnlinkedDependencies()
		if f := a.FollowsApp(); f != "" {
			// A follower of an app of this environment follows its copy.
			src := *a.Source
			for _, o := range apps[from] {
				if o == f {
					if fa, err := s.store.Get(o); err == nil {
						src.FromApp = newID(fa.Name)
					}
				}
			}
			c.Source = &src
		} else if a.Source != nil {
			src := *a.Source
			if src.GitHub == "" && src.Git == "" { // connection sources get their token per build
				src.Token, _ = s.store.GitToken(render.SystemNamespace, render.BuildJobID(a.ID))
			}
			if ref, ok := opts.Refs[src.Repo]; ok {
				src.Ref = ref
			}
			c.Source = &src
		}
		e := s.internal(r, http.MethodPut, s.putApp, "/api/apps/", newID(a.Name), "", c)
		if strings.Contains(e, "${{") || strings.HasPrefix(e, "source.from_app") || strings.HasPrefix(e, "depends_on: no app") {
			refFailed = append(refFailed, c)
			continue
		}
		out = append(out, cloneResult{Kind: "app", ID: newID(a.Name), Error: e, Dropped: dropped})
	}
	// References to apps copied later: again, while that gets further.
	for len(refFailed) > 0 {
		var still []app.App
		var errs []string
		for _, c := range refFailed {
			e := s.internal(r, http.MethodPut, s.putApp, "/api/apps/", newID(c.Name), "", c)
			if strings.Contains(e, "${{") || strings.HasPrefix(e, "source.from_app") || strings.HasPrefix(e, "depends_on: no app") {
				still, errs = append(still, c), append(errs, e)
				continue
			}
			out = append(out, cloneResult{Kind: "app", ID: newID(c.Name), Error: e, Dropped: droppedBy[c.Name]})
		}
		if len(still) == len(refFailed) {
			for i, c := range still {
				out = append(out, cloneResult{Kind: "app", ID: newID(c.Name), Error: errs[i], Dropped: droppedBy[c.Name]})
			}
			break
		}
		refFailed = still
	}
	for i := range out {
		if out[i].Kind != "app" || out[i].Error != "" {
			continue
		}
		if a, err := s.savedApp(out[i].ID); err == nil {
			for _, sv := range a.Services {
				out[i].Domains = append(out[i].Domains, sv.Domains...)
			}
		}
	}
	return out, 200, nil
}

// copyServices returns the services of an environment copy of a and the
// settings it left out ("service <name>: <setting>"). Each web service
// gets the domains opts gives, or none: the source's names are its own
// (with opts.AutoDomains a service that had one gets an automatic name).
// A copy's service has a domain to itself, so no path to share it at
// (stripped or not, the service sees what it saw) and no redirects from
// the source's names; a service left without a domain loses what needs
// one (app.Service.DropDomainSettings), as an app clone does.
func copyServices(a *app.App, opts copyOpts) ([]app.Service, []string) {
	svcs := slices.Clone(a.Services)
	var dropped []string
	for i := range svcs {
		sv := &svcs[i]
		note := func(d string) { dropped = append(dropped, "service "+sv.Name+": "+d) }
		had := len(sv.Domains) > 0
		sv.Domains = nil
		if sv.Port > 0 && !sv.Layer4() {
			if opts.Domains != nil {
				sv.Domains = opts.Domains(a.Name, sv.Name)
			} else if opts.AutoDomains && had {
				sv.Domains = []string{app.AutoDomain}
			}
		}
		if len(sv.Domains) == 0 {
			sv.Domains = nil
			for _, d := range sv.DropDomainSettings() {
				note(d)
			}
			continue
		}
		if sv.Path != "" {
			note("path")
			sv.Path, sv.StripPrefix = "", false
		}
		if len(sv.RedirectFrom) > 0 {
			note("redirect_from")
			sv.RedirectFrom = nil
		}
		if sv.SleepAfter == "" {
			sv.SleepAfter = opts.SleepAfter
		}
	}
	return svcs, dropped
}

// deleteEnvironment removes an environment with all its apps and databases.
// ?purge_data=true also deletes their volumes (else kept, as for single
// deletes).
func (s *Server) deleteEnvironment(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadProject(w, r.PathValue("project"))
	if !ok {
		return
	}
	env := r.PathValue("env")
	if !slices.Contains(p.Environments, env) {
		httpErr(w, 404, fmt.Errorf("project %s has no environment %q", p.Name, env))
		return
	}
	if isDryRun(r) { // what the delete would do (deleteimpact.go)
		refused := ""
		switch {
		case len(p.Environments) == 1:
			refused = "the last environment cannot be removed; delete the project"
		case p.Previews != nil && p.Previews.From == env:
			refused = "previews are copied from " + env + "; change that first"
		}
		s.envImpact(w, r, p, env, refused, r.URL.Query().Get("purge_data") == "true")
		return
	}
	if len(p.Environments) == 1 {
		httpErr(w, 409, errors.New("the last environment cannot be removed; delete the project"))
		return
	}
	if p.Previews != nil && p.Previews.From == env {
		httpErr(w, 409, fmt.Errorf("previews are copied from %s; change that first", env))
		return
	}
	out, err := s.removeEnvironment(r, p, env, r.URL.Query().Get("purge_data") == "true")
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, x := range out {
		if x.Error != "" {
			w.WriteHeader(http.StatusBadGateway)
			break
		}
	}
	writeJSON(w, map[string]any{"environment": env, "deleted": out})
}

// removeEnvironment deletes the apps, then the databases, then the
// environment itself (only if everything went).
func (s *Server) removeEnvironment(r *http.Request, p *app.Project, env string, purge bool) ([]cloneResult, error) {
	apps, dbs, err := s.contents(p.Name)
	if err != nil {
		return nil, err
	}
	// Past the trash: the environment goes, so would anything restored
	// into it.
	q := "purge=true"
	if purge {
		q += "&purge_data=true"
	}
	out := []cloneResult{}
	failed := false
	for _, id := range apps[env] {
		e := s.internal(r, http.MethodDelete, s.deleteApp, "/api/apps/", id, q, nil)
		failed = failed || e != ""
		out = append(out, cloneResult{Kind: "app", ID: id, Error: e})
	}
	for _, id := range dbs[env] {
		e := s.internal(r, http.MethodDelete, s.deleteDB, "/api/addons/", id, q, nil)
		// The apps just deleted can still show up as links in a stale read.
		for i := 0; i < 10 && strings.Contains(e, "is linked to"); i++ {
			time.Sleep(time.Second)
			e = s.internal(r, http.MethodDelete, s.deleteDB, "/api/addons/", id, q, nil)
		}
		failed = failed || e != ""
		out = append(out, cloneResult{Kind: "addon", ID: id, Error: e})
	}
	if failed {
		return out, nil
	}
	if err := s.purgeTrashOf(who(r).Name, p.Name, env); err != nil {
		return out, fmt.Errorf("trash: %w", err)
	}
	if p, err = s.store.GetProject(p.Name); err != nil {
		return out, err
	}
	groups, err := s.store.ListEnvGroups(p.Name)
	if err != nil {
		return out, err
	}
	for _, g := range groups {
		if g.Environment == env {
			if err := s.store.DeleteEnvGroup(g.Project, env, g.Name); err != nil {
				return out, err
			}
		}
	}
	if err := s.store.DeleteEphemeral(p.Name, env); err != nil && !errors.Is(err, store.ErrNotFound) {
		return out, err
	}
	s.forgetBranchPreview(p.Name, env)
	s.deleteEnvSchedules(p.Name, env)
	p.Environments = slices.DeleteFunc(p.Environments, func(e string) bool { return e == env })
	p.Protected = slices.DeleteFunc(p.Protected, func(pe app.ProtectedEnv) bool { return pe.Environment == env })
	p.DropFreezeEnv(env)
	p.DropPipelineEnv(env)
	p.Logs = keepLogs(nil, p.Logs, p.Environments) // without the environment's exclusion filters
	slog.Info("environment removed", "project", p.Name, "env", env, "purge", purge)
	if err := s.store.PutProject(p); err != nil {
		return out, err
	}
	s.dropRequests(p.Name, env)
	return out, nil
}

// dropRequests removes the changes that wait for approval in a deleted
// project (env "") or environment, and the access asked for or granted there:
// a later one of the same name must not find them.
func (s *Server) dropRequests(project, env string) {
	l, err := s.store.ListApprovals()
	for _, a := range l {
		// A decided one is history, or the very request that deletes this.
		if a.Project == project && (env == "" || a.Environment == env) && a.Status == store.ApprovalPending {
			err = errors.Join(err, s.store.DeleteApproval(a.ID))
		}
	}
	gone := func(r *store.AccessRequest) bool {
		return r.Project == project && (env == "" || r.Environment == env)
	}
	all, err2 := s.store.ListAccess()
	if slices.ContainsFunc(all, gone) {
		err2 = s.store.UpdateAccess(func(all map[string]*store.AccessRequest) error {
			maps.DeleteFunc(all, func(_ string, r *store.AccessRequest) bool { return gone(r) })
			return nil
		})
	}
	if err = errors.Join(err, err2); err != nil {
		slog.Warn("waiting approvals and access of a deleted project not removed", "project", project, "env", env, "err", err)
	}
}

// internal runs a handler for a body as the calling user, returning its
// error message ("" on success).
func (s *Server) internal(r *http.Request, method string, h http.HandlerFunc, prefix, id, query string, body any) string {
	var rd io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err.Error()
		}
		rd = bytes.NewReader(b)
	}
	target := prefix + id
	if query != "" {
		target += "?" + query
	}
	req := httptest.NewRequestWithContext(withInternal(context.WithoutCancel(r.Context())), method, target, rd)
	req.SetPathValue("name", id)
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code < 300 {
		return ""
	}
	msg, _ := io.ReadAll(rec.Body)
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(msg, &e) == nil && e.Error != "" {
		return e.Error
	}
	return strings.TrimSpace(string(msg))
}
