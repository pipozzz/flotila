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
		for _, c := range cached {
			if t, err := templates.Parse(c.Source); err == nil {
				t.Source, t.Ref = r.Name, r.Name+":"+t.Name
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
	writeJSON(w, out)
}
