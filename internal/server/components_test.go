package server

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/deploy"
	"github.com/pipozzz/flotila/internal/render"
)

// Every optional component with a job file has one embedded, and its
// variables are read with the file's defaults.
func TestComponentFiles(t *testing.T) {
	for _, c := range components {
		src := componentFile(c)
		if c.Required || c.ManagedOn != "" || c.Installer != "" {
			if src != "" {
				t.Errorf("%s: installable", c.Key)
			}
			continue
		}
		if src == "" {
			t.Errorf("%s: no embedded file %s", c.Key, c.Spec)
		}
		if !strings.Contains(src, `job "`+c.Job+`"`) {
			t.Errorf("%s: file does not define job %s", c.Key, c.Job)
		}
	}
	logs := jobVars(componentFile(componentDefs("logs")))
	want := map[string]string{"image": "string", "retention": "string", "max_disk_mb": "number"}
	if len(logs) != len(want) {
		t.Fatalf("logs vars: %+v", logs)
	}
	for _, v := range logs {
		if want[v.Name] != v.Type || v.Required || v.Default == "" {
			t.Errorf("logs var %+v", v)
		}
		if v.Name == "max_disk_mb" && !strings.Contains(v.Description, "disk") {
			t.Errorf("comment not read as description: %+v", v)
		}
	}
	edge := jobVars(componentFile(componentDefs("edge")))
	for _, v := range edge {
		if v.Name == "caddy_image" && !v.Required {
			t.Errorf("caddy_image has a default in the file: %+v", v)
		}
	}
	if img := deploy.EdgeImage(); !strings.HasPrefix(img, "ghcr.io/pipozzz/flotila-caddy:") || strings.ContainsAny(img, " \n") {
		t.Errorf("edge image %q", img)
	}
}

// The Raft snapshot job is installed by install.sh in the ops namespace:
// never installed, updated or removed from the UI, and its file puts it
// there.
func TestSnapshotComponent(t *testing.T) {
	c := componentDefs("snapshots")
	if c.Namespace != render.OpsNamespace || c.Legacy != render.SystemNamespace || c.Installer == "" || componentFile(c) != "" {
		t.Fatalf("%+v", c)
	}
	src, err := deploy.Jobs.ReadFile("jobs/snapshot.nomad.hcl")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), `job "`+c.Job+`"`) || !strings.Contains(string(src), `namespace   = "`+render.OpsNamespace+`"`) {
		t.Error("snapshot.nomad.hcl: not job flotila-snapshot in flotila-ops")
	}
	if w := legacyComponentWarning(c); !strings.Contains(w, "bootstrap.sh") || !strings.Contains(w, render.OpsNamespace) {
		t.Errorf("warning %q", w)
	}
}

func componentDefs(key string) componentDef {
	c, _ := componentByKey(key)
	return c
}

func TestHCLVarFile(t *testing.T) {
	vars := []componentVar{
		{Name: "image", Type: "string", Value: "a:1"},
		{Name: "size", Type: "number", Value: "10"},
		{Name: "on", Type: "bool", Value: "false"},
		{Name: "domain", Type: "string", Required: true},
	}
	f, used, err := hclVarFile(vars, map[string]string{"domain": `x"${y}\z`, "size": "20"})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{`image = "a:1"`, `size = 20`, `on = false`, `domain = "x\"$${y}\\z"`} {
		if !strings.Contains(f, l+"\n") {
			t.Errorf("no %s in\n%s", l, f)
		}
	}
	if used["size"] != "20" || used["domain"] != `x"${y}\z` {
		t.Errorf("used %v", used)
	}
	for _, bad := range []map[string]string{
		{"domain": ""}, {"nope": "1"}, {"size": "ten", "domain": "d"}, {"on": "yes", "domain": "d"}, {"domain": "a\nb"},
	} {
		if _, _, err := hclVarFile(vars, bad); err == nil {
			t.Errorf("%v: no error", bad)
		}
	}
}
