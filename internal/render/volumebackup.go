package render

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// ServiceTag prefixes the snapshot tag naming the service whose volumes a
// snapshot holds (backup kind volumes).
const ServiceTag = "flotila-svc="

// VolumeLoc is where a service volume lives: its node and the directory
// the mkdir plugin made for it (the host volume's host path). Alias names
// its alias in the system namespace (AliasVolumeName) when the node has
// the flotila-alias plugin; without one the host path is bind-mounted.
type VolumeLoc struct {
	Service, Volume string
	NodeID          string
	HostPath        string
	Alias           string
}

// VolumeBackupJob renders the periodic backup of an app's service volumes
// (backup kind volumes): one task group per service, on the node its
// volumes are on, with each volume's alias claimed read-only (the running
// service holds the volume's own claim), or its host path bind-mounted
// read-only on a node without the alias plugin. Each group backs up /data/<service> as one snapshot
// tagged with the app, the service and the node. The data is copied while
// the service runs: files are as they were when restic read them.
func VolumeBackupJob(a *app.App, locs []VolumeLoc) *api.Job {
	b := a.Backup
	id := BackupJobID(a.ID)
	base := newBackup(id, a.ID, b.Schedule)
	job := base.job
	byService := map[string][]VolumeLoc{}
	for _, l := range locs {
		byService[l.Service] = append(byService[l.Service], l)
	}
	services := make([]string, 0, len(byService))
	for svc := range byService {
		services = append(services, svc)
	}
	sort.Strings(services)
	for _, svc := range services {
		vols := byService[svc]
		tg := api.NewTaskGroup(svc, 1)
		tg.RestartPolicy = base.tg.RestartPolicy
		tg.ReschedulePolicy = base.tg.ReschedulePolicy
		tg.Constraints = []*api.Constraint{{LTarget: "${node.unique.id}", Operand: "=", RTarget: vols[0].NodeID}}
		tags := fmt.Sprintf(`--tag %s --tag %s%s`, a.ID, ServiceTag, svc)
		// Groups run at the same time: the first run's init may race
		// (retried), prunes wait for each other's lock.
		script := fmt.Sprintf(`set -e; restic cat config >/dev/null 2>&1 || restic init || restic cat config >/dev/null; `+
			StatsBackup(`--host flotila %[1]s --tag "`+NodeTag+`$NODE" /data/%[2]s`)+
			`restic forget --retry-lock 10m --host flotila %[1]s --keep-daily %[3]d `+KeepPinned+` --prune`, tags, svc, b.KeepDaily)
		t := api.NewTask("restic", "docker").
			SetConfig("image", resticImage).
			SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
			SetConfig("args", batchScript(script))
		var binds []string
		for _, l := range vols {
			dir := "/data/" + svc + "/" + l.Volume
			if l.Alias != "" {
				aliasMount(tg, t, "vol-"+l.Volume, l.Alias, dir, true)
			} else {
				binds = append(binds, l.HostPath+":"+dir+":ro")
			}
		}
		if len(binds) > 0 {
			t.SetConfig("volumes", binds)
		}
		t.Env = map[string]string{"NODE": "${node.unique.name}"}
		// No variable of its own (no SOURCE): only the repository's.
		t.Templates = []*api.Template{{EmbeddedTmpl: ptr(repoCreds + optVar(id)), DestPath: ptr("secrets/backup.env"), Envvars: ptr(true)}}
		t.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(512)}
		tg.Tasks = []*api.Task{t}
		job.TaskGroups = append(job.TaskGroups, tg)
	}
	return job
}

// VolumeRestoreJob restores a service's volumes from a snapshot of kind
// volumes, on their node with their aliases claimed read-write (the
// volumes live in the default namespace, this job in flotila-system, so it
// cannot claim them; the control plane stops the service first), or their
// host paths bind-mounted on a node without the alias plugin. Each volume in
// the snapshot is restored with --delete (it ends up exactly as backed
// up); a volume the snapshot lacks is left alone.
func VolumeRestoreJob(a *app.App, restoreID, snapshot, svc string, locs []VolumeLoc) *api.Job {
	id := RestoreJobID(a.ID)
	job, tg := oneShot(id, map[string]string{
		"flotila": "restore", "flotila.app": a.ID,
		"flotila.restore": restoreID, "flotila.snapshot": snapshot,
		"flotila.service": svc,
	})
	var steps, binds []string
	var mounts []VolumeLoc
	for _, l := range locs {
		if l.Service != svc {
			continue
		}
		tg.Constraints = []*api.Constraint{{LTarget: "${node.unique.id}", Operand: "=", RTarget: l.NodeID}}
		dir := "/data/" + svc + "/" + l.Volume
		if l.Alias != "" {
			mounts = append(mounts, l)
		} else {
			binds = append(binds, l.HostPath+":"+dir)
		}
		steps = append(steps, fmt.Sprintf(`if restic ls --json %[1]s %[2]s | grep -q '"path":"%[2]s"'; then echo "flotila: restoring volume %[3]s"; restic restore %[1]s:%[2]s --target %[2]s --delete; else echo "flotila: volume %[3]s is not in the snapshot, left as it is"; fi`,
			snapshot, dir, l.Volume))
	}
	script := `if [ -n "$FLOTILA_REPO_COPY" ]; then ` + CopyRepoEnv + `fi; echo "flotila: restoring ` + snapshot + ` into service ` + svc + `"; ` +
		`restic cat snapshot ` + snapshot + ` >/dev/null; ` + // fails without the repository or snapshot
		strings.Join(steps, "; ") + `; echo 'flotila: restore finished'`
	t := resticTask("restore", "", repoCreds+optVar(id))
	t.SetConfig("args", batchScript("set -e; "+script))
	if len(binds) > 0 {
		t.SetConfig("volumes", binds)
	}
	for _, l := range mounts {
		aliasMount(tg, t, "vol-"+l.Volume, l.Alias, "/data/"+svc+"/"+l.Volume, false)
	}
	t.Resources = &api.Resources{CPU: ptr(500), MemoryMB: ptr(512)}
	tg.Tasks = []*api.Task{t}
	return job
}
