package render

import (
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

const (
	// StorageCopyJob copies the files of shared storage to a second bucket
	// (server/storagecopy.go); StorageRestoreJob brings missing ones back.
	// Each reads the buckets and keys from its own variable.
	StorageCopyJob    = "flotila-storage-copy"
	StorageRestoreJob = "flotila-storage-copy-restore"
	StorageCopyTask   = "rclone"

	// StorageCopySchedule: every hour.
	StorageCopySchedule = "17 * * * *"
	// StorageCopyKeepDays: how long the copy keeps a file that left the
	// bucket. Longer than the oldest backup of the metadata, which still names
	// it (four weekly ones, deploy/storage-server.sh).
	StorageCopyKeepDays = 35
)

// The remotes "files:" and "copy:" come from the environment, with $BUCKET
// and $COPY (bucket/prefix). An object of JuiceFS never changes once written,
// so its name and size tell whether it is there. Only volumes' directories are
// touched: the bucket may hold other things.
//
//	$COPY/current/<volume>/…         as in the bucket
//	$COPY/deleted/<day>/<volume>/…   left the bucket on that day (Unix time)
//
// Both buckets are listed first: a sync tries a server that is down for a very
// long time before it says so. Exit status 3 is a directory that is not there;
// anything else that fails ends the run, so a restore never skips a day quietly.
const rcloneSetup = `touch /tmp/rclone.conf
export RCLONE_CONFIG=/tmp/rclone.conf RCLONE_SIZE_ONLY=true RCLONE_CONTIMEOUT=10s RCLONE_LOW_LEVEL_RETRIES=5 RCLONE_TRANSFERS=16 RCLONE_CHECKERS=16 RCLONE_STATS=5m RCLONE_STATS_ONE_LINE=true RCLONE_STATS_LOG_LEVEL=NOTICE
for b in "files:$BUCKET" "copy:$(echo "$COPY" | cut -d/ -f1)"; do rclone lsf --max-depth 1 --stats 0 --contimeout 5s --low-level-retries 2 --retries 2 "$b" >/dev/null; done
deleted() { rclone lsf --dirs-only "copy:$COPY/deleted" > /tmp/dirs || [ $? = 3 ]; sed -n 's|^\([0-9][0-9]*\)/$|\1|p' /tmp/dirs; }
`

func storageCopyScript() string {
	return rcloneSetup + fmt.Sprintf(`now=$(date +%%s)
rclone sync "files:$BUCKET" "copy:$COPY/current" --include "/v????????????????/**" --backup-dir "copy:$COPY/deleted/$((now - now %% 86400))"
deleted > /tmp/days
for day in $(cat /tmp/days); do
  if [ "$day" -lt $((now - %d * 86400)) ]; then rclone purge "copy:$COPY/deleted/$day"; fi
done
size=$(rclone size "copy:$COPY/current" --json 2>/dev/null) || size='{"count":0,"bytes":0}'
echo "%s$size"`, StorageCopyKeepDays, RepoLine)
}

// storageRestoreScript: the newest state first, then what left the bucket
// lately. Files there already stay as they are.
func storageRestoreScript() string {
	return rcloneSetup + `for v in $VOLUMES; do echo "+ /$v/**"; done > /tmp/volumes
echo "- **" >> /tmp/volumes
deleted > /tmp/days
for d in current $(sort -rn /tmp/days | sed 's|^|deleted/|'); do
  rclone copy "copy:$COPY/$d" "files:$BUCKET" --filter-from /tmp/volumes || [ $? = 3 ]
done
size=$(rclone size "files:$BUCKET" --filter-from /tmp/volumes --json)
echo "` + RepoLine + `$size"`
}

func storageCopyTask(id, script string) *api.Task {
	t := api.NewTask(StorageCopyTask, "docker").SetConfig("image", rcloneImage).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript("set -e\n"+script))
	t.Templates = []*api.Template{{EmbeddedTmpl: ptr(optVar(id)), DestPath: ptr("secrets/s3.env"), Envvars: ptr(true)}}
	burst(t, 200, 1024)
	return t
}

// StorageCopy renders the hourly copy.
func StorageCopy() *api.Job {
	job := api.NewBatchJob(StorageCopyJob, StorageCopyJob, "", PriorityPlatform)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "shared-storage"}
	job.AddPeriodicConfig(&api.PeriodicConfig{Enabled: ptr(true), Spec: ptr(StorageCopySchedule), SpecType: ptr("cron"), ProhibitOverlap: ptr(true)})
	tg := api.NewTaskGroup("copy", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(1), Mode: ptr("fail"), Delay: ptr(time.Minute)}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	tg.Tasks = []*api.Task{storageCopyTask(StorageCopyJob, storageCopyScript())}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}

// StorageCopyRestore renders one restore; req makes each a new job version.
func StorageCopyRestore(req string) *api.Job {
	job, tg := oneShot(StorageRestoreJob, map[string]string{"flotila": "shared-storage", "flotila.req": req})
	tg.Tasks = []*api.Task{storageCopyTask(StorageRestoreJob, storageRestoreScript())}
	return job
}
