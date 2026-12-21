package render

import (
	"encoding/json"
	"strings"
	"testing"
	"text/template"

	"github.com/pipozzz/flotila/internal/app"
)

// Stand-ins for the consul-template functions the file templates use.
type fakeItem struct{ Value string }
type fakeTuple struct{ K, V string }
type fakeVar map[string]fakeItem

func (v fakeVar) Tuples() []fakeTuple {
	var out []fakeTuple
	for k, i := range v {
		out = append(out, fakeTuple{k, i.Value})
	}
	return out
}

type fakeSvc struct {
	Address string
	Port    int
}

func execFileTemplate(t *testing.T, tmpl string, items map[string]string) string {
	t.Helper()
	v := fakeVar{}
	for k, val := range items {
		v[k] = fakeItem{val}
	}
	funcs := template.FuncMap{
		"nomadVar": func(string) fakeVar { return v },
		"service":  func(string) []fakeSvc { return []fakeSvc{{"10.0.0.5", 23456}, {"10.0.0.6", 1}} },
		"parseJSON": func(s string) (any, error) {
			var out any
			err := json.Unmarshal([]byte(s), &out)
			return out, err
		},
	}
	tp, err := template.New("f").Funcs(funcs).Parse(tmpl)
	if err != nil {
		t.Fatalf("parse %s: %v", tmpl, err)
	}
	var b strings.Builder
	if err := tp.Execute(&b, nil); err != nil {
		t.Fatalf("exec %s: %v", tmpl, err)
	}
	return b.String()
}

func TestAppJobFiles(t *testing.T) {
	conf := "server { location / { return 200 '{{ not a template }}'; } }\n"
	a := &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Image: "nginx",
		Services: []app.Service{{Name: "web", Port: 80, Count: 1, Health: "/", CPU: 100, MemoryMB: 64,
			Files: []app.File{
				{Path: "/etc/nginx/conf.d/default.conf", Content: conf},
				{Path: "/run/secrets/db.ini", Content: "url=${{pg.URL}}\nhost=${{pg.HOST}}\n", Mode: "600", Secret: true},
			}}}}
	pg := app.DBLink{DB: "shop--prod--pg", Name: "pg", Kind: "postgres"}
	a.FilesResolved = &app.ResolvedFiles{Services: map[string][]app.ResolvedFile{"web": {
		{Path: "/etc/nginx/conf.d/default.conf", Mode: "0644", Key: app.FileKey("/etc/nginx/conf.d/default.conf"), Segments: []string{conf}},
		{Path: "/run/secrets/db.ini", Mode: "0600", Key: app.FileKey("/run/secrets/db.ini"),
			Segments: []string{"url=", "\nhost=", "\n"}, DBs: []app.FileDBRef{{Link: pg}, {Link: pg, Part: "host"}}},
	}}}
	a.FilesResolved.SetDigest()
	job := AppJob(a)
	if job.Meta["flotila.files"] != a.FilesResolved.Digest || job.Meta["flotila.files"] == "" {
		t.Fatalf("meta %v", job.Meta)
	}
	task := job.TaskGroups[0].Tasks[0]
	vols, _ := task.Config["volumes"].([]string)
	k0, k1 := strings.TrimPrefix(app.FileKey("/etc/nginx/conf.d/default.conf"), "_file_"), strings.TrimPrefix(app.FileKey("/run/secrets/db.ini"), "_file_")
	if len(vols) != 2 || vols[0] != "secrets/files/"+k0+":/etc/nginx/conf.d/default.conf:ro" || vols[1] != "secrets/files/"+k1+":/run/secrets/db.ini:ro" {
		t.Fatalf("volumes %v", vols)
	}
	var plain, withDB string
	for _, tp := range task.Templates {
		switch *tp.DestPath {
		case "secrets/files/" + k0:
			plain = *tp.EmbeddedTmpl
			if *tp.ChangeMode != "noop" || *tp.Perms != "0644" {
				t.Errorf("plain file %+v", tp)
			}
		case "secrets/files/" + k1:
			withDB = *tp.EmbeddedTmpl
			if *tp.ChangeMode != "restart" || *tp.Perms != "0600" {
				t.Errorf("db file %+v", tp)
			}
		}
	}
	if strings.Contains(plain, "not a template") {
		t.Fatalf("content in the template: %s", plain)
	}
	if task.Consul == nil {
		t.Error("a database reference needs Consul")
	}
	items := map[string]string{"shop--prod--pg": "s3cret"}
	for _, f := range a.FilesResolved.Services["web"] {
		items[f.Key] = f.Item()
	}
	if got := execFileTemplate(t, plain, items); got != conf {
		t.Errorf("plain file rendered %q", got)
	}
	want := "url=postgres://flotila:s3cret@10.0.0.5:23456/pg\nhost=10.0.0.5\n"
	if got := execFileTemplate(t, withDB, items); !strings.HasPrefix(got, "url=postgres://") || !strings.Contains(got, "s3cret@10.0.0.5:23456/") || !strings.HasSuffix(got, "\nhost=10.0.0.5\n") {
		t.Errorf("db file rendered %q, want like %q", got, want)
	}
	// No files: no volumes, no meta.
	a.Services[0].Files, a.FilesResolved = nil, nil
	job = AppJob(a)
	if _, ok := job.TaskGroups[0].Tasks[0].Config["volumes"]; ok || job.Meta["flotila.files"] != "" {
		t.Fatalf("no files: %v %v", job.TaskGroups[0].Tasks[0].Config, job.Meta)
	}
}
