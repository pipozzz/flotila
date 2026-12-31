package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/auth"
	"github.com/pipozzz/flotila/internal/store"
	"github.com/pipozzz/flotila/internal/templates"
)

// allTemplates: the custom ones, each registry's (by registry name), then
// the built-in ones, marked when a registry template of the same name
// replaces them.
func (s *Server) allTemplates() ([]*templates.Template, error) {
	var out []*templates.Template
	names, err := s.store.ListTemplates()
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	for _, n := range names {
		if t, err := s.customTemplate(n); err == nil {
			out = append(out, t)
		}
	}
	fromReg, err := s.registryTemplates()
	if err != nil {
		return nil, err
	}
	out = append(out, fromReg...)
	for _, t := range templates.Builtin() {
		if i := slices.IndexFunc(fromReg, func(r *templates.Template) bool { return r.Name == t.Name }); i >= 0 {
			t.ShadowedBy = fromReg[i].Source
		}
		out = append(out, t)
	}
	return out, nil
}

func (s *Server) customTemplate(name string) (*templates.Template, error) {
	src, err := s.store.GetTemplate(name)
	if err != nil {
		return nil, err
	}
	t, err := templates.Parse(src)
	if err != nil {
		return nil, err
	}
	t.Source, t.Ref = "custom", t.Name
	return t, nil
}

// registryTemplates: the cached templates of every registry. One that no
// longer parses (an older flotila reading a newer cache) is left out.
func (s *Server) registryTemplates() ([]*templates.Template, error) {
	regs, err := s.store.ListTemplateRegistries()
	if err != nil {
		return nil, err
	}
	var out []*templates.Template
	for _, r := range regs {
		cached, err := s.store.CachedTemplates(r.Name)
		if err != nil {
			return nil, err
		}
		up := s.templateUpstream(r.Name)
		for _, c := range cached {
			if t, err := templates.Parse(c.Source); err == nil {
				t.Source, t.Ref, t.Upstream = r.Name, r.Name+":"+t.Name, up[t.Name]
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// template finds a template by ref: "registry:name" in that registry's
// cache, or a bare name as custom, then in the registries (by name), then
// built in, so a registry replaces a built-in template of the same name and
// the built-in one is the fallback until a registry has been fetched.
func (s *Server) template(ref string) (*templates.Template, error) {
	if reg, name, ok := strings.Cut(ref, ":"); ok {
		if app.ValidSegment("registry", reg) != nil || app.ValidSegment("template", name) != nil {
			return nil, store.ErrNotFound
		}
		c, err := s.store.CachedTemplate(reg, name)
		if err != nil {
			return nil, err
		}
		t, err := templates.Parse(c.Source)
		if err != nil {
			return nil, err
		}
		t.Source, t.Ref = reg, ref
		return t, nil
	}
	if t, err := s.customTemplate(ref); !errors.Is(err, store.ErrNotFound) {
		return t, err
	}
	regs, err := s.store.ListTemplateRegistries()
	if err != nil {
		return nil, err
	}
	for _, r := range regs {
		if _, err := s.store.CachedTemplate(r.Name, ref); err == nil {
			return s.template(r.Name + ":" + ref)
		} else if !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	for _, t := range templates.Builtin() {
		if t.Name == ref {
			return t, nil
		}
	}
	return nil, store.ErrNotFound
}

func (s *Server) listTemplates(w http.ResponseWriter, r *http.Request) {
	ts, err := s.allTemplates()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	for _, t := range ts {
		t.MemoryMB = t.ReservedMB()
	}
	writeJSON(w, ts)
}

// getTemplate returns one template.
func (s *Server) getTemplate(w http.ResponseWriter, r *http.Request) {
	t, err := s.template(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if t.Source != "custom" && t.Source != "builtin" {
		t.Upstream = s.templateUpstream(t.Source)[t.Name]
	}
	t.MemoryMB = t.ReservedMB()
	writeJSON(w, t)
}

// putTemplate stores a custom template (YAML or JSON body).
func (s *Server) putTemplate(w http.ResponseWriter, r *http.Request) {
	src, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil {
		httpErr(w, 400, err)
		return
	}
	t, err := templates.Parse(src)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	if t.Name != r.PathValue("name") {
		httpErr(w, 422, fmt.Errorf("name in the template (%s) differs from the URL", t.Name))
		return
	}
	if slices.ContainsFunc(templates.Builtin(), func(b *templates.Template) bool { return b.Name == t.Name }) {
		httpErr(w, 409, fmt.Errorf("%s is a built-in template; pick another name", t.Name))
		return
	}
	if err := s.store.PutTemplate(t.Name, src); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, t)
}

func (s *Server) deleteTemplate(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := s.store.GetTemplate(name); err != nil {
		httpErr(w, 404, err)
		return
	}
	if err := s.store.DeleteTemplate(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type deployBody struct {
	Project     string            `json:"project"`
	Environment string            `json:"environment"`
	Name        string            `json:"name"`
	Params      map[string]string `json:"params"`
	DryRun      bool              `json:"dry_run"`
}

// deployTemplate creates an instance of a template in an environment. It
// only creates: if any app or database of the instance exists, 409.
func (s *Server) deployTemplate(w http.ResponseWriter, r *http.Request) {
	t, err := s.template(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	var b deployBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil {
		httpErr(w, 400, err)
		return
	}
	p, err := s.store.GetProject(b.Project)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !who(r).sees(b.Project)) {
		httpErr(w, 422, fmt.Errorf("no project %q", b.Project))
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if !slices.Contains(p.Environments, b.Environment) {
		httpErr(w, 422, fmt.Errorf("project %s has no environment %q", p.Name, b.Environment))
		return
	}
	s.defaultTemplateDomain(t, &b)
	dbs, apps, notes, err := t.Expand(b.Name, b.Params)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	// Only new names: an instance never takes over an existing app.
	cur, curDBs, err := s.state(p.Name)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	var exist []string
	for _, a := range cur {
		if _, ok := apps[a.Name]; ok && a.Environment == b.Environment {
			exist = append(exist, "app "+a.Name)
		}
		if _, ok := dbs[a.Name]; ok && a.Environment == b.Environment {
			exist = append(exist, "app "+a.Name)
		}
	}
	for _, d := range curDBs {
		_, isApp := apps[d.Name]
		if _, ok := dbs[d.Name]; (ok || isApp) && d.Environment == b.Environment {
			exist = append(exist, "database "+d.Name)
		}
	}
	if len(exist) > 0 {
		sort.Strings(exist)
		httpErr(w, 409, fmt.Errorf("already in %s/%s: %s; pick another name", p.Name, b.Environment, strings.Join(exist, ", ")))
		return
	}
	doc := &iacDoc{Project: p.Name, Description: p.Description, Previews: p.Previews,
		Environments: map[string]iacEnv{b.Environment: {Databases: dbs, Apps: apps}}}
	pl, err := s.makePlan(r, doc, false)
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	pl.Notes = nil // about the rest of the environment
	out := map[string]any{"plan": pl, "notes": notes,
		"template": map[string]string{"ref": t.Ref, "source": t.Source, "version": t.Version}}
	if b.DryRun {
		writeJSON(w, out)
		return
	}
	if !s.runPlan(r, pl) {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	s.recordTemplateOrigins(r, t, p.Name, b, apps)
	writeJSON(w, out)
}

type appTemplateBody struct {
	Name          string            `json:"name"`
	Title         string            `json:"title"`
	Description   string            `json:"description"`
	IncludeValues bool              `json:"include_values"`
	Env           map[string]string `json:"env"`
	Save          bool              `json:"save"`
	Replace       bool              `json:"replace"`
}

// appTemplate: POST /api/apps/{name}/template makes a template of an app
// and the databases it links: the YAML and its inputs, stored as a custom
// template with save. Env values go in only with include_values, for the
// project's admins; saving needs the account's admin role, as PUT
// /api/templates does.
func (s *Server) appTemplate(w http.ResponseWriter, r *http.Request) {
	a, err := s.store.Get(r.PathValue("name"))
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	var b appTemplateBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b); err != nil && !errors.Is(err, io.EOF) {
		httpErr(w, 400, err)
		return
	}
	id := who(r)
	if b.IncludeValues && !id.can(scopeEnv) {
		httpErr(w, 403, errors.New("include_values: needs a token with the env scope"))
		return
	}
	if b.IncludeValues {
		id.used(scopeEnv)
	}
	if b.IncludeValues && !id.roleIn(a.Project).Allows(auth.Admin) {
		httpErr(w, 403, errors.New("include_values: env values are for the project's admins"))
		return
	}
	if b.Save && !id.global().Allows(auth.Admin) {
		httpErr(w, 403, errors.New("save: custom templates are for admins"))
		return
	}
	dbs := map[string]*app.Database{}
	for _, l := range a.Databases {
		d, err := s.store.GetDB(l.DB)
		if err != nil {
			httpErr(w, 500, fmt.Errorf("database %s: %w", l.DB, err))
			return
		}
		dbs[l.DB] = d
	}
	if b.Description == "" {
		b.Description = "Made from the app " + a.Name + "."
	}
	d, err := templates.FromApp(a, dbs, templates.FromAppOptions{Name: b.Name, Title: b.Title,
		Description: b.Description, IncludeValues: b.IncludeValues, Env: b.Env})
	if err != nil {
		httpErr(w, 422, err)
		return
	}
	out := map[string]any{"name": d.Template.Name, "yaml": d.YAML, "inputs": d.Inputs, "notes": d.Notes, "saved": false}
	if b.Save {
		n := d.Template.Name
		if slices.ContainsFunc(templates.Builtin(), func(t *templates.Template) bool { return t.Name == n }) {
			httpErr(w, 409, fmt.Errorf("%s is a built-in template; pick another name", n))
			return
		}
		if _, err := s.store.GetTemplate(n); err == nil && !b.Replace {
			httpErr(w, 409, fmt.Errorf("a custom template %s exists; pick another name or replace it", n))
			return
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			httpErr(w, 500, err)
			return
		}
		if err := s.store.PutTemplate(n, []byte(d.YAML)); err != nil {
			httpErr(w, 500, err)
			return
		}
		out["saved"] = true
	}
	writeJSON(w, out)
}

// defaultTemplateDomain fills an empty "domain" param with the instance's
// name under the apps domain (appsdomain.go), when the cluster has one;
// "auto" asks for it too.
func (s *Server) defaultTemplateDomain(t *templates.Template, b *deployBody) {
	if d := b.Params["domain"]; (d != "" && !strings.EqualFold(d, app.AutoDomain)) || !slices.ContainsFunc(t.Params, func(p templates.Param) bool { return p.Name == "domain" }) {
		return
	}
	ad := s.appsDomain()
	if ad == "" || app.ValidSegment("app", b.Name) != nil {
		return
	}
	id := app.MakeID(b.Project, b.Environment, b.Name)
	others, err := s.otherApps(id)
	if err != nil {
		return
	}
	if b.Params == nil {
		b.Params = map[string]string{}
	}
	a := &app.App{ID: id, Project: b.Project, Environment: b.Environment, Name: b.Name}
	b.Params["domain"] = s.appsDomainName(a, nil, "web", ad, others)
}
