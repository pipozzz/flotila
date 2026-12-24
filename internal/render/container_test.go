package render

import (
	"reflect"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestAppJobContainer(t *testing.T) {
	c := &app.Container{User: "1000:1000", WorkingDir: "/srv", Init: true, Hostname: "web", ShmSizeMB: 512,
		Tmpfs:      []app.Tmpfs{{Path: "/tmp/cache", SizeMB: 128}},
		Ulimits:    map[string]string{"nofile": "65536:65536"},
		ExtraHosts: []string{"db.internal:10.0.0.5"}}
	a := &app.App{ID: "shop--prod--api", Project: "shop", Environment: "prod", Name: "api", Image: "nginx",
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, CPU: 100, MemoryMB: 64, Container: c,
				Sidecars: []app.Sidecar{{Name: "proxy", Image: "envoy", Container: &app.Container{User: "101"}}}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64},
		}}
	job := AppJob(a)
	var main, side bool
	for _, task := range job.TaskGroups[0].Tasks {
		switch task.Name {
		case "app":
			main = true
			cfg := task.Config
			if task.User != "1000:1000" || cfg["work_dir"] != "/srv" || cfg["init"] != true || cfg["hostname"] != "web" || cfg["shm_size"] != int64(512<<20) {
				t.Fatalf("app task %q %v", task.User, cfg)
			}
			wantMount := []map[string]any{{"type": "tmpfs", "target": "/tmp/cache", "readonly": false, "tmpfs_options": map[string]any{"size": int64(128 << 20)}}}
			if !reflect.DeepEqual(cfg["mount"], wantMount) {
				t.Fatalf("mount %v", cfg["mount"])
			}
			if !reflect.DeepEqual(cfg["ulimit"], []map[string]string{{"nofile": "65536:65536"}}) || !reflect.DeepEqual(cfg["extra_hosts"], []string{"db.internal:10.0.0.5"}) {
				t.Fatalf("ulimit/extra_hosts %v %v", cfg["ulimit"], cfg["extra_hosts"])
			}
		case "proxy":
			side = true
			if task.User != "101" || task.Config["init"] != nil {
				t.Fatalf("sidecar %q %v", task.User, task.Config)
			}
		}
	}
	if !main || !side {
		t.Fatal("tasks missing")
	}
	w := job.TaskGroups[1].Tasks[0]
	for _, k := range []string{"work_dir", "init", "hostname", "shm_size", "mount", "ulimit", "extra_hosts"} {
		if _, ok := w.Config[k]; ok || w.User != "" {
			t.Fatalf("worker has %s", k)
		}
	}
}

func TestAppJobContainerHardening(t *testing.T) {
	yes := true
	a := &app.App{ID: "shop--prod--api", Project: "shop", Environment: "prod", Name: "api", Image: "nginx",
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, CPU: 100, MemoryMB: 64,
				Container: &app.Container{ReadOnly: true, CapDrop: []string{"ALL"}, NoNewPrivileges: &yes, Tmpfs: []app.Tmpfs{{Path: "/run", SizeMB: 8}}},
				Sidecars:  []app.Sidecar{{Name: "proxy", Image: "envoy", Container: &app.Container{ReadOnly: true, Tmpfs: []app.Tmpfs{{Path: "/tmp", SizeMB: 16}}}}}},
			// A volume at /tmp: no automatic tmpfs over it.
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64, Volumes: []app.Volume{{Name: "scratch", Path: "/tmp"}},
				Container: &app.Container{ReadOnly: true, NoNewPrivileges: new(bool)}},
		}}
	job := AppJob(a)
	tmpfs := func(p string, mb int64) map[string]any {
		return map[string]any{"type": "tmpfs", "target": p, "readonly": false, "tmpfs_options": map[string]any{"size": mb << 20}}
	}
	for _, task := range job.TaskGroups[0].Tasks {
		cfg := task.Config
		switch task.Name {
		case "app":
			if cfg["readonly_rootfs"] != true || !reflect.DeepEqual(cfg["cap_drop"], []string{"ALL"}) ||
				!reflect.DeepEqual(cfg["security_opt"], []string{"no-new-privileges"}) {
				t.Fatalf("app task %v", cfg)
			}
			if want := []map[string]any{tmpfs("/run", 8), tmpfs("/tmp", 64)}; !reflect.DeepEqual(cfg["mount"], want) {
				t.Fatalf("mount %v", cfg["mount"])
			}
		case "proxy":
			if cfg["readonly_rootfs"] != true || cfg["security_opt"] != nil || cfg["cap_drop"] != nil {
				t.Fatalf("sidecar %v", cfg)
			}
			if want := []map[string]any{tmpfs("/tmp", 16)}; !reflect.DeepEqual(cfg["mount"], want) {
				t.Fatalf("sidecar mount %v", cfg["mount"])
			}
		}
	}
	w := job.TaskGroups[1].Tasks[0].Config
	if w["readonly_rootfs"] != true || w["mount"] != nil || w["security_opt"] != nil {
		t.Fatalf("worker %v", w)
	}
}
