package store

import (
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Config files (app/files.go): their contents live outside the app
// record, one variable per service (app.FilesPath), so the record (kept
// twice: spec and previous) and the deploy records stay small and a
// secret file's content is stored like env.

// stripFiles returns the services with file contents removed and hashes
// set (the form the record keeps). a's own services are not changed.
func stripFiles(svcs []app.Service) []app.Service {
	out := slices.Clone(svcs)
	for i := range out {
		if len(out[i].Files) == 0 {
			continue
		}
		fs := slices.Clone(out[i].Files)
		for j := range fs {
			if fs[j].Hash == "" {
				fs[j].Hash = app.ContentHash(fs[j].Content)
			}
			fs[j].Content = ""
		}
		out[i].Files = fs
	}
	return out
}

// loadFiles fills the services' file contents from their variables.
func (s *Store) loadFiles(a *app.App, q *api.QueryOptions) error {
	for i := range a.Services {
		sv := &a.Services[i]
		if len(sv.Files) == 0 {
			continue
		}
		v, _, err := s.c.Variables().Peek(app.FilesPath(a.ID, sv.Name), q)
		if err != nil {
			return err
		}
		for j := range sv.Files {
			f := &sv.Files[j]
			if v != nil {
				f.Content = v.Items[app.FileKey(f.Path)]
			}
		}
	}
	return nil
}

// putFiles writes the services' file contents (and removes the variables
// of services without files). A file without content whose hash says it
// had some (a record from PreviousSpec) keeps the stored content.
func (s *Store) putFiles(a *app.App) error {
	empty := app.ContentHash("")
	for i := range a.Services {
		sv := &a.Services[i]
		path := app.FilesPath(a.ID, sv.Name)
		cur, err := s.GetVar("default", path)
		if err != nil {
			return err
		}
		next := map[string]string{}
		for j := range sv.Files {
			f := &sv.Files[j]
			key := app.FileKey(f.Path)
			if f.Content == "" && f.Hash != "" && f.Hash != empty {
				f.Content = cur[key]
			}
			f.Hash = app.ContentHash(f.Content)
			next[key] = f.Content
		}
		if maps.Equal(cur, next) {
			continue
		}
		if err := s.PutVar("default", path, next); err != nil {
			return err
		}
	}
	metas, _, err := s.c.Variables().PrefixList(app.FilesPath(a.ID, ""), nil)
	if err != nil {
		return err
	}
	for _, m := range metas {
		svc := strings.TrimPrefix(m.Path, app.FilesPath(a.ID, ""))
		if sv := a.Service(svc); sv == nil || len(sv.Files) == 0 {
			if _, err := s.c.Variables().Delete(m.Path, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// deleteFiles removes every file variable of an app.
func (s *Store) deleteFiles(id string) error {
	metas, _, err := s.c.Variables().PrefixList(app.FilesPath(id, ""), nil)
	if err != nil {
		return err
	}
	for _, m := range metas {
		if _, err := s.c.Variables().Delete(m.Path, nil); err != nil {
			return err
		}
	}
	return nil
}
