package server

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// Config files per service (app/files.go): before each deploy their
// references are resolved like env references — ${{app.KEY}} (the app's
// own env through its own name), ${{secret:store:path#key}} — and a
// ${{db.URL}} (or a part) is left for the node, where the database's
// address is known: the text is split around it (app.ResolvedFile). The
// result goes into the service's link variable (withFiles), next to the
// link passwords, where the task's templates read it.

// resolveFiles sets a.FilesResolved for an app with config files (a no-op
// for others and when already resolved).
func (s *Server) resolveFiles(a *app.App) error {
	if a.FilesResolved != nil || !a.HasFiles() {
		return nil
	}
	var r *envResolver
	if a.HasFileRefs() {
		if a.Project == "" || app.Legacy(a.ID) {
			return errors.New("references in config files need an app in a project")
		}
		r = s.newEnvResolver(a)
	}
	out := &app.ResolvedFiles{Services: map[string][]app.ResolvedFile{}, Passwords: map[string]string{}}
	for _, sv := range a.Services {
		total := 0
		for _, f := range sv.Files {
			rf := app.ResolvedFile{Path: f.Path, Mode: f.FileMode(), Key: app.FileKey(f.Path), Segments: []string{f.Content}}
			if r != nil && f.HasRefs() {
				if err := r.fileText(&rf, f.Content, out.Passwords); err != nil {
					return fmt.Errorf("service %s: file %s: %w", sv.Name, f.Path, err)
				}
			}
			for _, seg := range rf.Segments {
				total += len(seg)
			}
			out.Services[sv.Name] = append(out.Services[sv.Name], rf)
		}
		if total > app.MaxResolvedFileSize {
			return fmt.Errorf("service %s: config files: at most %d KiB together with the referenced values", sv.Name, app.MaxResolvedFileSize>>10)
		}
	}
	out.SetDigest()
	a.FilesResolved = out
	return nil
}

// fileText resolves a file's content into rf: app references replaced
// with their values, then external secrets; database references split
// the text (their passwords go into pw).
func (r *envResolver) fileText(rf *app.ResolvedFile, content string, pw map[string]string) error {
	var dbs []app.FileDBRef
	text, err := app.ReplaceEnvRefs(content, func(ref app.EnvRef) (string, error) {
		at := ref.String()
		if a, ok, err := r.addrRef(ref); err != nil {
			return "", err
		} else if ok { // rendered on the node, like a database's address
			dbs = append(dbs, app.FileDBRef{Addr: &a})
			return "\x00", nil
		}
		t, err := r.app(ref.Name)
		if err != nil {
			return "", err
		}
		if t == nil {
			d, err := r.db(ref.Name)
			if err != nil {
				return "", err
			}
			if d == nil {
				return "", fmt.Errorf("%s: no app or database %q in %s/%s", at, ref.Name, r.top.Project, r.top.Environment)
			}
			part, ok := app.DBRefParts[ref.Key]
			if !ok && ref.Key != app.Kinds[d.Kind].EnvVar {
				keys := append(slices.Sorted(maps.Keys(app.DBRefParts)), app.Kinds[d.Kind].EnvVar)
				return "", fmt.Errorf("%s: database %q has no %s (it has %s)", at, ref.Name, ref.Key, strings.Join(keys, ", "))
			}
			if pw[d.ID], err = r.s.store.DBPassword(d.ID); err != nil {
				return "", err
			}
			dbs = append(dbs, app.FileDBRef{Link: app.DBLink{DB: d.ID, Name: d.Name, Kind: d.Kind}, Part: part})
			return "\x00", nil // a file has no NUL: where the text splits
		}
		r.stack = []string{"file " + rf.Path}
		return r.expand(at)
	})
	if err != nil {
		return err
	}
	segs := strings.Split(text, "\x00")
	if len(segs) != len(dbs)+1 {
		return errors.New("a referenced value contains a NUL character")
	}
	for i := range segs {
		if segs[i], err = r.secrets(segs[i]); err != nil {
			return err
		}
	}
	rf.Segments, rf.DBs = segs, dbs
	return nil
}

// withFiles adds a service's resolved files, and the passwords of the
// databases they reference, to the items of its link variable.
func withFiles(a *app.App, svc string, items map[string]string) map[string]string {
	if a.FilesResolved == nil || len(a.FilesResolved.Services[svc]) == 0 {
		return items
	}
	out := maps.Clone(items)
	if out == nil {
		out = map[string]string{}
	}
	for _, f := range a.FilesResolved.Services[svc] {
		out[f.Key] = f.Item()
		for _, d := range f.DBs {
			if d.Addr == nil {
				out[d.Link.DB] = a.FilesResolved.Passwords[d.Link.DB]
			}
		}
	}
	return out
}

// fileRefsTo reports whether a config file of a references the
// database (or app) name of its environment.
func fileRefsTo(a *app.App, name string) bool {
	for _, sv := range a.Services {
		for _, f := range sv.Files {
			for _, ref := range app.EnvRefs(f.Content) {
				if ref.Name == name {
					return true
				}
			}
		}
	}
	return false
}
