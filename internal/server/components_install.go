package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/deploy"
)

// Installing a component from the UI: the job file in deploy/jobs (embedded
// in the binary) parsed by Nomad with the variables from the form, planned
// for a preview of the changes, then registered. The values are kept in
// flotila/components/<key>, so the next change starts from them.

// componentVar is one variable of a job file.
type componentVar struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // string, number, bool
	Default     string `json:"default"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"` // no default
	Value       string `json:"value"`
}

var (
	hclVarRe  = regexp.MustCompile(`(?ms)((?:^#[^\n]*\n)*)^variable "([a-z_][a-z0-9_]*)" \{\n(.*?)^\}`)
	hclAttrRe = regexp.MustCompile(`(?m)^\s+(type|default|description)\s*=\s*(.+?)\s*$`)
)

// jobVars reads the variable blocks of a job file (flat ones: type,
// default, description; comments above a block describe it).
func jobVars(src string) []componentVar {
	var out []componentVar
	for _, m := range hclVarRe.FindAllStringSubmatch(src, -1) {
		v := componentVar{Name: m[2], Type: "string", Required: true}
		for _, a := range hclAttrRe.FindAllStringSubmatch(m[3], -1) {
			val := a[2]
			switch a[1] {
			case "type":
				v.Type = val
			case "default":
				v.Required = false
				if u, err := strconv.Unquote(val); err == nil {
					val = u
				}
				v.Default = val
			case "description":
				if u, err := strconv.Unquote(val); err == nil {
					v.Description = u
				}
			}
		}
		if v.Description == "" && m[1] != "" {
			var lines []string
			for _, l := range strings.Split(strings.TrimSpace(m[1]), "\n") {
				lines = append(lines, strings.TrimSpace(strings.TrimPrefix(l, "#")))
			}
			v.Description = strings.Join(lines, " ")
		}
		out = append(out, v)
	}
	return out
}

// componentFile is the component's job file, "" if it has none here.
func componentFile(c componentDef) string {
	if c.Spec == "" || c.Required || c.ManagedOn != "" {
		return ""
	}
	b, err := deploy.Jobs.ReadFile(strings.TrimPrefix(c.Spec, "deploy/"))
	if err != nil {
		return ""
	}
	return string(b)
}

// componentDefaults are defaults install.sh (or flotila's own settings)
// pass that the file lacks.
func (s *Server) componentDefaults(c componentDef) map[string]string {
	switch c.Key {
	case "edge":
		return map[string]string{"caddy_image": deploy.EdgeImage()}
	case "registry":
		if m, err := s.managedRegistry(); err == nil && m.Host() != "" {
			return map[string]string{"domain": m.Domain, "address": m.Address}
		}
	}
	return nil
}

// componentNotes say what the UI cannot do for a component.
var componentNotes = map[string][]string{
	"edge": {"Runs on every node with client meta flotila_edge=true; mark at least one node.",
		"With Consul ACLs the edge reads its token (CONSUL_HTTP_TOKEN) from its variable nomad/jobs/flotila-edge, which install.sh writes; removing the edge here keeps it."},
	"autoscaler": {"With Nomad ACLs it needs the policy flotila-autoscaler bound to its job, which install.sh applies (it stays after a removal here); without it, scaling and metrics fail."},
	"snapshots":  {"Needs the variables install.sh writes in flotila-system (RESTIC_REPOSITORY, RESTIC_PASSWORD, S3 keys; a management token in nomad/jobs/flotila-snapshot). flotila does not handle that token; set them with install.sh or nomad var put first."},
	"registry":   {"bootstrap.sh installs it on the first node's private address (port 5000, plain HTTP inside the cluster's network; every node's Docker trusts that address). Without bootstrap.sh, set its domain, logins and storage (S3 such as Cloudflare R2, or the node's disk) with Storage settings first: flotila writes them to the variable nomad/jobs/flotila-registry and uses the domain for builds."},
}

type componentSettings struct {
	Values map[string]string `json:"values"`
	// Defaults: the file's defaults when it was installed, so an update
	// knows which image values followed the release.
	Defaults map[string]string `json:"defaults,omitempty"`
}

func componentSettingsPath(key string) string { return "flotila/components/" + key }

func (s *Server) storedComponent(key string) *componentSettings {
	v, _, err := s.nomad.Variables().Peek(componentSettingsPath(key), nil)
	if err != nil || v == nil {
		return nil
	}
	var st componentSettings
	if json.Unmarshal([]byte(v.Items["settings"]), &st) != nil {
		return nil
	}
	return &st
}

// installForm is what GET …/install answers.
type installForm struct {
	Key       string         `json:"key"`
	Title     string         `json:"title"`
	File      string         `json:"file"`
	Installed bool           `json:"installed"`
	Variables []componentVar `json:"variables"`
	Notes     []string       `json:"notes,omitempty"`
	// Updates: image variables this release moves (already in the values).
	Updates []imageUpdate `json:"updates,omitempty"`
}

func (s *Server) installableComponent(w http.ResponseWriter, r *http.Request) (componentDef, string, bool) {
	c, ok := componentByKey(r.PathValue("key"))
	if !ok {
		httpErr(w, 404, errors.New("no such component"))
		return c, "", false
	}
	src := componentFile(c)
	if src == "" {
		msg := "cannot be installed from here"
		if c.ManagedOn != "" {
			msg = "is managed on the " + c.ManagedOn + " page"
		}
		httpErr(w, 409, fmt.Errorf("%s %s", c.Title, msg))
		return c, "", false
	}
	return c, src, true
}

// componentForm is the job file's variables with the values an install
// or update starts from (job: the installed one, nil if none).
func (s *Server) componentForm(c componentDef, src string, job *api.Job) installForm {
	vars := jobVars(src)
	defs := s.componentDefaults(c)
	for i := range vars {
		v := &vars[i]
		if d, ok := defs[v.Name]; ok && v.Required {
			v.Default, v.Required = d, false
		}
	}
	current, installDefaults := s.currentValues(c, job)
	values, updates := releaseValues(vars, current, installDefaults)
	for i := range vars {
		v := &vars[i]
		v.Value = values[v.Name]
		if c.Key == "registry" && (v.Name == "domain" || v.Name == "address") && defs[v.Name] != "" {
			v.Value = defs[v.Name] // the registry settings' domain and address
		}
	}
	return installForm{Key: c.Key, Title: c.Title, File: c.Spec, Installed: job != nil, Variables: vars, Notes: componentNotes[c.Key], Updates: updates}
}

func (s *Server) installedJob(c componentDef) *api.Job {
	job, _, err := s.nomad.Jobs().Info(c.Job, &api.QueryOptions{Namespace: c.Namespace, AllowStale: true})
	if err != nil {
		return nil
	}
	return job
}

// GET /api/components/{key}/install
func (s *Server) getComponentInstall(w http.ResponseWriter, r *http.Request) {
	c, src, ok := s.installableComponent(w, r)
	if !ok {
		return
	}
	writeJSON(w, s.componentForm(c, src, s.installedJob(c)))
}

// hclVarFile renders the values as a variables file for the job's
// declared variables; unknown names and bad values are refused.
func hclVarFile(vars []componentVar, values map[string]string) (string, map[string]string, error) {
	var b strings.Builder
	used := map[string]string{}
	for name := range values {
		if !slices.ContainsFunc(vars, func(v componentVar) bool { return v.Name == name }) {
			return "", nil, fmt.Errorf("%s: not a variable of this job", name)
		}
	}
	for _, v := range vars {
		val, ok := values[v.Name]
		if !ok {
			val = v.Value
		}
		val = strings.TrimSpace(val)
		if val == "" {
			if v.Required {
				return "", nil, fmt.Errorf("%s: required", v.Name)
			}
			if v.Type != "string" {
				continue // the file's default
			}
		}
		switch v.Type {
		case "number":
			if _, err := strconv.ParseFloat(val, 64); err != nil {
				return "", nil, fmt.Errorf("%s: not a number", v.Name)
			}
			fmt.Fprintf(&b, "%s = %s\n", v.Name, val)
		case "bool":
			if val != "true" && val != "false" {
				return "", nil, fmt.Errorf("%s: true or false", v.Name)
			}
			fmt.Fprintf(&b, "%s = %s\n", v.Name, val)
		default:
			if strings.ContainsFunc(val, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
				return "", nil, fmt.Errorf("%s: control characters", v.Name)
			}
			// HCL strings: escape quotes and backslashes, and templates.
			q := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "${", "$${", "%{", "%%{").Replace(val)
			fmt.Fprintf(&b, "%s = \"%s\"\n", v.Name, q)
		}
		used[v.Name] = val
	}
	return b.String(), used, nil
}

type installBody struct {
	Variables map[string]string `json:"variables"`
}

// parsedComponent is the job to register and what to keep about it.
type parsedComponent struct {
	c        componentDef
	job      *api.Job
	values   map[string]string // the variables used
	defaults map[string]string // this release's defaults
	src      string
	varFile  string
}

// parseComponent turns the form into the job to register.
func (s *Server) parseComponent(w http.ResponseWriter, r *http.Request) (parsedComponent, bool) {
	c, src, ok := s.installableComponent(w, r)
	if !ok {
		return parsedComponent{c: c, src: src}, false
	}
	var body installBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return parsedComponent{c: c, src: src}, false
	}
	p, code, err := s.componentJob(c, src, body.Variables)
	if err != nil {
		httpErr(w, code, err)
		return p, false
	}
	return p, true
}

// componentJob parses the component's file with these values (the
// form's for the omitted ones); the code is the HTTP status of an error.
func (s *Server) componentJob(c componentDef, src string, values map[string]string) (parsedComponent, int, error) {
	p := parsedComponent{c: c, src: src}
	form := s.componentForm(c, src, s.installedJob(c))
	varFile, used, err := hclVarFile(form.Variables, values)
	if err != nil {
		return p, 422, err
	}
	if c.Key == "registry" {
		if err := s.checkRegistryVars(used["domain"], used["address"]); err != nil {
			return p, 422, err
		}
	}
	job, err := s.nomad.Jobs().ParseHCLOpts(&api.JobsParseRequest{JobHCL: src, Variables: varFile, Canonicalize: true})
	if err != nil {
		return p, 422, fmt.Errorf("parsing %s: %w", c.Spec, err)
	}
	if job.ID == nil || *job.ID != c.Job {
		return p, 500, fmt.Errorf("%s defines job %v, not %s", c.Spec, deref(job.ID), c.Job)
	}
	job.Namespace = &c.Namespace
	p.job, p.values, p.varFile = job, used, varFile
	p.defaults = map[string]string{}
	for _, v := range form.Variables {
		p.defaults[v.Name] = v.Default
	}
	return p, 0, nil
}

// installComponent registers the component's job with these values, as
// PUT /api/components/{key} does (by: who, for the log).
func (s *Server) installComponent(c componentDef, values map[string]string, by string) (string, error) {
	src := componentFile(c)
	if src == "" {
		return "", fmt.Errorf("%s cannot be installed from here", c.Title)
	}
	p, _, err := s.componentJob(c, src, values)
	if err != nil {
		return "", err
	}
	return s.registerComponent(p, by)
}

// registerComponent registers the job with its source and variables, as
// nomad job run would, and keeps the values for later updates.
func (s *Server) registerComponent(p parsedComponent, by string) (string, error) {
	c := p.c
	sub := &api.JobSubmission{Source: p.src, Format: "hcl2", Variables: p.varFile}
	res, _, err := s.nomad.Jobs().RegisterOpts(p.job, &api.RegisterOptions{Submission: sub}, &api.WriteOptions{Namespace: c.Namespace})
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(componentSettings{Values: p.values, Defaults: p.defaults})
	if _, _, err := s.nomad.Variables().Create(&api.Variable{Path: componentSettingsPath(c.Key), Items: api.VariableItems{"settings": string(b)}}, nil); err != nil {
		slog.Warn("component: store values", "component", c.Key, "err", err)
	}
	slog.Info("component installed", "component", c.Key, "job", c.Job, "user", by)
	return res.EvalID, nil
}

// POST /api/components/{key}/plan: what installing with these values
// would change.
func (s *Server) planComponent(w http.ResponseWriter, r *http.Request) {
	p, ok := s.parseComponent(w, r)
	if !ok {
		return
	}
	plan, _, err := s.nomad.Jobs().Plan(p.job, true, &api.WriteOptions{Namespace: p.c.Namespace})
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	out := map[string]any{"type": "None", "changes": planChanges(plan.Diff)}
	if plan.Diff != nil {
		out["type"] = plan.Diff.Type
	}
	if plan.Warnings != "" {
		out["warnings"] = plan.Warnings
	}
	failed := map[string]string{}
	for tg, m := range plan.FailedTGAllocs {
		failed[tg] = placementFailure(m)
	}
	if len(failed) > 0 {
		out["failed_placements"] = failed
	}
	writeJSON(w, out)
}

func placementFailure(m *api.AllocationMetric) string {
	if m == nil {
		return "no node fits"
	}
	var why []string
	for k, n := range m.ConstraintFiltered {
		why = append(why, fmt.Sprintf("%s (%d nodes)", k, n))
	}
	for k, n := range m.DimensionExhausted {
		why = append(why, fmt.Sprintf("not enough %s (%d nodes)", k, n))
	}
	slices.Sort(why)
	if m.NodesEvaluated == 0 {
		why = append([]string{"no eligible nodes"}, why...)
	}
	return strings.Join(why, "; ")
}

// planChanges flattens Nomad's job diff into "path: old → new" lines.
func planChanges(d *api.JobDiff) []string {
	out := []string{}
	if d == nil {
		return out
	}
	fields := func(prefix string, fs []*api.FieldDiff) {
		for _, f := range fs {
			name := prefix + f.Name
			// List items: an object named like its fields (Specs.Specs).
			if p := strings.TrimSuffix(prefix, "."); p == f.Name || strings.HasSuffix(p, "."+f.Name) {
				name = p
			}
			switch f.Type {
			case "Added":
				out = append(out, fmt.Sprintf("%s: + %s", name, orDash(f.New)))
			case "Deleted":
				out = append(out, fmt.Sprintf("%s: − %s", name, orDash(f.Old)))
			case "Edited":
				out = append(out, fmt.Sprintf("%s: %s → %s", name, orDash(f.Old), orDash(f.New)))
			}
		}
	}
	var objects func(prefix string, os []*api.ObjectDiff)
	objects = func(prefix string, os []*api.ObjectDiff) {
		for _, o := range os {
			if o.Type == "None" {
				continue
			}
			p := prefix + o.Name + "."
			if o.Type == "Added" || o.Type == "Deleted" {
				out = append(out, fmt.Sprintf("%s%s: %s", prefix, o.Name, strings.ToLower(o.Type)))
				continue
			}
			fields(p, o.Fields)
			objects(p, o.Objects)
		}
	}
	if d.Type == "Added" {
		return append(out, "new job")
	}
	fields("", d.Fields)
	objects("", d.Objects)
	for _, tg := range d.TaskGroups {
		if tg.Type == "None" {
			continue
		}
		p := tg.Name + "."
		if tg.Type == "Added" || tg.Type == "Deleted" {
			out = append(out, fmt.Sprintf("group %s: %s", tg.Name, strings.ToLower(tg.Type)))
			continue
		}
		fields(p, tg.Fields)
		objects(p, tg.Objects)
		for _, t := range tg.Tasks {
			if t.Type == "None" {
				continue
			}
			tp := p + t.Name + "."
			if t.Type == "Added" || t.Type == "Deleted" {
				out = append(out, fmt.Sprintf("task %s%s: %s", p, t.Name, strings.ToLower(t.Type)))
				continue
			}
			fields(tp, t.Fields)
			objects(tp, t.Objects)
		}
	}
	return out
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	if len(s) > 120 {
		return s[:117] + "…"
	}
	return s
}

// PUT /api/components/{key}: install, change or update the component.
// The job is registered with its source and variables, as nomad job run
// would, so Nomad keeps what it was installed with.
func (s *Server) putComponent(w http.ResponseWriter, r *http.Request) {
	p, ok := s.parseComponent(w, r)
	if !ok {
		return
	}
	eval, err := s.registerComponent(p, who(r).Name)
	if err != nil {
		httpErr(w, 502, err)
		return
	}
	writeJSON(w, map[string]any{"eval_id": eval, "component": s.componentState(p.c)})
}
