package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestPoolerJob(t *testing.T) {
	d := &app.Database{ID: "shop--production--main", Name: "main", Kind: "postgres", Version: "17-alpine", CPU: 500, MemoryMB: 512,
		Replicas: 1, Pooler: &app.DBPooler{Mode: "transaction", PoolSize: 20, MaxClients: 1000}}
	j := DBJob(d)
	if len(j.TaskGroups) != 3 || j.TaskGroups[2].Name == nil || *j.TaskGroups[2].Name != "pool" {
		t.Fatalf("groups: %d", len(j.TaskGroups))
	}
	pool := j.TaskGroups[2]
	if pool.Volumes != nil || pool.Services[0].Name != "shop--production--main--pool" {
		t.Fatalf("pool group: %+v", pool.Services[0])
	}
	s := allTemplates(j)
	for _, want := range []string{`with service "shop--production--main"`, "pool_mode = transaction", "default_pool_size = 20", `"app" "{{ .PASSWORD.Value`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	d.Pooler = nil
	if n := len(DBJob(d).TaskGroups); n != 2 {
		t.Fatalf("without pooler: %d groups", n)
	}
}

func TestPooledLink(t *testing.T) {
	a := &app.App{ID: "shop--production--web", Databases: []app.DBLink{
		{DB: "shop--production--main", Name: "main", Kind: "postgres", Env: "DATABASE_URL", Pooled: true},
	}}
	if s := *linkTemplate(a, "x").EmbeddedTmpl; !strings.Contains(s, `range service "shop--production--main--pool"`) {
		t.Fatal(s)
	}
}

func TestRotationTemplate(t *testing.T) {
	d := &app.Database{ID: "shop--production--main", Name: "main", Kind: "mysql", Version: "8.4", CPU: 500, MemoryMB: 512}
	mode := func() string {
		for _, tm := range DBJob(d).TaskGroups[0].Tasks[0].Templates {
			if *tm.DestPath == "secrets/db.env" {
				if tm.ChangeMode == nil {
					return ""
				}
				return *tm.ChangeMode
			}
		}
		return "none"
	}
	if m := mode(); m != "" {
		t.Fatalf("without rotation: %q", m)
	}
	d.Rotate = &app.Rotation{Every: "30d"}
	if m := mode(); m != "noop" {
		t.Fatalf("with rotation: %q", m)
	}
}
