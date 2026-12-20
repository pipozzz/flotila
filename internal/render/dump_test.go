package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestDumpJob(t *testing.T) {
	d := &app.Database{ID: "shop--prod--main", Name: "main", Kind: "mysql", Version: "8.4"}
	j, err := DumpJob(d, "d1", "")
	if err != nil {
		t.Fatal(err)
	}
	tasks := j.TaskGroups[0].Tasks
	if *j.ID != "flotila-dump-shop--prod--main" || *j.Namespace != SystemNamespace || len(tasks) != 2 || tasks[0].Name != "dump" || j.Periodic != nil {
		t.Fatalf("job %+v", j)
	}
	tmpl := *tasks[0].Templates[0].EmbeddedTmpl
	if !strings.Contains(tmpl, `"nomad/jobs/flotila-dump-shop--prod--main"`) || strings.Contains(tmpl, "flotila-backup-") {
		t.Fatalf("dump task reads %s", tmpl)
	}
	if args := tasks[1].Config["args"].([]string)[0]; !strings.Contains(args, "gzip -1 /alloc/data/dump.sql") || !strings.Contains(args, DumpReady) {
		t.Fatalf("hold: %s", args)
	}
	if DumpFileOf("mysql") != "dump.sql.gz" || DumpFileOf("postgres") != "dump.pgc" {
		t.Fatal("dump files")
	}
	d.Kind = "postgres"
	j, _ = DumpJob(d, "d2", "latest")
	if args := j.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]; !strings.Contains(args, "restic dump --host flotila --tag 'shop--prod--main' latest /alloc/data/dump.pgc") {
		t.Fatalf("from backup: %s", args)
	}
	if args := j.TaskGroups[0].Tasks[1].Config["args"].([]string)[0]; strings.Contains(args, "gzip") {
		t.Fatalf("custom format gzipped: %s", args)
	}
	d.Kind = "clickhouse"
	if _, err := DumpJob(d, "d3", ""); err == nil {
		t.Fatal("clickhouse dumped to one file")
	}
}
