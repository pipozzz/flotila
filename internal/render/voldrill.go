package render

import (
	"fmt"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// A volume restore drill proves an app's volume backups (backup kind
// volumes) restore: on the drill schedule, a task group per service with
// volumes fetches the service's latest snapshot, restores it into the
// allocation's own directory (no host volume, nothing of the app is
// touched) and compares the restored files' count and size with the
// snapshot's statistics; more than 50% off fails the drill.

// VolumeDrillJobID is the periodic drill job of an app's volume backups.
func VolumeDrillJobID(appID string) string { return "flotila-voldrill-" + appID }

// volumeDrillScript restores svc's latest snapshot and checks it. It
// prints DrillLine+"snapshot <restic JSON>" and DrillLine+"check: …".
func volumeDrillScript(appID, svc string) string {
	return fmt.Sprintf(`set -e
echo "flotila: restore drill of %[1]s, service %[2]s"
R="restic -q --retry-lock 5m"
snap=$($R snapshots --json --host flotila --tag %[1]s,%[3]s%[2]s --latest 1)
id=$(printf '%%s' "$snap" | sed -n 's/.*"short_id":"\([0-9a-f]*\)".*/\1/p')
[ -n "$id" ] || { echo "flotila: no backup of service %[2]s yet"; exit 1; }
echo "%[4]ssnapshot $snap"
stats=$($R stats --json --mode restore-size "$id")
want_files=$(printf '%%s' "$stats" | sed -n 's/.*"total_file_count":\([0-9]*\).*/\1/p')
want_bytes=$(printf '%%s' "$stats" | sed -n 's/.*"total_size":\([0-9]*\).*/\1/p')
T=${DRILL_DIR:-/alloc/data/restore}
mkdir -p "$T"
trap 'rm -rf "$T"' EXIT
free=$(df -Pk "$T" | awk 'NR == 2 {print $4}')
if [ -n "$want_bytes" ] && [ -n "$free" ] && [ $((want_bytes / 1024 + 102400)) -gt "$free" ]; then
  echo "flotila: the snapshot needs $((want_bytes / 1048576)) MiB, the node has $((free / 1024)) MiB free here"; exit 1
fi
$R restore "$id" --target "$T"
got_files=$(find "$T" -mindepth 1 | wc -l)
got_bytes=$(find "$T" -type f -exec stat -c %%s {} + | awk '{s+=$1} END {printf "%%d", s}')
msg="$got_files of ${want_files:-?} files, $got_bytes of ${want_bytes:-?} bytes restored"
echo "%[4]scheck: $msg"
# Within 50%% of the snapshot's statistics (a little slack for tiny volumes).
awk -v gf="$got_files" -v wf="${want_files:-0}" -v gb="$got_bytes" -v wb="${want_bytes:-0}" 'function off(g, w, slack) { d = g - w; if (d < 0) d = -d; return d > w / 2 && d > slack }
BEGIN { exit (off(gf, wf, 2) || off(gb, wb, 4096)) ? 1 : 0 }' || { echo "flotila: the restore differs from the snapshot by more than 50%%: $msg"; exit 1; }
echo "flotila: drill passed"`, appID, svc, ServiceTag, DrillLine)
}

// VolumeDrillJob is the periodic drill of an app with volume backups and a
// drill schedule. It reads only the backup repository's credentials.
func VolumeDrillJob(a *app.App) *api.Job {
	id := VolumeDrillJobID(a.ID)
	job := api.NewBatchJob(id, id, "", 30)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "drill", "flotila.app": a.ID}
	job.AddPeriodicConfig(&api.PeriodicConfig{
		Enabled:         ptr(true),
		Spec:            ptr(a.Backup.Drill.Schedule),
		SpecType:        ptr("cron"),
		ProhibitOverlap: ptr(true),
	})
	for _, sv := range a.Services {
		if len(sv.OwnVolumes()) == 0 {
			continue // a shared volume is drilled with its owner
		}
		tg := api.NewTaskGroup(sv.Name, 1)
		tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(0), Mode: ptr("fail")}
		tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
		tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)}
		t := resticTask("drill", "", repoCreds)
		t.SetConfig("args", batchScript(literal(volumeDrillScript(a.ID, sv.Name))))
		t.Resources = &api.Resources{CPU: ptr(300), MemoryMB: ptr(512)}
		tg.Tasks = []*api.Task{t}
		job.TaskGroups = append(job.TaskGroups, tg)
	}
	return job
}
