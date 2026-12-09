package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
	"github.com/pipozzz/flotila/internal/render"
	"github.com/pipozzz/flotila/internal/store"
)

// migrateProjects registers the projects and environments that older
// records name only as labels, and gives a new install a first project.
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
	if len(seen) == 0 {
		if ps, err := s.store.ListProjects(); err != nil || len(ps) > 0 {
			return err
		}
		seen[[2]string{"default", "production"}] = true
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
	DBs  map[string]int `json:"dbs"`
}

// contents counts the apps and databases of a project per environment.
func (s *Server) contents(project string) (apps, dbs map[string][]string, err error) {
	apps, dbs = map[string][]string{}, map[string][]string{}
	ids, err := s.store.List()
	if err != nil {
		return nil, nil, err
	}
	for _, id := range ids {
		if a, err := s.store.Get(id); err == nil && a.Project == project {
			apps[a.Environment] = append(apps[a.Environment], a.ID)
		}
	}
	if ids, err = s.store.ListDBs(); err != nil {
		return nil, nil, err
	}
	for _, id := range ids {
		if d, err := s.store.GetDB(id); err == nil && d.Project == project {
			dbs[d.Environment] = append(dbs[d.Environment], d.ID)
		}
	}
	return apps, dbs, nil
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.ListProjects()
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	out := []projectView{}
	for _, p := range ps {
		if !who(r).sees(p.Name) {
			continue
		}
		v := projectView{Project: p, Apps: map[string]int{}, DBs: map[string]int{}}
		if apps, dbs, err := s.contents(p.Name); err == nil {
			for e, l := range apps {
				v.Apps[e] = len(l)
			}
			for e, l := range dbs {
				v.DBs[e] = len(l)
			}
		}
		out = append(out, v)
	}
	writeJSON(w, out)
}

// putProject creates a project or changes its description and environments.
// An environment can only be removed when it is empty.
func (s *Server) putProject(w http.ResponseWriter, r *http.Request) {
	var p app.Project
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&p); err != nil {
		httpErr(w, 400, err)
		return
	}
	p.Name = r.PathValue("project")
	if err := app.ValidProject(p.Name); err != nil {
		httpErr(w, 422, err)
		return
	}
	if len(p.Description) > 200 {
		httpErr(w, 422, errors.New("description: at most 200 characters"))
		return
	}
	if len(p.Environments) == 0 {
		p.Environments = []string{"production"}
	}
	for i, e := range p.Environments {
		if err := app.ValidSegment("environment", e); err != nil {
			httpErr(w, 422, err)
			return
		}
		if slices.Contains(p.Environments[:i], e) {
			httpErr(w, 422, fmt.Errorf("environment %q twice", e))
			return
		}
	}
	if old, err := s.store.GetProject(p.Name); err == nil {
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
	if err := s.store.PutProject(&p); err != nil {
		httpErr(w, 500, err)
		return
	}
	writeJSON(w, p)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("project")
	if _, err := s.store.GetProject(name); errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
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
	if err := s.store.DeleteProject(name); err != nil {
		httpErr(w, 500, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type cloneResult struct {
	Kind  string `json:"kind"` // app | db
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
}

// cloneEnvironment creates an environment as a copy of another: the same
// databases (empty, new passwords), and the same apps with their env, image
// and services, linked to the new databases. Domains are left out (they
// belong to the source), as are backups.
func (s *Server) cloneEnvironment(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		From string `json:"from"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpErr(w, 400, err)
		return
	}
	pname := r.PathValue("project")
	p, err := s.store.GetProject(pname)
	if errors.Is(err, store.ErrNotFound) {
		httpErr(w, 404, err)
		return
	} else if err != nil {
		httpErr(w, 500, err)
		return
	}
	if err := app.ValidSegment("environment", body.Name); err != nil {
		httpErr(w, 422, err)
		return
	}
	if slices.Contains(p.Environments, body.Name) {
		httpErr(w, 409, fmt.Errorf("environment %s exists", body.Name))
		return
	}
	if !slices.Contains(p.Environments, body.From) {
		httpErr(w, 422, fmt.Errorf("no environment %q to copy", body.From))
		return
	}
	apps, dbs, err := s.contents(pname)
	if err != nil {
		httpErr(w, 500, err)
		return
	}
	p.Environments = append(p.Environments, body.Name)
	if err := s.store.PutProject(p); err != nil {
		httpErr(w, 500, err)
		return
	}
	slog.Info("environment cloned", "project", pname, "from", body.From, "to", body.Name)

	out := []cloneResult{}
	newID := func(name string) string { return app.MakeID(pname, body.Name, name) }
	for _, id := range dbs[body.From] {
		d, err := s.store.GetDB(id)
		if err != nil {
			out = append(out, cloneResult{"db", id, err.Error()})
			continue
		}
		c := app.Database{Name: d.Name, Kind: d.Kind, Version: d.Version, CPU: d.CPU, MemoryMB: d.MemoryMB}
		out = append(out, cloneResult{"db", newID(d.Name), s.internal(r, s.putDB, "/api/dbs/", newID(d.Name), c)})
	}
	for _, id := range apps[body.From] {
		a, err := s.store.Get(id)
		if err != nil {
			out = append(out, cloneResult{"app", id, err.Error()})
			continue
		}
		c := *a
		c.ID, c.Environment, c.Backup, c.Build = "", body.Name, nil, ""
		c.Services = slices.Clone(a.Services)
		for i := range c.Services {
			c.Services[i].Domains = nil
		}
		c.Databases = nil
		for _, l := range a.Databases {
			src, err := s.store.GetDB(l.DB)
			if err != nil || src.Project != pname || src.Environment != body.From {
				continue // a link out of the environment is not copied
			}
			c.Databases = append(c.Databases, app.DBLink{DB: newID(src.Name), Env: l.Env})
		}
		if a.Source != nil {
			src := *a.Source
			src.Token, _ = s.store.GitToken(render.SystemNamespace, render.BuildJobID(a.ID))
			c.Source = &src
		}
		out = append(out, cloneResult{"app", newID(a.Name), s.internal(r, s.putApp, "/api/apps/", newID(a.Name), c)})
	}
	writeJSON(w, map[string]any{"environment": body.Name, "created": out})
}

// internal runs a PUT handler for a body as the calling user, returning its
// error message ("" on success).
func (s *Server) internal(r *http.Request, h http.HandlerFunc, prefix, id string, body any) string {
	b, err := json.Marshal(body)
	if err != nil {
		return err.Error()
	}
	req := httptest.NewRequestWithContext(context.WithoutCancel(r.Context()), http.MethodPut, prefix+id, bytes.NewReader(b))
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
