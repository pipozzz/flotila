package server

import (
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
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
	// Encryption (#590): the meta snapshotEncryption reads.
	for _, want := range []string{`"flotila.encryption" = var.recipient != "" ? "age" : "none"`, `"flotila.recipient"  = var.recipient`, `SNAPSHOT_RECIPIENT = var.recipient`, "snapshot encrypt -r"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("snapshot.nomad.hcl lacks %s", want)
		}
	}
}

func TestSnapshotEncryption(t *testing.T) {
	rcpt := "age1dw66462s4w38frynmdcyxd8dlk08zkpvf9dy9pspjrjxyvytdyds2n8jkg"
	for _, tc := range []struct {
		meta      map[string]string
		enc, rcpt string
	}{
		{nil, "none", ""},
		{map[string]string{"flotila": "snapshot"}, "none", ""},
		{map[string]string{"flotila.encryption": "none", "flotila.recipient": ""}, "none", ""},
		{map[string]string{"flotila.encryption": "age", "flotila.recipient": ""}, "none", ""},
		{map[string]string{"flotila.encryption": "age", "flotila.recipient": rcpt}, "age", rcpt},
	} {
		enc, r := snapshotEncryption(&api.Job{Meta: tc.meta})
		if enc != tc.enc || r != tc.rcpt {
			t.Errorf("%v: %s %s", tc.meta, enc, r)
		}
	}
	if got := shortRecipient(rcpt); got != "age1dw66462s…ds2n8jkg"[:len("age1dw66462s…")]+rcpt[len(rcpt)-6:] {
		t.Errorf("short %q", got)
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

func TestNewestPerNode(t *testing.T) {
	al := func(id, node, group string, version, index uint64) *api.AllocationListStub {
		return &api.AllocationListStub{ID: id, NodeID: node, TaskGroup: group, JobVersion: version, CreateIndex: index}
	}
	got := newestPerNode([]*api.AllocationListStub{al("failed", "n1", "caddy", 2, 5), al("now", "n1", "caddy", 2, 9), al("old", "n1", "caddy", 1, 10),
		al("probe", "n1", "probe", 2, 5), al("other", "n2", "caddy", 2, 5)}, 2)
	ids := map[string]bool{}
	for _, a := range got {
		ids[a.ID] = true
	}
	if len(got) != 3 || !ids["now"] || !ids["probe"] || !ids["other"] {
		t.Fatal(ids)
	}
}

// The Components page names the component's own image, not its helper's
// (the registry's prestart copy task).
func TestMainImage(t *testing.T) {
	task := func(name, image string, lc *api.TaskLifecycle) *api.Task {
		return &api.Task{Name: name, Lifecycle: lc, Config: map[string]any{"image": image}}
	}
	pre := &api.TaskLifecycle{Hook: "prestart"}
	job := func(ts ...*api.Task) *api.Job { return &api.Job{TaskGroups: []*api.TaskGroup{{Tasks: ts}}} }
	if got := mainImage(job(task("copy", "rclone:1", pre), task("registry", "zot:2", nil))); got != "zot:2" {
		t.Errorf("registry: %q", got)
	}
	if got := mainImage(job(task("only", "x:1", pre))); got != "x:1" {
		t.Errorf("only a helper: %q", got)
	}
	if got := mainImage(&api.Job{}); got != "" {
		t.Errorf("empty: %q", got)
	}
}
