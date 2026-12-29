package render

import (
	"fmt"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Backup repositories: "primary", the cluster's repository (the restic
// settings in nomad/jobs of the system namespace, from install.sh), and
// "copy", the second repository (flotila/backup-copy, its keys copied as
// COPY_* into the variable of each job that needs them).
const (
	RepoPrimary = "primary"
	RepoCopy    = "copy"
)

// Repos are the repositories, in the order they are shown.
var Repos = []string{RepoPrimary, RepoCopy}

// DefaultRepoCheckSchedule: weekly, Sunday 04:00 UTC (after the nightly
// backups and forgets).
const DefaultRepoCheckSchedule = "0 4 * * 0"

// DefaultRepoCheckPercent is the share of pack files a check reads.
const DefaultRepoCheckPercent = 5

// RepoCheckJobID is the periodic check of a repository; the copy's own
// variable holds the second repository's COPY_* keys.
func RepoCheckJobID(repo string) string { return "flotila-repocheck-" + repo }

// RepoKeyJobID changes a repository's keys; its own variable holds the
// passwords of the rotation (and the copy's COPY_* keys).
func RepoKeyJobID(repo string) string { return "flotila-repokey-" + repo }

// RepoLine prefixes the lines of a key job's output the control plane
// reads back: "old <restic key list JSON>", "new <...>".
const RepoLine = "flotila: "

// repoEnv selects the repository in a script (the copy's keys from the
// job's own variable).
func repoEnv(repo string) string {
	if repo == RepoCopy {
		return CopyRepoEnv
	}
	return `[ -n "$RESTIC_REPOSITORY" ] || { echo "flotila: no backup repository is configured (nomad/jobs)" >&2; exit 1; }; `
}

// RepoCheckScript runs restic check, reading percent of the data (0: the
// structure only). --retry-lock waits for a backup or forget holding an
// exclusive lock.
func RepoCheckScript(repo string, percent int) string {
	read := ""
	if percent > 0 {
		read = fmt.Sprintf(" --read-data-subset=%d%%", percent)
	}
	return repoEnv(repo) + `restic check --retry-lock 30m` + read
}

// RepoCheckJob renders the periodic check of a repository.
func RepoCheckJob(repo, schedule string, percent int) *api.Job {
	id := RepoCheckJobID(repo)
	job := api.NewBatchJob(id, id, "", PriorityPlatform)
	job.Namespace = ptr(SystemNamespace)
	job.Datacenters = []string{"*"}
	job.Meta = map[string]string{"flotila": "repocheck", "flotila.repo": repo, "flotila.read_data_percent": fmt.Sprint(percent)}
	job.AddPeriodicConfig(&api.PeriodicConfig{Enabled: ptr(true), Spec: ptr(schedule), SpecType: ptr("cron"), ProhibitOverlap: ptr(true)})
	tg := api.NewTaskGroup("check", 1)
	tg.RestartPolicy = &api.RestartPolicy{Attempts: ptr(1), Mode: ptr("fail"), Delay: ptr(time.Minute)}
	tg.ReschedulePolicy = &api.ReschedulePolicy{Attempts: ptr(0), Unlimited: ptr(false)}
	tmpl := repoCreds
	if repo == RepoCopy {
		tmpl += optVar(id)
	}
	t := resticTask("restic", RepoCheckScript(repo, percent), tmpl)
	// The index and, for the data read, the packs pass through memory.
	burst(t, 500, 1024)
	tg.Tasks = []*api.Task{t}
	job.TaskGroups = []*api.TaskGroup{tg}
	return job
}

// RepoKeyAddScript adds a key for $NEW_PASSWORD next to the one of
// $OLD_PASSWORD, unless the new password opens the repository already (a
// retry after the key was added), and prints both keys' lists: the
// current entry of each names its key.
func RepoKeyAddScript(repo string) string {
	return repoEnv(repo) +
		`printf '%s' "$NEW_PASSWORD" > /secrets/new.pw; ` +
		`if RESTIC_PASSWORD="$NEW_PASSWORD" restic key list --no-lock --json >/dev/null 2>&1; then echo "flotila: the new key is there already"; ` +
		`else RESTIC_PASSWORD="$OLD_PASSWORD" restic key add --retry-lock 5m --host flotila --user flotila --new-password-file /secrets/new.pw; fi; ` +
		`rm -f /secrets/new.pw; ` +
		`echo "` + RepoLine + `old $(RESTIC_PASSWORD="$OLD_PASSWORD" restic key list --no-lock --json)"; ` +
		`echo "` + RepoLine + `new $(RESTIC_PASSWORD="$NEW_PASSWORD" restic key list --no-lock --json)"`
}

// RepoKeyRemoveScript removes the key $OLD_KEY with the new password,
// unless it is gone already (a retry) or is the new password's own key.
// restic prints the list as compact JSON: current, id, ... in that order.
func RepoKeyRemoveScript(repo string) string {
	return repoEnv(repo) +
		`export RESTIC_PASSWORD="$NEW_PASSWORD"; ` +
		`[ -n "$OLD_KEY" ] || { echo "flotila: no old key named" >&2; exit 1; }; ` +
		`keys=$(restic key list --no-lock --json); ` +
		`if echo "$keys" | grep -q "\"current\":true,\"id\":\"$OLD_KEY\""; then echo "flotila: the old key is the new password's key" >&2; exit 1; ` +
		`elif echo "$keys" | grep -q "\"id\":\"$OLD_KEY\""; then restic key remove --retry-lock 5m "$OLD_KEY"; ` +
		`else echo "flotila: the old key is removed already"; fi; ` +
		`echo "` + RepoLine + `new $(restic key list --no-lock --json)"`
}

// RepoKeyJob runs one step of a key rotation (add or remove); req makes
// every request a new job version.
func RepoKeyJob(repo, step, req string) *api.Job {
	id := RepoKeyJobID(repo)
	job, tg := oneShot(id, map[string]string{"flotila": "repokey", "flotila.repo": repo, "flotila.step": step, "flotila.req": req})
	script := RepoKeyAddScript(repo)
	if step == "remove" {
		script = RepoKeyRemoveScript(repo)
	}
	tg.Tasks = []*api.Task{resticTask("restic", script, repoCreds+optVar(id))}
	return job
}

// RepoTestJobID tests the primary repository (POST
// /api/backups/repository/test).
const RepoTestJobID = "flotila-repotest"

// RepoTestResult prefixes the line a test prints when it succeeds:
// "flotila: result ok" or "flotila: result initialized".
const RepoTestResult = RepoLine + "result "

// RepoTestScript opens the primary repository (restic cat config: the
// address, the keys and the password); with init it creates one when
// there is none at the address (restic's exit code 10). Exit code 12: the
// password is wrong.
func RepoTestScript(init bool) string {
	missing := `echo "flotila: there is no restic repository at this address: test again with init to create one" >&2; exit 1`
	if init {
		missing = `restic init && echo "` + RepoTestResult + `initialized"`
	}
	return repoEnv(RepoPrimary) +
		`rc=0; restic cat config --no-lock >/dev/null 2>/tmp/err || rc=$?; ` +
		`if [ "$rc" = 0 ]; then echo "` + RepoTestResult + `ok"; ` +
		`elif [ "$rc" = 10 ]; then ` + missing + `; ` +
		`elif [ "$rc" = 12 ]; then echo "flotila: the password does not open the repository" >&2; exit 1; ` +
		`else cat /tmp/err >&2; exit 1; fi`
}

// RepoTestJob renders a test of the primary repository; req makes every
// request a new job version.
func RepoTestJob(req string, init bool) *api.Job {
	job, tg := oneShot(RepoTestJobID, map[string]string{"flotila": "repotest", "flotila.repo": RepoPrimary, "flotila.req": req, "flotila.init": fmt.Sprint(init)})
	tg.Tasks = []*api.Task{resticTask("restic", RepoTestScript(init), repoCreds)}
	// A wrong address must fail at once: no unlock first.
	tg.Tasks[0].SetConfig("args", batchScript("set -e; "+RepoTestScript(init)))
	return job
}
