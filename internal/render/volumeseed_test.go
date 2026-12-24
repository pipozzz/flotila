package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestSeedTask(t *testing.T) {
	a := &app.App{ID: "shop--prod--cms", Project: "shop", Environment: "prod", Name: "cms", Image: "ghcr.io/acme/cms:2",
		Services: []app.Service{{Name: "web", Port: 8080, Count: 1, CPU: 100, MemoryMB: 128,
			Volumes: []app.Volume{{Name: "plugins", Path: "/app/plugins", Seed: true}, {Name: "data", Path: "/data"}}}}}
	tg := AppJob(a).TaskGroups[0]
	if tg.Tasks[0].Name != app.SeedTask {
		t.Fatalf("tasks: %s first", tg.Tasks[0].Name)
	}
	st := tg.Tasks[0]
	if st.Lifecycle == nil || st.Lifecycle.Hook != "prestart" || st.Lifecycle.Sidecar || st.User != "0" || st.Config["image"] != "ghcr.io/acme/cms:2" {
		t.Fatalf("seed task %+v %v", st.Lifecycle, st.Config)
	}
	if len(st.VolumeMounts) != 1 || *st.VolumeMounts[0].Volume != "plugins" || *st.VolumeMounts[0].Destination != "/flotila-seed/plugins" {
		t.Fatalf("mounts %+v", st.VolumeMounts)
	}
	script := st.Config["args"].([]string)[0]
	if !strings.Contains(script, "cp -a /app/plugins/. /flotila-seed/plugins/") || strings.Contains(script, "/data") {
		t.Fatalf("script %s", script)
	}
	if len(st.Templates) != 1 || !strings.Contains(*st.Templates[0].EmbeddedTmpl, PullAuthTaskPath(a.ID, "web", app.SeedTask)) {
		t.Fatalf("pull auth %+v", st.Templates)
	}
	checkHostAccess(t, "seed", AppJob(a), hostAllow{})

	// Without seed volumes: no task.
	a.Services[0].Volumes[0].Seed = false
	for _, tk := range AppJob(a).TaskGroups[0].Tasks {
		if tk.Name == app.SeedTask {
			t.Fatal("a seed task without seed volumes")
		}
	}
}
