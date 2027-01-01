package server

// Uptime checks and alert rules in flotila.yaml: `checks` by name and
// `alerts` by rule name. As with dashboards, a list left out keeps what
// the cluster has, and --prune removes what a given list leaves out.
// Alert rules there are about the file's project: a rule of every project
// and the built-in ones stay with the Alerts page.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
)

// fileEntry decodes an entry of the file, refusing fields v does not have.
func fileEntry(entry map[string]any, v any) error {
	b, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// canonCheck is a check as the file has it: without what the key, the
// project and the server say. The values of secret headers and bodies are
// the caller's to remove (redactSteps).
func canonCheck(c *store.Check) map[string]any {
	m := norm(c).(map[string]any)
	for _, k := range []string{"id", "project", "name", "token", "created_by", "created"} {
		delete(m, k)
	}
	if c.Type == "http-steps" {
		delete(m, "target") // the first step's URL
	}
	return m
}

// canonRule is an alert rule as the file has it.
func canonRule(r *store.AlertRule) map[string]any {
	m := norm(r).(map[string]any)
	delete(m, "name")
	delete(m, "project")
	return m
}

// fileRule: a rule flotila.yaml of a project holds.
func fileRule(r *store.AlertRule, project string) bool {
	_, builtin := kindOf(r.Name)
	return r.Project == project && !builtin
}

// exportWatching adds the project's checks and, for its admins, its alert
// rules to an export.
func (s *Server) exportWatching(r *http.Request, project string, doc map[string]any) error {
	cs, err := s.store.ListChecks()
	if err != nil {
		return err
	}
	checks := map[string]any{}
	for _, c := range cs {
		if c.Project == project {
			cp := *c
			cp.Steps = redactSteps(c.Steps)
			checks[c.Name] = canonCheck(&cp)
		}
	}
	if len(checks) > 0 {
		doc["checks"] = checks
	}
	if !who(r).roleIn(project).Allows(auth.Admin) {
		return nil
	}
	rs, err := s.store.ListAlertRules()
	if err != nil {
		return err
	}
	rules := map[string]any{}
	for _, x := range rs {
		if fileRule(x, project) {
			rules[x.Name] = canonRule(x)
		}
	}
	if len(rules) > 0 {
		doc["alerts"] = rules
	}
	return nil
}

// planNamed adds the changes of one named list of the file: want and cur
// by name, canon their comparable form.
func planNamed[T any](pl *plan, kind, label string, want, cur map[string]T, canon func(T) map[string]any, id func(string) string, prune bool) {
	for _, n := range slices.Sorted(maps.Keys(want)) {
		c, ok := cur[n]
		if !ok {
			pl.Changes = append(pl.Changes, change{Kind: kind, ID: id(n), Action: "create", body: want[n]})
		} else if f := diff(canon(c), canon(want[n])); len(f) > 0 {
			pl.Changes = append(pl.Changes, change{Kind: kind, ID: id(n), Action: "update", Fields: f, body: want[n]})
		}
	}
	for _, n := range slices.Sorted(maps.Keys(cur)) {
		if _, named := want[n]; named {
			continue
		}
		if prune {
			pl.Changes = append(pl.Changes, change{Kind: kind, ID: id(n), Action: "delete"})
		} else {
			pl.Notes = append(pl.Notes, label+" "+n+" is not in the file (kept; --prune deletes it)")
		}
	}
}

// planWatching plans the file's checks and alert rules, after its apps.
func (s *Server) planWatching(pl *plan, d *iacDoc, exists, admin, prune bool) error {
	if d.Checks != nil {
		cur, want := map[string]*store.Check{}, map[string]*store.Check{}
		if exists {
			list, err := s.store.ListChecks()
			if err != nil {
				return err
			}
			for _, c := range list {
				if c.Project == d.Project {
					cur[c.Name] = c
				}
			}
		}
		for n, entry := range d.Checks {
			if err := app.ValidSegment("check", n); err != nil {
				return fmt.Errorf("checks: %w", err)
			}
			c := &store.Check{}
			if err := fileEntry(entry, c); err != nil {
				return fmt.Errorf("check %s: %w", n, err)
			}
			keepStepSecrets(c, cur[n])
			if err := validCheck(c); err != nil {
				return fmt.Errorf("check %s: %w", n, err)
			}
			want[n] = c
		}
		planNamed(pl, "check", "check", want, cur, canonCheck, func(n string) string { return d.Project + app.Sep + n }, prune)
	}
	if d.Alerts == nil {
		return nil
	}
	list, err := s.store.ListAlertRules()
	if err != nil {
		return err
	}
	cur, want := map[string]*store.AlertRule{}, map[string]*store.AlertRule{}
	for _, x := range list {
		if fileRule(x, d.Project) {
			cur[x.Name] = x
		} else if _, ok := d.Alerts[x.Name]; ok {
			return fmt.Errorf("alert %s: a rule of this name exists outside this project; pick another name", x.Name)
		}
	}
	for n, entry := range d.Alerts {
		if _, builtin := kindOf(n); builtin {
			return fmt.Errorf("alert %s: the built-in rule is for every project (Alerts page); give this one a name of its own and kind: %s", n, n)
		}
		x := &store.AlertRule{}
		if err := fileEntry(entry, x); err != nil {
			return fmt.Errorf("alert %s: %w", n, err)
		}
		if x.Project != "" && x.Project != d.Project {
			return fmt.Errorf("alert %s: project %s: a file's rules are about its own project", n, x.Project)
		}
		if k, ok := kindOf(x.Kind); ok && !k.Scoped {
			return fmt.Errorf("alert %s: %s alerts are about nodes, not a project", n, x.Kind)
		}
		x.Name, x.Project = n, d.Project
		if err := s.planRule(x, exists); err != nil {
			return fmt.Errorf("alert %s: %w", n, err)
		}
		want[n] = x
	}
	before := len(pl.Changes)
	planNamed(pl, "alert", "alert", want, cur, canonRule, func(n string) string { return n }, prune)
	if len(pl.Changes) > before && !admin {
		return errors.New("alerts: only an admin of the project changes its alert rules")
	}
	return nil
}

// planRule checks a rule as far as a plan can: the project, or the app
// whose metrics it reads, may only come with this file (apply checks all).
func (s *Server) planRule(x *store.AlertRule, exists bool) error {
	if exists && (x.Kind != "metric" || x.Environment == "" || x.App == "") {
		return s.validRule(x)
	}
	if exists {
		_, err := s.store.Get(app.MakeID(x.Project, x.Environment, x.App))
		if err == nil {
			return s.validRule(x)
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	if _, ok := kindOf(x.Kind); !ok {
		return fmt.Errorf("kind %q: one of %s", x.Kind, strings.Join(alertEvents, ", "))
	}
	if !ruleNameRe.MatchString(x.Name) {
		return errors.New("name: lowercase letters, digits, dashes and underscores, starting with a letter")
	}
	return nil
}

// watchRoute is the path of a kind's record: {project} and {id} are the
// plan's project and the change's ID, both also path values by name.
type watchRoute struct {
	path, id string
	put, del func(*Server, http.ResponseWriter, *http.Request)
}

var watchRoutes = map[string]watchRoute{
	"check":       {"/api/checks/{id}", "id", (*Server).putCheck, (*Server).deleteCheck},
	"alert":       {"/api/alerts/rules/{id}", "name", (*Server).putAlertRule, (*Server).deleteAlertRule},
	"status_page": {"/api/status-pages/{id}", "name", (*Server).putStatusPage, (*Server).deleteStatusPage},
	"webhook":     {"/api/projects/{project}/webhooks/{id}", "hook", (*Server).putWebhook, (*Server).deleteWebhook},
	"schedule":    {"/api/projects/{project}/environments/{id}/schedule", "env", (*Server).putEnvSchedule, (*Server).deleteEnvSchedule},
}

// applyWatching applies a planned change of one of watchRoutes' kinds
// through its handler, as the caller.
func (s *Server) applyWatching(r *http.Request, project string, c *change) string {
	rt := watchRoutes[c.Kind]
	path := strings.NewReplacer("{project}", url.PathEscape(project), "{id}", url.PathEscape(c.ID)).Replace(rt.path)
	method, h, body := http.MethodPut, rt.put, []byte{}
	if c.Action == "delete" {
		method, h = http.MethodDelete, rt.del
	} else {
		b, err := json.Marshal(c.body)
		if err != nil {
			return err.Error()
		}
		body = b
	}
	req := httptest.NewRequestWithContext(withInternal(context.WithoutCancel(r.Context())), method, path, bytes.NewReader(body))
	req.SetPathValue("project", project)
	req.SetPathValue(rt.id, c.ID)
	rec := httptest.NewRecorder()
	h(s, rec, req)
	if rec.Code < 300 {
		return ""
	}
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &e) == nil && e.Error != "" {
		return e.Error
	}
	return strings.TrimSpace(rec.Body.String())
}
