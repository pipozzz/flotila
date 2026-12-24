package app

import (
	"strings"
	"testing"
)

func sharedApp(worker []Volume) App {
	return App{ID: MakeID("shop", "prod", "cms"), Name: "cms", Project: "shop", Environment: "prod", Image: "x",
		Services: []Service{
			{Name: "web", Port: 8080, Count: 1, Volumes: []Volume{{Name: "uploads", Path: "/data", UID: 1000}}},
			{Name: "worker", Count: 1, Volumes: worker},
		}}
}

func TestSharedVolumesValidate(t *testing.T) {
	for _, c := range []struct {
		name string
		vols []Volume
		mod  func(a *App)
		want string
	}{
		{"ok", []Volume{{Name: "uploads", Path: "/srv/uploads", From: "web"}}, nil, ""},
		{"own and shared", []Volume{{Name: "uploads", Path: "/u", From: "web"}, {Name: "cache", Path: "/c"}}, nil, ""},
		{"self", []Volume{{Name: "uploads", Path: "/u", From: "worker"}}, nil, "its own volume"},
		{"no service", []Volume{{Name: "uploads", Path: "/u", From: "api"}}, nil, "no such service"},
		{"no volume", []Volume{{Name: "media", Path: "/u", From: "web"}}, nil, "has no volume media"},
		{"uid", []Volume{{Name: "uploads", Path: "/u", From: "web", UID: 33}}, nil, "uid is the owning"},
		{"chain", []Volume{{Name: "uploads", Path: "/u", From: "web"}}, func(a *App) {
			a.Services = append(a.Services, Service{Name: "cron", Count: 1, Volumes: []Volume{{Name: "uploads", Path: "/u", From: "worker"}}})
		}, "name the owner web"},
		{"pool", []Volume{{Name: "uploads", Path: "/u", From: "web"}}, func(a *App) {
			a.Services[1].Placement = &Placement{Pool: "gpu"}
		}, "node pool of web"},
		{"default pool", []Volume{{Name: "uploads", Path: "/u", From: "web"}}, func(a *App) {
			a.Services[1].Placement = &Placement{Pool: "default"}
		}, ""},
		{"count", []Volume{{Name: "uploads", Path: "/u", From: "web"}}, func(a *App) { a.Services[1].Count = 2 }, "one instance"},
	} {
		a := sharedApp(c.vols)
		if c.mod != nil {
			c.mod(&a)
		}
		a.Defaults()
		err := a.Validate()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestSharedVolumesHelpers(t *testing.T) {
	a := sharedApp([]Volume{{Name: "uploads", Path: "/srv", From: "web"}, {Name: "cache", Path: "/c"}})
	web, worker := a.Services[0], a.Services[1]
	if got, want := a.VolumeSource("worker", worker.Volumes[0]), a.VolumeName("web", "uploads"); got != want {
		t.Errorf("source %s, want %s", got, want)
	}
	if got := a.VolumeSource("worker", worker.Volumes[1]); got != a.VolumeName("worker", "cache") {
		t.Errorf("own source %s", got)
	}
	if !a.VolumeShared("web", web.Volumes[0]) || !a.VolumeShared("worker", worker.Volumes[0]) || a.VolumeShared("worker", worker.Volumes[1]) {
		t.Error("shared flags")
	}
	if b := a.VolumeBorrowers("web", "uploads"); len(b) != 1 || b[0] != "worker" {
		t.Errorf("borrowers %v", b)
	}
	if n := len(worker.OwnVolumes()); n != 1 || a.SharedVolumeCount() != 1 {
		t.Errorf("own %d shared %d", n, a.SharedVolumeCount())
	}
	if u := AppUsage(&a); u.Volumes != 2 {
		t.Errorf("usage counts %d volumes, want 2 (the shared one once)", u.Volumes)
	}
	a.Restoring = &VolumeRestore{Service: "web"}
	if !a.RestoringService("worker") || !a.RestoringService("web") {
		t.Error("a restore of web holds the service sharing its volume")
	}
	a.Restoring, a.Filling = nil, []string{"web"}
	if !a.RestoringService("worker") {
		t.Error("filling web holds worker")
	}
	a.Filling = []string{"worker"}
	if a.RestoringService("web") {
		t.Error("filling worker does not hold web")
	}
}
