package app

import (
	"reflect"
	"strings"
	"testing"
)

func TestContainerValidate(t *testing.T) {
	for _, c := range []struct {
		name string
		c    *Container
		want string
	}{
		{"none", nil, ""},
		{"ok", &Container{User: "1000:1000", WorkingDir: "/app", Init: true, Hostname: "web-1.internal", ShmSizeMB: 1024,
			Tmpfs:      []Tmpfs{{Path: "/tmp/cache", SizeMB: 256}, {Path: "/run/app"}},
			Ulimits:    map[string]string{"nofile": "65536:65536", "nproc": "4096", "memlock": "unlimited", "core": "0"},
			ExtraHosts: []string{"db.internal:10.0.0.5", "v6.internal=fd00::5"}}, ""},
		{"named user", &Container{User: "node:node"}, ""},
		{"root", &Container{User: "root"}, "not root"},
		{"uid 0", &Container{User: "0:1000"}, "not root"},
		{"gid 0", &Container{User: "1000:0"}, ""},
		{"user shell", &Container{User: "a;b"}, "user:"},
		{"workdir", &Container{WorkingDir: "app"}, "working_dir"},
		{"workdir dots", &Container{WorkingDir: "/app/../etc"}, ""}, // cleaned to /etc
		{"hostname", &Container{Hostname: "bad_name"}, "hostname"},
		{"shm", &Container{ShmSizeMB: 5000}, "shm_size_mb"},
		{"tmpfs many", &Container{Tmpfs: []Tmpfs{{Path: "/a"}, {Path: "/b"}, {Path: "/c"}, {Path: "/d"}, {Path: "/e"}}}, "at most 4"},
		{"tmpfs proc", &Container{Tmpfs: []Tmpfs{{Path: "/proc/sys"}}}, "system directory"},
		{"tmpfs root", &Container{Tmpfs: []Tmpfs{{Path: "/"}}}, "tmpfs"},
		{"tmpfs size", &Container{Tmpfs: []Tmpfs{{Path: "/x", SizeMB: 5000}}}, "size_mb"},
		{"tmpfs twice", &Container{Tmpfs: []Tmpfs{{Path: "/x"}, {Path: "/x/"}}}, "twice"},
		{"tmpfs volume", &Container{Tmpfs: []Tmpfs{{Path: "/data"}}}, "a volume's path"},
		{"ulimit name", &Container{Ulimits: map[string]string{"rtprio": "1"}}, "one of nofile"},
		{"ulimit big", &Container{Ulimits: map[string]string{"nofile": "99999999"}}, "nofile"},
		{"ulimit soft above", &Container{Ulimits: map[string]string{"nofile": "2048:1024"}}, "soft limit"},
		{"ulimit unlimited nofile", &Container{Ulimits: map[string]string{"nofile": "unlimited"}}, "nofile"},
		{"hosts name", &Container{ExtraHosts: []string{"10.0.0.1"}}, "extra_hosts"},
		{"hosts dns", &Container{ExtraHosts: []string{"db:db.example.com"}}, "IP address"},
		{"hosts loopback", &Container{ExtraHosts: []string{"db:127.0.0.1"}}, "loopback"},
		{"hosts metadata", &Container{ExtraHosts: []string{"md:169.254.169.254"}}, "metadata"},
		{"hosts metadata v6", &Container{ExtraHosts: []string{"md:fd00:ec2::254"}}, "metadata"},
		{"hosts twice", &Container{ExtraHosts: []string{"a:10.0.0.1", "a:10.0.0.2"}}, "twice"},
	} {
		a := App{ID: MakeID("shop", "prod", "web"), Name: "web", Project: "shop", Environment: "prod", Image: "x",
			Services: []Service{{Name: "web", Count: 1, Container: c.c, Volumes: []Volume{{Name: "data", Path: "/data"}}}}}
		a.Defaults()
		err := a.Validate()
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestContainerNormalize(t *testing.T) {
	sv := Service{Name: "web", Count: 1, Container: &Container{User: " 1000 ", WorkingDir: "/app/", Hostname: "Web",
		Tmpfs:      []Tmpfs{{Path: "/tmp/x/"}},
		Ulimits:    map[string]string{"NOFILE": "1024", "memlock": "unlimited:unlimited"},
		ExtraHosts: []string{"DB=10.0.0.5", "v6:[fd00::0005]"}},
		Sidecars: []Sidecar{{Name: "side", Image: "busybox", Container: &Container{}}}}
	a := App{Services: []Service{sv}}
	a.Defaults()
	got := a.Services[0].Container
	want := &Container{User: "1000", WorkingDir: "/app", Hostname: "web", Tmpfs: []Tmpfs{{Path: "/tmp/x", SizeMB: DefaultTmpfsMB}},
		Ulimits:    map[string]string{"nofile": "1024:1024", "memlock": "-1:-1"},
		ExtraHosts: []string{"db:10.0.0.5", "v6:fd00::5"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if a.Services[0].Sidecars[0].Container != nil {
		t.Fatal("an empty container is kept")
	}
}

func TestSidecarContainerValidate(t *testing.T) {
	a := App{ID: MakeID("shop", "prod", "web"), Name: "web", Project: "shop", Environment: "prod", Image: "x",
		Services: []Service{{Name: "web", Count: 1, Sidecars: []Sidecar{{Name: "side", Image: "busybox", Container: &Container{User: "root"}}}}}}
	a.Defaults()
	if err := a.Validate(); err == nil || !strings.Contains(err.Error(), "sidecar side: container: user") {
		t.Fatalf("%v", err)
	}
}
