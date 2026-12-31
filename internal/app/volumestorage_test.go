package app

import (
	"strings"
	"testing"
)

func storages(a *App) string {
	var l []string
	for _, sv := range a.Services {
		for _, v := range sv.Volumes {
			l = append(l, sv.Name+"/"+v.Name+"="+v.Storage)
		}
	}
	return strings.Join(l, " ")
}

func TestDefaultVolumeStorage(t *testing.T) {
	svc := func(name string, vols ...Volume) Service { return Service{Name: name, Volumes: vols} }
	old := &App{Services: []Service{svc("web", Volume{Name: "a"}), svc("job", Volume{Name: "a", Storage: "shared"})}}
	for _, c := range []struct {
		name  string
		in    []Service
		old   *App
		ready bool
		want  string
	}{
		{"new, ready", []Service{svc("web", Volume{Name: "a"}, Volume{Name: "b"})}, nil, true, "web/a=shared web/b=shared"},
		{"new, not set up", []Service{svc("web", Volume{Name: "a"})}, nil, false, "web/a="},
		{"asked for the node", []Service{svc("web", Volume{Name: "a", Storage: "node"}, Volume{Name: "b"})}, nil, true, "web/a= web/b="},
		{"kept", []Service{svc("web", Volume{Name: "a"}), svc("job", Volume{Name: "a"})}, old, true, "web/a= job/a=shared"},
		{"a second volume follows the first", []Service{svc("web", Volume{Name: "b"}, Volume{Name: "a"}), svc("job", Volume{Name: "b"}, Volume{Name: "a"})}, old, true,
			"web/b= web/a= job/b=shared job/a=shared"},
		{"several services", []Service{svc("web", Volume{Name: "a"}), svc("job", Volume{Name: "a", From: "web"})}, nil, true, "web/a= job/a="},
	} {
		a := &App{Services: c.in}
		asked := 0
		a.DefaultVolumeStorage(c.old, func() bool { asked++; return c.ready })
		if got := storages(a); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if c.old != nil && asked > 0 {
			t.Errorf("%s: the cluster was asked", c.name)
		}
	}
}

func TestVolumeStorageRules(t *testing.T) {
	base := func(web, job []Volume) *App {
		a := &App{ID: "p--e--n", Project: "p", Environment: "e", Name: "n", Image: "nginx:1", Services: []Service{
			{Name: "web", Port: 80, Count: 1, Volumes: web}, {Name: "job", Count: 1, Volumes: job}}}
		a.Defaults()
		return a
	}
	for _, c := range []struct {
		web, job []Volume
		err      string
	}{
		{[]Volume{{Name: "a", Path: "/a", Storage: "shared"}}, nil, ""},
		{[]Volume{{Name: "a", Path: "/a", Storage: "shared", SizeGB: 5, ReadOnly: true}}, nil, ""},
		{[]Volume{{Name: "a", Path: "/a", SizeGB: 5}}, nil, "only on shared storage"},
		{[]Volume{{Name: "a", Path: "/a", Storage: "shared", SizeGB: -1}}, nil, "size_gb must be"},
		{[]Volume{{Name: "a", Path: "/a", Storage: "nfs"}}, nil, "node or shared"},
		{[]Volume{{Name: "a", Path: "/a", Storage: "shared"}, {Name: "b", Path: "/b"}}, nil, "all on shared storage or all on a node"},
		{[]Volume{{Name: "a", Path: "/a", Storage: "shared"}}, []Volume{{Name: "a", Path: "/a", From: "web"}}, "one service mounts at a time"},
		{[]Volume{{Name: "a", Path: "/a"}}, []Volume{{Name: "a", Path: "/a", From: "web", Storage: "node"}}, "leave it out"},
	} {
		err := base(c.web, c.job).Validate()
		if (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%+v %+v: %v, want %q", c.web, c.job, err, c.err)
		}
	}
	// Several instances on the same files: only on shared storage, and only
	// when the service says so.
	for _, c := range []struct {
		storage    string
		concurrent bool
		err        string
	}{{"shared", true, ""}, {"shared", false, "set concurrent_volumes"}, {"", true, "only for volumes on shared storage"}} {
		a := base([]Volume{{Name: "a", Path: "/a", Storage: c.storage}}, nil)
		sv := a.Service("web")
		sv.ConcurrentVolumes, sv.Count = c.concurrent, 3
		sv.Autoscale = &Autoscale{Min: 2, Max: 5, CPU: 70}
		sv.Deploy = &DeployStrategy{Strategy: StrategyCanary}
		if err := a.Validate(); (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%+v: %v", c, err)
		}
		if sv.OneWriter() != (c.err != "") {
			t.Errorf("%+v: one writer: %v", c, sv.OneWriter())
		}
	}
	old, now := base([]Volume{{Name: "a", Path: "/a"}}, nil), base([]Volume{{Name: "a", Path: "/b", Storage: "shared"}}, nil)
	if s, v, to := now.StorageChanged(old); s != "web" || v != "a" || to != "shared" {
		t.Error(s, v, to)
	}
	if s, _, _ := old.StorageChanged(old); s != "" {
		t.Error("changed:", s)
	}
	old.VolumeMove = &VolumeMove{Service: "web", Status: "copying"}
	if !old.RestoringService("web") || old.RestoringService("job") {
		t.Error("the service moved is not held")
	}
	old.VolumeMove.Status = "done"
	if old.RestoringService("web") {
		t.Error("held after the move")
	}
}
