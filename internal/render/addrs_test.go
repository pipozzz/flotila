package render

import (
	"encoding/json"
	"strings"
	"testing"
	"text/template"

	"github.com/pipozzz/flotila/internal/app"
)

type fakeInstance struct {
	Address string
	Port    int
}

// execTemplate runs a template the way Nomad would, with the variable's
// items and the Consul catalog given.
func execTemplate(t *testing.T, tmpl string, items map[string]string, catalog map[string][]fakeInstance) string {
	t.Helper()
	vars := fakeVar{}
	for k, v := range items {
		vars[k] = fakeItem{v}
	}
	funcs := template.FuncMap{
		"nomadVar": func(string) fakeVar { return vars },
		"service":  func(name string) []fakeInstance { return catalog[name] },
		"parseJSON": func(s string) (any, error) {
			var v any
			return v, json.Unmarshal([]byte(s), &v)
		},
		"toJSON": func(v any) (string, error) {
			b, err := json.Marshal(v)
			return string(b), err
		},
	}
	tp, err := template.New("t").Funcs(funcs).Parse(tmpl)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, tmpl)
	}
	var b strings.Builder
	if err := tp.Execute(&b, nil); err != nil {
		t.Fatalf("exec: %v\n%s", err, tmpl)
	}
	return b.String()
}

func TestAddrsTemplate(t *testing.T) {
	addrs := map[string]*app.AddrEnv{
		"API": {Segments: []string{"http://", "/v1?t=s3cret"}, Refs: []app.AddrRef{{Service: "p--e--api-web", Part: "hostport"}}},
		"BOTH": {Segments: []string{"", ",", ""}, Refs: []app.AddrRef{
			{Service: "p--e--api-web", Part: "url"}, {Service: "p--e--api-grpc", Part: "port"}}},
		"HOST": {Segments: []string{"", ""}, Refs: []app.AddrRef{{Service: "p--e--api-grpc", Part: "host"}}},
	}
	tp := addrsTemplate(addrs, "nomad/jobs/p--e--front/web")
	if strings.Contains(*tp.EmbeddedTmpl, "s3cret") || *tp.ChangeMode != "restart" || !*tp.Envvars {
		t.Fatalf("template %s", *tp.EmbeddedTmpl)
	}
	out := execTemplate(t, *tp.EmbeddedTmpl, map[string]string{ResolvedAddrsKey: AddrsItem(addrs)}, map[string][]fakeInstance{
		"p--e--api-web":  {{"10.0.0.1", 21000}, {"10.0.0.2", 22000}},
		"p--e--api-grpc": {{"10.0.0.3", 23000}},
	})
	want := "API=\"http://10.0.0.1:21000/v1?t=s3cret\"\nBOTH=\"http://10.0.0.1:21000,23000\"\nHOST=\"10.0.0.3\"\n"
	if out != want {
		t.Fatalf("rendered %q, want %q", out, want)
	}
	// No healthy instance: the key is left out.
	out = execTemplate(t, *tp.EmbeddedTmpl, map[string]string{ResolvedAddrsKey: AddrsItem(addrs)}, map[string][]fakeInstance{
		"p--e--api-grpc": {{"10.0.0.3", 23000}},
	})
	if out != "HOST=\"10.0.0.3\"\n" {
		t.Fatalf("without api-web: %q", out)
	}
}

func TestAppJobAddrs(t *testing.T) {
	a := &app.App{ID: "p--e--front", Name: "front", Project: "p", Environment: "e", Image: "nginx:1.27",
		Env:      map[string]string{"API": "http://${{api.HOSTPORT}}"},
		Services: []app.Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 64}}}
	a.Resolved = &app.ResolvedEnv{Env: map[string]string{}, Addrs: map[string]*app.AddrEnv{
		"API": {Segments: []string{"http://", ""}, Refs: []app.AddrRef{{Service: "p--e--api-web", Part: "hostport"}}}}}
	a.Resolved.SetDigest()
	job := AppJob(a)
	task := job.TaskGroups[0].Tasks[0]
	var found bool
	for _, tp := range task.Templates {
		if *tp.DestPath == "secrets/addrs.env" {
			found = strings.Contains(*tp.EmbeddedTmpl, `service "p--e--api-web"`)
		}
	}
	if !found || task.Consul == nil {
		t.Fatalf("templates %+v consul %v", task.Templates, task.Consul)
	}
}

func TestFileAddrRef(t *testing.T) {
	a := &app.App{ID: "p--e--front", Name: "front", Project: "p", Environment: "e", Image: "nginx:1.27",
		Services: []app.Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 64,
			Files: []app.File{{Path: "/etc/nginx/conf.d/api.conf", Content: "upstream api { server ${{api.HOSTPORT}}; }"}}}}}
	rf := app.ResolvedFile{Path: "/etc/nginx/conf.d/api.conf", Key: app.FileKey("/etc/nginx/conf.d/api.conf"),
		Segments: []string{"upstream api { server ", "; }"},
		DBs:      []app.FileDBRef{{Addr: &app.AddrRef{Service: "p--e--api-web", Part: "hostport"}}}}
	a.FilesResolved = &app.ResolvedFiles{Services: map[string][]app.ResolvedFile{"web": {rf}}}
	job := AppJob(a)
	task := job.TaskGroups[0].Tasks[0]
	var tmpl string
	for _, tp := range task.Templates {
		if strings.Contains(*tp.EmbeddedTmpl, rf.Key) {
			tmpl = *tp.EmbeddedTmpl
			if *tp.ChangeMode != "restart" {
				t.Fatalf("change mode %s", *tp.ChangeMode)
			}
		}
	}
	if got := execFileTemplate(t, tmpl, map[string]string{rf.Key: rf.Item()}); got != "upstream api { server 10.0.0.5:23456; }" {
		t.Fatalf("rendered %q", got)
	}
	if task.Consul == nil {
		t.Fatal("no Consul access")
	}
}
