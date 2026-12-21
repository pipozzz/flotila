package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func filesApp() *app.App {
	a := &app.App{ID: "s--production--web", Name: "web", Project: "s", Environment: "production", Image: "nginx:1.27",
		Services: []app.Service{{Name: "web", Port: 80, Count: 1, CPU: 100, MemoryMB: 64, Health: "/", Files: []app.File{
			{Path: "/etc/nginx/nginx.conf", Content: "events {}\n"},
			{Path: "/run/key.pem", Content: "TOPSECRET", Secret: true, Mode: "0600"},
		}}}}
	for i := range a.Services[0].Files {
		f := &a.Services[0].Files[i]
		f.Hash = app.ContentHash(f.Content)
	}
	return a
}

func TestFilesExportAndPlan(t *testing.T) {
	cur := filesApp()
	entry := canonApp(cur, "")
	b, _ := json.Marshal(entry)
	if strings.Contains(string(b), "TOPSECRET") || !strings.Contains(string(b), "events {}") ||
		!strings.Contains(string(b), app.ContentHash("TOPSECRET")) {
		t.Fatalf("export %s", b)
	}
	// The export plans to no change: the secret file keeps its content.
	var e map[string]any
	remarshal(entry, &e)
	_, want, err := desiredApp(e, cur, cur.ID, "s", "production", "web", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want.Services[0].Files[1].Content != "TOPSECRET" {
		t.Fatalf("secret not kept: %+v", want.Services[0].Files)
	}
	if f := diff(canonApp(cur, ""), canonApp(want, "")); len(f) != 0 {
		t.Fatalf("round trip differs: %v", f)
	}
	// A changed secret shows as a change of the service's files.
	e["services"].([]any)[0].(map[string]any)["files"].([]any)[1].(map[string]any)["content"] = "NEW"
	if _, want, err = desiredApp(e, cur, cur.ID, "s", "production", "web", nil, nil); err != nil {
		t.Fatal(err)
	}
	if f := diff(canonApp(cur, ""), canonApp(want, "")); !slices.Equal(f, []string{"services.web.files"}) {
		t.Fatalf("diff %v", f)
	}
}

func TestFilesDeploySpec(t *testing.T) {
	old := filesApp()
	next := filesApp()
	next.Services[0].Files[1].Content = "OTHER"
	spec := deploySpec(next)
	if strings.Contains(string(spec), "OTHER") || strings.Contains(string(spec), "events {}") {
		t.Fatalf("content in the deploy record: %s", spec)
	}
	ch := specChanges(deploySpec(old), spec)
	if len(ch) != 1 || ch[0].Path != "services[web].files[/run/key.pem].content_sha256" ||
		ch[0].From != app.ContentHash("TOPSECRET") || ch[0].To != app.ContentHash("OTHER") {
		t.Fatalf("changes %+v", ch)
	}
}

func TestResolveFilesPlain(t *testing.T) {
	s := &Server{}
	a := filesApp()
	if err := s.resolveFiles(a); err != nil {
		t.Fatal(err)
	}
	rf := a.FilesResolved.Services["web"]
	if len(rf) != 2 || rf[1].Item() != "TOPSECRET" || rf[1].Mode != "0600" || a.FilesResolved.Digest == "" {
		t.Fatalf("resolved %+v", a.FilesResolved)
	}
	items := withFiles(a, "web", map[string]string{"db": "pw"})
	if items[app.FileKey("/run/key.pem")] != "TOPSECRET" || items["db"] != "pw" || len(items) != 3 {
		t.Fatalf("items %v", items)
	}
	// References need a project.
	b := filesApp()
	b.ID, b.Project = "legacy", ""
	b.Services[0].Files[0].Content = "${{api.URL}}"
	if err := s.resolveFiles(b); err == nil {
		t.Fatal("references resolved without a project")
	}
	if !fileRefsTo(b, "api") || fileRefsTo(b, "other") {
		t.Fatal("fileRefsTo")
	}
}
