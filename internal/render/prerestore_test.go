package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// A restore that replaces the data stores the live data first, whatever the
// kind: the fetch task waits for the dump and backs it up before it makes
// room for the fetched one.
func TestRestoreJobPreBackup(t *testing.T) {
	for kind, k := range app.Kinds {
		if k.NoBackup {
			continue
		}
		d := &app.Database{Name: "main", Kind: kind, Project: "shop", Environment: "prod", Replicas: 1}
		d.Defaults()
		d.ID = "shop--prod--main"
		tg := RestoreJob(d, "r1", "abcd1234", false, true).TaskGroups[0]
		if len(tg.Tasks) != 3 {
			t.Fatalf("%s: %d tasks", kind, len(tg.Tasks))
		}
		script := func(i int) string { return tg.Tasks[i].Config["args"].([]string)[0] }
		fetch := script(0)
		save, room, get := strings.Index(fetch, "restic backup --host flotila --tag pre-restore--shop--prod--main"), strings.Index(fetch, "-delete"), strings.LastIndex(fetch, "abcd1234")
		if save < 0 || room < save || get < room {
			t.Errorf("%s: fetch: %s", kind, fetch)
		}
		pre := tg.Tasks[2]
		if pre.Name != "predump" || pre.Lifecycle.Hook != "prestart" || !strings.Contains(script(2), ": > /alloc/data/predumped") {
			t.Errorf("%s: predump: %s", kind, script(2))
		}
		env := *pre.Templates[0].EmbeddedTmpl
		if strings.Contains(env, BackupJobID(d.ID)) || !strings.Contains(env, `"nomad/jobs/`+RestoreJobID(d.ID)+`"`) || strings.Contains(env, "--ro") {
			t.Errorf("%s: predump env: %s", kind, env)
		}
		if n := len(RestoreJob(d, "r1", "abcd1234", false, false).TaskGroups[0].Tasks); n != 2 {
			t.Errorf("%s: %d tasks without the backup", kind, n)
		}
	}
}
