package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/store"
)

// Guardrail policies (app.Policy): the global list (flotila/policies,
// global admins) and each project's own (Project.Policies, project
// admins). Every app and database save in an environment a policy covers
// is checked against it in putApp/putDB: a deny policy refuses the save
// (422), a warn policy lets it through with "warnings" in the response.
// flotila plan lists what a change would break.

// policiesFor are the policies a project's saves are checked against:
// the global ones that cover it, then the project's (app.ForProject).
func (s *Server) policiesFor(project string) ([]app.Policy, error) {
	ps, err := s.store.GlobalPolicies()
	if err != nil {
		return nil, err
	}
	var own []app.Policy
	if p, err := s.store.GetProject(project); err == nil {
		own = p.Policies
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return s.withSizeDefs(app.ForProject(ps, project, own), project), nil
}

// appViolations checks a as it would be deployed (with defaults).
func appViolations(ps []app.Policy, a *app.App) app.Violations {
	if len(ps) == 0 {
		return app.Violations{}
	}
	c := asDeployed(a)
	return app.Evaluate(ps, a.Environment, c.CheckPolicy)
}

// asDeployed is a copy of a with defaults.
func asDeployed(a *app.App) *app.App {
	var c app.App
	b, _ := json.Marshal(a)
	json.Unmarshal(b, &c)
	c.Defaults()
	return &c
}

func dbViolations(ps []app.Policy, d *app.Database) app.Violations {
	if len(ps) == 0 {
		return app.Violations{}
	}
	c := *d
	c.Defaults()
	return app.Evaluate(ps, d.Environment, c.CheckPolicy)
}

// withWarnings adds a warn policy's findings to a save's response.
func withWarnings(m map[string]any, v app.Violations) map[string]any {
	if len(v.Warn) > 0 {
		m["warnings"] = v.Warn
	}
	return m
}

// getGlobalPolicies: GET /api/policies.
func (s *Server) getGlobalPolicies(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.GlobalPolicies()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"policies": ps})
}

// putGlobalPolicies: PUT /api/policies {"policies":[...]} (global admin).
func (s *Server) putGlobalPolicies(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Policies []app.Policy `json:"policies"`
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err == nil {
		err = json.Unmarshal(b, &body)
	}
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	if err := app.ValidateGlobalPolicies(body.Policies); err != nil {
		httpErr(w, 422, err)
		return
	}
	if err := s.store.PutGlobalPolicies(body.Policies); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"policies": body.Policies})
}

// policyFinding is one app or database that breaks a policy now.
type policyFinding struct {
	Kind        string   `json:"kind"` // app | database
	ID          string   `json:"id"`
	Environment string   `json:"environment"`
	Deny        []string `json:"deny,omitempty"`
	Warn        []string `json:"warn,omitempty"`
}

// policyViolations: GET /api/projects/{project}/policies/violations: what
// the project's apps and databases break now (a policy added after they
// were saved, or saved before it existed), license and non_root rules
// included.
func (s *Server) policyViolations(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	if _, err := s.store.GetProject(project); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	}
	ps, err := s.policiesFor(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []policyFinding{}
	apps, err := s.projectApps(project)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	sboms := s.newSBOMCache()
	for _, a := range apps {
		v := appViolations(ps, a)
		nr := s.checkNonRoot(r.Context(), ps, a)
		v.Deny, v.Warn = append(v.Deny, nr.Deny...), append(v.Warn, nr.Warn...)
		if a.Image != "" && len(licensePolicies(ps, a.Environment)) > 0 {
			sb, err := sboms.get(a.Image)
			if err != nil {
				httpErr(w, 502, err)
				return
			}
			lic := licenseViolations(ps, a.Environment, a.Image, a.Source != nil, sb)
			v.Deny, v.Warn = append(v.Deny, lic.Deny...), append(v.Warn, lic.Warn...)
		}
		if !v.Empty() {
			out = append(out, policyFinding{Kind: "app", ID: a.ID, Environment: a.Environment, Deny: v.Deny, Warn: v.Warn})
		}
	}
	ids, err := s.store.ListDBs()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, id := range ids {
		d, err := s.store.GetDB(id)
		if err != nil || d.Project != project {
			continue
		}
		if v := dbViolations(ps, d); !v.Empty() {
			out = append(out, policyFinding{Kind: "database", ID: d.ID, Environment: d.Environment, Deny: v.Deny, Warn: v.Warn})
		}
	}
	slices.SortFunc(out, func(a, b policyFinding) int {
		if len(a.Deny) > 0 != (len(b.Deny) > 0) {
			if len(a.Deny) > 0 {
				return -1
			}
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		return 1
	})
	writeJSON(w, map[string]any{"policies": len(ps), "findings": out})
}

// keepPolicies: a project PUT without policies keeps them, minus the
// environments it removes (a policy left without its environments goes:
// it would otherwise cover all of them).
func keepPolicies(old []app.Policy, envs []string) []app.Policy {
	var out []app.Policy
	for _, p := range old {
		if len(p.Environments) == 0 {
			out = append(out, p)
			continue
		}
		var keep []string
		for _, e := range p.Environments {
			if slices.Contains(envs, e) {
				keep = append(keep, e)
			}
		}
		if len(keep) > 0 {
			p.Environments = keep
			out = append(out, p)
		}
	}
	return out
}
