package render

import (
	"strings"
	"testing"
)

func TestRepoCheckJob(t *testing.T) {
	j := RepoCheckJob(RepoPrimary, DefaultRepoCheckSchedule, 5)
	if *j.ID != "flotila-repocheck-primary" || *j.Namespace != SystemNamespace || *j.Periodic.Spec != DefaultRepoCheckSchedule || !*j.Periodic.ProhibitOverlap {
		t.Fatalf("job %s %s", *j.ID, *j.Periodic.Spec)
	}
	task := j.TaskGroups[0].Tasks[0]
	script := task.Config["args"].([]string)[0]
	if !strings.Contains(script, "restic check --retry-lock 30m --read-data-subset=5%") || strings.Contains(script, "COPY_RESTIC") {
		t.Fatalf("script %s", script)
	}
	if strings.Contains(*task.Templates[0].EmbeddedTmpl, "flotila-repocheck-primary") {
		t.Fatal("the primary's check reads no variable of its own")
	}
	c := RepoCheckJob(RepoCopy, "@daily", 0)
	cs := c.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	if !strings.Contains(cs, CopyRepoEnv) || strings.Contains(cs, "read-data-subset") || !strings.Contains(cs, "restic check --retry-lock 30m\n") {
		t.Fatalf("copy script %s", cs)
	}
	if !strings.Contains(*c.TaskGroups[0].Tasks[0].Templates[0].EmbeddedTmpl, `nomad/jobs/flotila-repocheck-copy`) || c.Meta["flotila.read_data_percent"] != "0" {
		t.Fatal("copy: own variable and meta")
	}
}

func TestRepoKeyJob(t *testing.T) {
	add := RepoKeyJob(RepoPrimary, "add", "r1")
	s := add.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	for _, want := range []string{`RESTIC_PASSWORD="$NEW_PASSWORD" restic key list`, `RESTIC_PASSWORD="$OLD_PASSWORD" restic key add`, "--new-password-file /secrets/new.pw", "flotila: old ", "flotila: new "} {
		if !strings.Contains(s, want) {
			t.Errorf("add script lacks %q:\n%s", want, s)
		}
	}
	if add.Meta["flotila.req"] != "r1" || add.Meta["flotila.step"] != "add" || !strings.Contains(*add.TaskGroups[0].Tasks[0].Templates[0].EmbeddedTmpl, "nomad/jobs/flotila-repokey-primary") {
		t.Fatalf("meta %v", add.Meta)
	}
	rm := RepoKeyJob(RepoCopy, "remove", "r2").TaskGroups[0].Tasks[0].Config["args"].([]string)[0]
	for _, want := range []string{CopyRepoEnv, `export RESTIC_PASSWORD="$NEW_PASSWORD"`, `restic key remove --retry-lock 5m "$OLD_KEY"`, "removed already"} {
		if !strings.Contains(rm, want) {
			t.Errorf("remove script lacks %q:\n%s", want, rm)
		}
	}
	// The copy's env comes first: the script overrides its password.
	if strings.Index(rm, CopyRepoEnv) > strings.Index(rm, "$NEW_PASSWORD") {
		t.Fatal("order")
	}
}

func TestRepoTestJob(t *testing.T) {
	j := RepoTestJob("r1", true)
	if *j.ID != RepoTestJobID || *j.Namespace != SystemNamespace || j.Meta["flotila.req"] != "r1" || j.Meta["flotila.init"] != "true" {
		t.Fatalf("job %v %v", *j.ID, j.Meta)
	}
	tk := j.TaskGroups[0].Tasks[0]
	script := tk.Config["args"].([]string)[0]
	if !strings.Contains(script, "restic cat config") || !strings.Contains(script, "restic init") || !strings.Contains(*tk.Templates[0].EmbeddedTmpl, `nomadVar "nomad/jobs"`) {
		t.Fatalf("script %s", script)
	}
	if s := RepoTestScript(false); strings.Contains(s, "restic init") || !strings.Contains(s, "test again with init") {
		t.Fatalf("without init: %s", s)
	}
}
