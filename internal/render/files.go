package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// FilesDir is where a task's config files are rendered (the secrets
// directory: in memory, not in the allocation's browsable files).
const FilesDir = "secrets/files/"

// addFiles renders a service's config files (app/files.go): one template
// per file reading its item of the service's link variable, bound
// read-only at the file's path. The content is only ever data of the
// template (a variable item), never its text, so {{ in a file stays.
// Database references render on the node like links (the address comes
// from Consul); such a file restarts the task when the address changes.
// The others keep what they rendered (noop): a changed file is a new job
// version (meta flotila.files), rolled out like an env change.
func addFiles(a *app.App, sv *app.Service, task *api.Task) {
	if len(sv.Files) == 0 {
		return
	}
	resolved := map[string]app.ResolvedFile{}
	if a.FilesResolved != nil {
		for _, f := range a.FilesResolved.Services[sv.Name] {
			resolved[f.Path] = f
		}
	}
	path := LinkPath(a.ID, sv.Name)
	var binds []string
	usesDB := false
	for _, f := range sv.Files {
		key := app.FileKey(f.Path)
		dest := FilesDir + strings.TrimPrefix(key, "_file_")
		var b strings.Builder
		fmt.Fprintf(&b, `{{ with nomadVar %q }}{{ $v := . }}{{ range .Tuples }}{{ if eq .K %q }}`, path, key)
		dbs := resolved[f.Path].DBs
		if len(dbs) == 0 {
			b.WriteString(`{{ .V }}`)
		} else {
			usesDB = true
			b.WriteString(`{{ $s := parseJSON .V }}{{ index $s 0 }}`)
			for i, ref := range dbs {
				if ref.Addr != nil {
					fmt.Fprintf(&b, `%s{{ range $i, $e := $a }}{{ if eq $i 0 }}{{ with $e }}{{ %s }}{{ end }}{{ end }}{{ end }}{{ index $s %d }}`,
						addrInstances(ref.Addr.Service), addrExpr(ref.Addr.Part, "."), i+1)
					continue
				}
				url, parts := linkExprs(a, ref.Link)
				if ref.Link.Kind == "mongodb" && ref.Part == "" {
					fmt.Fprintf(&b, `%s{{ if $h }}{{ %s }}{{ end }}{{ index $s %d }}`, mongoHosts(ref.Link), url, i+1)
					continue
				}
				expr := url
				if ref.Part != "" {
					expr = parts[ref.Part]
				}
				inst := linkInstances(ref.Link)
				if ps := app.PartService(ref.Link.DB, ref.Part); ps != "" {
					inst = addrInstances(ps)
				}
				stableLinks(task, []app.DBLink{ref.Link})
				fmt.Fprintf(&b, `%s{{ range $i, $e := $a }}{{ if eq $i 0 }}{{ with $e }}{{ %s }}{{ end }}{{ end }}{{ end }}{{ index $s %d }}`,
					inst, expr, i+1)
			}
		}
		b.WriteString(`{{ end }}{{ end }}{{ end }}`)
		t := &api.Template{
			EmbeddedTmpl: ptr(b.String()),
			DestPath:     ptr(dest),
			Perms:        ptr(f.FileMode()),
			ChangeMode:   ptr("noop"),
		}
		if len(dbs) > 0 {
			t.ChangeMode, t.Splay = ptr("restart"), ptr(30*time.Second)
		}
		task.Templates = append(task.Templates, t)
		binds = append(binds, dest+":"+f.Path+":ro")
	}
	task.SetConfig("volumes", binds)
	if usesDB {
		consulReader(task)
	}
}
