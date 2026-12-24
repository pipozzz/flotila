package render

import (
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestAppJobSharedVolumes(t *testing.T) {
	a := &app.App{ID: "shop--prod--cms", Project: "shop", Environment: "prod", Name: "cms", Image: "busybox",
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 1, CPU: 100, MemoryMB: 64, Volumes: []app.Volume{{Name: "uploads", Path: "/data"}, {Name: "own", Path: "/own"}}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 64, Volumes: []app.Volume{{Name: "uploads", Path: "/srv/uploads", From: "web"}}},
		}}
	job := AppJob(a)
	web, worker := job.TaskGroups[0], job.TaskGroups[1]
	want := a.VolumeName("web", "uploads")
	for _, tg := range []struct {
		name string
		src  string
		mode string
	}{
		{"web", web.Volumes["uploads"].Source, web.Volumes["uploads"].AccessMode},
		{"worker", worker.Volumes["uploads"].Source, worker.Volumes["uploads"].AccessMode},
	} {
		if tg.src != want || tg.mode != "single-node-multi-writer" {
			t.Errorf("%s claims %s (%s), want %s multi-writer", tg.name, tg.src, tg.mode, want)
		}
	}
	if m := web.Volumes["own"].AccessMode; m != "single-node-single-writer" {
		t.Errorf("an unshared volume keeps the single writer: %s", m)
	}
	if d := *worker.Tasks[0].VolumeMounts[0].Destination; d != "/srv/uploads" {
		t.Errorf("worker mounts at %s", d)
	}
}
