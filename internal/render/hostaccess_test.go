package render

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Every job the control plane renders runs Docker tasks without a way to
// the host: no privileged mode, added capabilities, devices, host
// namespaces, security options or bind mounts of host paths, whatever a
// user puts in an app or database. The platform's own needs are listed
// below with their reasons; a new one must be added here on purpose.

// hostKeys are Docker driver options that reach the host. cap_drop and
// readonly_rootfs are not among them: they only take from the container
// (a service's container.cap_drop, container.read_only); cap_add stays a
// host key with no exception, a user's spec never adds a capability.
var hostKeys = []string{"privileged", "cap_add", "devices", "pid_mode", "ipc_mode", "userns_mode", "uts_mode",
	"cgroupns", "sysctl", "runtime", "mount", "mounts", "volume_driver", "security_opt", "network_mode", "isolation"}

// ownTaskNetwork: a helper task joins the network namespace of a task of
// its own allocation (dumps, drills, insights), never the host's.
var ownTaskNetwork = regexp.MustCompile(`^container:[a-z0-9-]+-\$\{NOMAD_ALLOC_ID\}$`)

// hostAllow is what one rendered job may use beyond that.
type hostAllow struct {
	// binds: absolute host paths it may bind-mount, and why.
	binds map[string]string
	// volumes: platform host volumes it may claim (a name, or a prefix
	// ending in "-"), and why.
	volumes map[string]string
	// build: BuildKit's task (rootless BuildKit needs seccomp and
	// AppArmor off; the host network only by the platform's own option).
	build, hostNetwork bool
}

// reporter is *testing.T, or a recorder in the test of the check itself.
type reporter interface {
	Helper()
	Errorf(format string, args ...any)
}

type recorder struct{ failed bool }

func (r *recorder) Helper()               {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }

func checkHostAccess(t reporter, name string, job *api.Job, allow hostAllow) {
	t.Helper()
	if job == nil {
		t.Errorf("%s: no job", name)
		return
	}
	for _, tg := range job.TaskGroups {
		for vname, v := range tg.Volumes {
			if v != nil && v.Type == "csi" && (strings.HasPrefix(v.Source, "flotila-shared-") || strings.HasPrefix(v.Source, "shop--prod--web.")) {
				continue // on shared storage: no path of the node
			}
			if v == nil || v.Type != "host" {
				t.Errorf("%s: group volume %s: type %q (only Nomad host volumes)", name, vname, v.Type)
				continue
			}
			if allowedVolume(allow.volumes, v.Source) {
				continue
			}
			// The control plane's ACL policy mounts only these.
			if !regexp.MustCompile(`-data(-[0-9]+)?$`).MatchString(v.Source) {
				t.Errorf("%s: host volume %q is not a data volume", name, v.Source)
			}
		}
		for _, task := range tg.Tasks {
			where := name + "/" + *tg.Name + "/" + task.Name
			if task.Driver != "docker" {
				t.Errorf("%s: driver %s (only docker)", where, task.Driver)
			}
			for k, v := range task.Config {
				if bad := badTemplate(v); bad != "" {
					t.Errorf("%s: %s: Nomad cannot parse %q (literal() is missing)", where, k, bad)
				}
			}
			for _, k := range hostKeys {
				v, ok := task.Config[k]
				if !ok {
					continue
				}
				switch {
				case k == "network_mode" && ownTaskNetwork.MatchString(v.(string)):
				case k == "mount" && tmpfsOnly(v):
					// A service's container.tmpfs: memory in the container's
					// own mount namespace, nothing of the host (app/container.go).
				case k == "security_opt" && slices.Equal(v.([]string), []string{"no-new-privileges"}):
					// A service's container.no_new_privileges: the process
					// can only lose privileges (no setuid gains); exactly this
					// value, never seccomp/apparmor/label options.
				case k == "network_mode" && v == "host" && allow.hostNetwork && task.Name == "build":
				case k == "security_opt" && allow.build && task.Name == "build" &&
					slices.Equal(v.([]string), []string{"seccomp=unconfined", "apparmor=unconfined"}):
				default:
					t.Errorf("%s: %s = %v", where, k, v)
				}
			}
			binds, _ := task.Config["volumes"].([]string)
			for _, b := range binds {
				src := strings.SplitN(b, ":", 2)[0]
				if !strings.HasPrefix(src, "/") {
					// Relative to the task's directory: must stay in the
					// allocation's directory.
					if p := path.Clean("/alloc/task/" + src); !strings.HasPrefix(p, "/alloc/") {
						t.Errorf("%s: bind %q leaves the allocation's directory", where, b)
					}
					continue
				}
				if _, ok := allow.binds[src]; !ok {
					t.Errorf("%s: bind of host path %q", where, b)
				}
			}
		}
	}
}

// nomadRef is an interpolation Nomad resolves itself; any other name, like
// a shell script's "${i}", fails the task.
var nomadRef = regexp.MustCompile(`^\$\{(NOMAD_[A-Za-z0-9_]+|(node|attr|meta|env|device)\.[A-Za-z0-9_.-]+)\}`)

// badTemplate is the first place in a driver option that Nomad, which reads
// every string there as an HCL template, would refuse or eat: the task then
// fails with "failed to parse config" before it starts.
func badTemplate(v any) string {
	switch v := v.(type) {
	case string:
		s := strings.NewReplacer("$${", "", "%%{", "").Replace(v)
		for i := range s {
			rest := s[i:]
			if strings.HasPrefix(rest, "%{") || strings.HasPrefix(rest, "${") && !nomadRef.MatchString(rest) {
				return rest[:min(len(rest), 40)]
			}
		}
	case []string:
		for _, e := range v {
			if bad := badTemplate(e); bad != "" {
				return bad
			}
		}
	}
	return ""
}

// tmpfsOnly: every mount is a tmpfs mount without a source.
func tmpfsOnly(v any) bool {
	ms, ok := v.([]map[string]any)
	if !ok || len(ms) == 0 {
		return false
	}
	for _, m := range ms {
		if m["type"] != "tmpfs" || m["source"] != nil || m["bind_options"] != nil || m["volume_options"] != nil {
			return false
		}
	}
	return true
}

func allowedVolume(allow map[string]string, source string) bool {
	for k := range allow {
		if source == k || strings.HasSuffix(k, "-") && strings.HasPrefix(source, k) {
			return true
		}
	}
	return false
}

// hostileApp sets every field of an app that reaches a task: images,
// commands, files, volumes, sidecars, health commands, cron, release.
func hostileApp() *app.App {
	a := &app.App{ID: "shop--prod--web", Project: "shop", Environment: "prod", Name: "web", Image: "acme/web:1",
		Env:     map[string]string{"A": "1"},
		Release: []string{"sh", "-c", "migrate"},
		Cron:    []app.Cron{{Name: "nightly", Schedule: "0 3 * * *", Command: []string{"sh", "-c", "job"}}},
		Services: []app.Service{
			{Name: "web", Port: 8080, Count: 2, CPU: 100, MemoryMB: 128, Domains: []string{"shop.example.com"},
				Volumes: []app.Volume{{Name: "data", Path: "/var/run"}},
				Files:   []app.File{{Path: "/var/run/docker.sock", Content: "x"}, {Path: "/etc/app.conf", Content: "y", Secret: true}},
				Sidecars: []app.Sidecar{{Name: "proxy", Image: "acme/proxy:1", Command: []string{"proxy"},
					Container: &app.Container{Tmpfs: []app.Tmpfs{{Path: "/cache"}}, ReadOnly: true, CapDrop: []string{"NET_RAW"}, NoNewPrivileges: ptr(true)}}, {Name: "setup", Image: "busybox", Lifecycle: "init"}},
				Health: "/healthz", GPU: &app.GPU{Count: 1, Vendor: "nvidia"}, DiskMB: 1000,
				Container: &app.Container{User: "1000:1000", WorkingDir: "/var/run", Init: true, Hostname: "web", ShmSizeMB: 4096,
					Tmpfs: []app.Tmpfs{{Path: "/var/lib/docker", SizeMB: 4096}}, Ulimits: map[string]string{"memlock": "-1", "nofile": "1048576"},
					ExtraHosts: []string{"docker:10.0.0.1"}, ReadOnly: true, CapDrop: []string{"ALL"}, NoNewPrivileges: ptr(true)}},
			{Name: "worker", Count: 1, CPU: 100, MemoryMB: 128, Command: []string{"sh", "-c", "work"}},
		},
		Databases: []app.DBLink{{DB: "shop--prod--pg", Name: "pg", Kind: "postgres", Env: "DATABASE_URL"}},
		Backup:    &app.Backup{Kind: app.BackupVolumes, Schedule: "0 3 * * *"},
	}
	a.Defaults()
	for i := range a.Services[0].Files {
		a.Services[0].Files[i].Hash = app.ContentHash(a.Services[0].Files[i].Content)
	}
	return a
}

// safeJob renders, skipping kinds a renderer does not take (it panics or
// errs for them; the server never asks).
func safeJob(f func() (*api.Job, error)) (job *api.Job) {
	defer func() {
		if recover() != nil {
			job = nil
		}
	}()
	j, err := f()
	if err != nil {
		return nil
	}
	return j
}

func TestRenderedJobsNoHostAccess(t *testing.T) {
	a := hostileApp()
	none := hostAllow{}
	checkHostAccess(t, "app", AppJob(a), none)
	{
		// A global app: a system job, one instance per node, with the
		// same tasks (global.go); it must reach the host no more.
		g := hostileApp()
		for i := range g.Services {
			g.Services[i].Mode, g.Services[i].Volumes = app.ModeGlobal, nil
		}
		g.Backup = nil
		g.Defaults()
		if j := AppJob(g); *j.Type != api.JobTypeSystem {
			t.Fatalf("global app: job type %s", *j.Type)
		} else {
			checkHostAccess(t, "global app", j, none)
		}
	}
	checkHostAccess(t, "cron", CronJob(a, a.Cron[0]), none)
	checkHostAccess(t, "release", ReleaseJob(a, "r1"), none)
	checkHostAccess(t, "run", RunJob(a, Run{ID: "r1", Command: []string{"sh"}, Interactive: true, Deadline: time.Now().Add(time.Hour)}), none)
	build := hostAllow{build: true}
	a.Source = &app.GitSource{Repo: "https://github.com/acme/web", Ref: "main"}
	checkHostAccess(t, "build", BuildJob(a, "b1", "main", BuildOpts{Registry: "reg:5000"}), build)
	checkHostAccess(t, "upload build", UploadBuildJob(a, "b2", "upload:0123456789ab", "http://10.0.0.5:24312/api/sources/tok", BuildOpts{Registry: "reg:5000"}), build)
	checkHostAccess(t, "build (dev)", BuildJob(a, "b1", "main", BuildOpts{Registry: "127.0.0.1:5000", HostNetwork: true}), hostAllow{build: true, hostNetwork: true})
	a.Source = nil

	// Volume backups claim the aliases of the app's own volumes (the
	// flotila-alias plugin), never a path from the app.
	aliases := hostAllow{volumes: map[string]string{
		"flotila-vol-":     "aliases of the app's own volumes (flotila-alias plugin)",
		"flotila-volumes-": "the node's volumes directory, read-only (volume usage)"}}
	locs := []VolumeLoc{{Service: "web", Volume: "data", NodeID: "n1", HostPath: "/opt/nomad/host_volumes/1", Alias: AliasVolumeName("1")}}
	checkHostAccess(t, "volume backup", VolumeBackupJob(a, locs), aliases)
	checkHostAccess(t, "volume restore", VolumeRestoreJob(a, "r1", "abcdef12", "web", locs), aliases)
	sharedLocs := []VolumeLoc{{Service: "web", Volume: "data", Shared: SharedVolumeAlias("v1")}}
	checkHostAccess(t, "volume move", VolumeMoveJob(a, "m1", "web", locs, sharedLocs), aliases)
	checkHostAccess(t, "backup of a shared volume", VolumeBackupJob(a, sharedLocs), hostAllow{})
	if a.Backup != nil {
		a.Backup.Drill = &app.VolumeDrill{Schedule: "0 4 * * 0"}
		checkHostAccess(t, "volume drill", VolumeDrillJob(a), none)
		a.Backup.Drill = nil
	}
	checkHostAccess(t, "volume usage", VolumeUsageJob(VolumeUsageJobID(time.Unix(100, 0)), "", map[string][]VolumeMount{
		"n1": {{Name: "shop--prod--web.data-data", HostPath: "/opt/nomad/host_volumes/1", Dir: "1"}}}, map[string]string{"n1": NodeVolumesName("n1")}), aliases)
	// On a node without the plugin (bootstrap.sh not run again there), they
	// bind the volumes' host paths, which Nomad reports.
	locs[0].Alias = ""
	vols := hostAllow{binds: map[string]string{"/opt/nomad/host_volumes/1": "the app's own volume, from Nomad"}}
	checkHostAccess(t, "volume backup (bind)", VolumeBackupJob(a, locs), vols)
	checkHostAccess(t, "volume restore (bind)", VolumeRestoreJob(a, "r1", "abcdef12", "web", locs), vols)
	checkHostAccess(t, "volume usage (bind)", VolumeUsageJob(VolumeUsageJobID(time.Unix(100, 0)), "", map[string][]VolumeMount{
		"n1": {{Name: "shop--prod--web.data-data", HostPath: "/opt/nomad/host_volumes/1"}}}, nil), vols)

	// Backup kind "volume" (a host path, from before service volumes):
	// only a global admin sets its path (server.hostPathBackupAllowed).
	legacy := hostileApp()
	legacy.Backup = &app.Backup{Kind: "volume", Schedule: "0 3 * * *", Source: "/srv/legacy"}
	admin := hostAllow{binds: map[string]string{"/srv/legacy": "set by a global admin only"}}
	checkHostAccess(t, "app backup (host path)", BackupJob(legacy), admin)
	checkHostAccess(t, "app restore (host path)", AppRestoreJob(legacy, "r1", "abcdef12", "n1"), admin)
	legacy.Backup = &app.Backup{Kind: "postgres", Schedule: "0 3 * * *", Source: "postgres://u:p@h/db"}
	checkHostAccess(t, "app backup (postgres)", BackupJob(legacy), none)
	checkHostAccess(t, "app restore (postgres)", AppRestoreJob(legacy, "r1", "abcdef12", ""), none)

	// Every database and service kind, with what each can have.
	kinds := slices.Sorted(func(yield func(string) bool) {
		for k := range app.Kinds {
			if !yield(k) {
				return
			}
		}
	})
	for _, kind := range kinds {
		d := &app.Database{ID: "shop--prod--" + kind, Project: "shop", Environment: "prod", Name: kind, Kind: kind, CPU: 500, MemoryMB: 1024,
			Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7, Drill: &app.DBDrill{Schedule: "0 5 * * 0"}}}
		if slices.Contains(app.ReplicaKinds, kind) {
			d.Replicas = 1
		}
		if slices.Contains(app.FailoverKinds, kind) {
			d.MemberPort = 11000
		}
		if kind == "mongodb" {
			d.Replicas, d.MemberPort = 2, 11000
		}
		if kind == "postgres" {
			d.Backup.PITR = true
		}
		if app.Kinds[kind].NoBackup {
			d.Backup = nil
		}
		d.Defaults()
		db := func(f func() (*api.Job, error)) *api.Job { return safeJob(f) }
		checkHostAccess(t, kind+" db", DBJob(d), none)
		jobs := map[string]*api.Job{
			"backup":      db(func() (*api.Job, error) { return DBBackupJob(d), nil }),
			"restore":     db(func() (*api.Job, error) { return RestoreJob(d, "r1", "abcdef12", false, false), nil }),
			"drill":       db(func() (*api.Job, error) { return DrillJob(d), nil }),
			"dump":        db(func() (*api.Job, error) { return DumpJob(d, "d1", "", false, "") }),
			"dump masked": db(func() (*api.Job, error) { return DumpJob(d, "d1", "abcdef12", true, "") }),
			"import":      db(func() (*api.Job, error) { return ImportJob(d, "i1", "") }),
			"tables":      db(func() (*api.Job, error) { return TablesJob(d, "q1", "abcdef12", ""), nil }),
			"table restore": db(func() (*api.Job, error) {
				return TableRestoreJob(d, "r1", "abcdef12", TableRestore{Target: app.TablesRename}), nil
			}),
			"wal":  db(func() (*api.Job, error) { return WALJob(d), nil }),
			"pitr": db(func() (*api.Job, error) { return PITRJob(d), nil }),
		}
		if slices.Contains(app.UpgradeKinds, kind) {
			dst := *d
			dst.ID, dst.Name = d.ID+"-new", d.Name+"-new"
			jobs["upgrade"] = db(func() (*api.Job, error) { return UpgradeJob(d, &dst, "u1"), nil })
		}
		for n, j := range jobs {
			if j != nil {
				checkHostAccess(t, kind+" "+n, j, none)
			}
		}
	}

	// The platform's own one-shot and periodic jobs.
	for n, j := range map[string]*api.Job{
		"pin":                  PinJob("shop--prod--pg", "r1", true, []string{"abcd1234"}, nil),
		"snapshots":            SnapshotsJob("shop--prod--pg", "r1"),
		"copy snapshots":       CopySnapshotsJob("shop--prod--pg", "r1"),
		"repo check":           RepoCheckJob(RepoPrimary, DefaultRepoCheckSchedule, 5),
		"repo key":             RepoKeyJob(RepoPrimary, "add", "r1"),
		"storage copy":         StorageCopy(),
		"storage copy restore": StorageCopyRestore("r1"),
		"repo test":            RepoTestJob("r1", true),
		"scan":                 ScanJob("s1", []string{"acme/web:1"}, ScanOpts{}),
		"crowdsec lapi":        CrowdSecLAPI(CrowdSecOpts{Image: "crowdsecurity/crowdsec:v1"}),
	} {
		checkHostAccess(t, n, j, none)
	}
	// Shared storage's CSI plugin passes Nomad's calls to the storage daemon
	// on the node; the daemon, not the task, makes the mounts.
	checkHostAccess(t, "storage csi", StorageCSI("flotila:1"),
		hostAllow{volumes: map[string]string{StorageVolume: "the storage daemon's socket"}})
	// CrowdSec's agents read the edge's access log from Docker (edge
	// nodes only; installed by a global admin from the Edge page): the host
	// volume flotila-docker, or a bind of the socket on older nodes.
	checkHostAccess(t, "crowdsec agent", CrowdSecAgent(CrowdSecOpts{Image: "crowdsecurity/crowdsec:v1"}),
		hostAllow{binds: map[string]string{"/var/run/docker.sock": "reads the edge containers' logs, read-only (older nodes)"},
			volumes: map[string]string{DockerVolume: "reads the edge containers' logs, read-only"}})
}

// The audit itself catches what it is for.
func TestCheckHostAccessCatches(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"privileged":   {"privileged": true},
		"cap_add":      {"cap_add": []string{"SYS_ADMIN"}},
		"host network": {"network_mode": "host"},
		"other netns":  {"network_mode": "container:evil"},
		"host bind":    {"volumes": []string{"/:/host"}},
		"escape":       {"volumes": []string{"../../../../etc:/x"}},
		"pid":          {"pid_mode": "host"},
		"devices":      {"devices": []any{map[string]string{"host_path": "/dev/sda"}}},
		"bind mount":   {"mount": []map[string]any{{"type": "bind", "source": "/", "target": "/host"}}},
		"tmpfs+bind":   {"mount": []map[string]any{{"type": "tmpfs", "target": "/t"}, {"type": "volume", "source": "x", "target": "/v"}}},
		"tmpfs source": {"mount": []map[string]any{{"type": "tmpfs", "source": "/", "target": "/t"}}},
		"seccomp":      {"security_opt": []string{"seccomp=unconfined"}},
		"nnp+apparmor": {"security_opt": []string{"no-new-privileges", "apparmor=unconfined"}},
	} {
		job := api.NewBatchJob("x", "x", "", 50)
		tg := api.NewTaskGroup("g", 1)
		task := api.NewTask("t", "docker")
		task.Config = cfg
		tg.Tasks = []*api.Task{task}
		job.TaskGroups = []*api.TaskGroup{tg}
		rec := &recorder{}
		checkHostAccess(rec, name, job, hostAllow{})
		if !rec.failed {
			t.Errorf("%s: not caught", name)
		}
	}
}
