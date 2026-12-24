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
		{"hardened", &Container{ReadOnly: true, CapDrop: []string{"all"}, NoNewPrivileges: new(true)}, ""},
		{"cap names", &Container{CapDrop: []string{"net_raw", "CAP_SYS_CHROOT", "MKNOD"}}, ""},
		{"cap unknown", &Container{CapDrop: []string{"SYS_ADMIN"}}, "cap_drop \"SYS_ADMIN\""},
		{"cap junk", &Container{CapDrop: []string{"a b"}}, "cap_drop"},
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

func TestContainerHardeningNormalize(t *testing.T) {
	c, err := CheckContainer(&Container{CapDrop: []string{" net_raw ", "CAP_NET_RAW", "mknod"}})
	if err != nil || !reflect.DeepEqual(c.CapDrop, []string{"NET_RAW", "MKNOD"}) {
		t.Fatalf("%v %v", c, err)
	}
	if c, _ = CheckContainer(&Container{CapDrop: []string{"NET_RAW", "all"}}); !reflect.DeepEqual(c.CapDrop, []string{"ALL"}) {
		t.Fatalf("ALL %v", c.CapDrop)
	}
	// An explicit false is kept (not empty): the service opted out.
	if c, _ = CheckContainer(&Container{NoNewPrivileges: new(false)}); c == nil || c.NNP() {
		t.Fatalf("false %v", c)
	}
	if !(&Container{ReadOnly: true, CapDrop: []string{"ALL"}, NoNewPrivileges: new(true)}).Hardened() || (&Container{ReadOnly: true}).Hardened() {
		t.Fatal("Hardened")
	}
	ro := &Container{ReadOnly: true}
	for _, c := range []struct {
		sv   Service
		want bool
	}{
		{Service{Container: ro}, true},
		{Service{Container: &Container{}}, false},
		{Service{Container: &Container{ReadOnly: true, Tmpfs: []Tmpfs{{Path: "/tmp", SizeMB: 8}}}}, false},
		{Service{Container: ro, Volumes: []Volume{{Name: "t", Path: "/tmp"}}}, false},
		{Service{Container: ro, Files: []File{{Path: "/tmp/app.conf"}}}, false},
		{Service{Container: ro, Files: []File{{Path: "/tmpx/app.conf"}}}, true},
	} {
		if got := c.sv.TmpForReadOnly(); got != c.want {
			t.Errorf("%+v: %v", c.sv, got)
		}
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

func TestDefaultNoNewPrivileges(t *testing.T) {
	old := &App{Services: []Service{
		{Name: "legacy"}, // stored before the option: stays off
		{Name: "on", Container: &Container{NoNewPrivileges: new(true)}},
		{Name: "off", Container: &Container{User: "1000", NoNewPrivileges: new(false)}},
	}}
	a := &App{Services: []Service{
		{Name: "legacy"}, {Name: "on"}, {Name: "off", Container: &Container{Init: true}},
		{Name: "new"}, {Name: "new-off", Container: &Container{NoNewPrivileges: new(false)}},
	}}
	a.DefaultNoNewPrivileges(old)
	got := map[string]string{}
	for _, sv := range a.Services {
		switch {
		case sv.Container == nil:
			got[sv.Name] = "nil"
		case sv.Container.NoNewPrivileges == nil:
			got[sv.Name] = "unset"
		default:
			got[sv.Name] = map[bool]string{true: "true", false: "false"}[*sv.Container.NoNewPrivileges]
		}
	}
	want := map[string]string{"legacy": "nil", "on": "true", "off": "false", "new": "true", "new-off": "false"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	if !a.Services[2].Container.Init {
		t.Fatal("other options lost")
	}
	// A new app: every service on.
	b := &App{Services: []Service{{Name: "web"}}}
	b.DefaultNoNewPrivileges(nil)
	if !b.Services[0].Container.NNP() {
		t.Fatal("new app")
	}
}
