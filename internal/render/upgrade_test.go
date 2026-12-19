package render

import (
	"os"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestUpgradeJob(t *testing.T) {
	for _, kind := range []string{"postgres", "mysql", "mariadb"} {
		src := &app.Database{ID: "shop--production--main", Name: "main", Kind: kind, Version: "16-alpine"}
		dst := &app.Database{ID: "shop--production--main-17", Name: "main-17", Kind: kind, Version: "17-alpine"}
		j := UpgradeJob(src, dst, "r1")
		if *j.ID != "flotila-upgrade-shop--production--main-17" || j.Meta["flotila.upgrade"] != "r1" || j.Meta["flotila.from"] != src.ID {
			t.Fatalf("%s: job %v", kind, j.Meta)
		}
		task := j.TaskGroups[0].Tasks[0]
		script := task.Config["args"].([]string)[0]
		// FLOTILA_DUMP_UPGRADE=file FLOTILA_DUMP_KIND=mysql: the script as
		// the task runs it, to try by hand.
		if p := os.Getenv("FLOTILA_DUMP_UPGRADE"); p != "" && kind == os.Getenv("FLOTILA_DUMP_KIND") {
			os.WriteFile(p, []byte(strings.ReplaceAll(script, "$"+"${", "${")), 0o644)
		}
		if task.Config["image"] != dst.Image() || !strings.Contains(script, "check passed") || strings.Contains(script, " ${a") {
			t.Fatalf("%s: %s", kind, script)
		}
		tmpl := *task.Templates[0].EmbeddedTmpl
		if !strings.Contains(tmpl, `service "shop--production--main"`) || !strings.Contains(tmpl, `nomadVar "nomad/jobs/flotila-upgrade-shop--production--main-17"`) {
			t.Fatalf("%s: template %s", kind, tmpl)
		}
	}
}
