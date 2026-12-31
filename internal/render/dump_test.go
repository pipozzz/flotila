package render

import (
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

func TestDumpJob(t *testing.T) {
	d := &app.Database{ID: "shop--prod--main", Name: "main", Kind: "mysql", Version: "8.4"}
	j, err := DumpJob(d, "d1", "", false, "")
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
	if DumpFileOf("mysql", "") != "dump.sql.gz" || DumpFileOf("mariadb", "blog") != "db--blog.sql.gz" || DumpFileOf("postgres", "") != "dump.pgc" {
		t.Fatal("dump files")
	}
	d.Kind = "postgres"
	j, _ = DumpJob(d, "d2", "latest", false, "")
	if args := j.TaskGroups[0].Tasks[0].Config["args"].([]string)[0]; !strings.Contains(args, "restic dump --host flotila --tag 'shop--prod--main' latest /alloc/data/dump.pgc") {
		t.Fatalf("from backup: %s", args)
	}
	if args := j.TaskGroups[0].Tasks[1].Config["args"].([]string)[0]; strings.Contains(args, "gzip") {
		t.Fatalf("custom format gzipped: %s", args)
	}
	d.Kind = "clickhouse"
	if _, err := DumpJob(d, "d3", "", false, ""); err == nil {
		t.Fatal("clickhouse dumped to one file")
	}
}

func TestMaskedDumpJob(t *testing.T) {
	d := &app.Database{ID: "shop--prod--main", Name: "main", Kind: "mariadb", Version: "11", MemoryMB: 256, CPU: 200}
	if _, err := DumpJob(d, "d1", "", true, ""); err == nil {
		t.Fatal("masked without rules")
	}
	d.Masking = []app.MaskRule{{Table: "users", Column: "email", Rule: "email"}, {Table: "audit", Rule: "truncate"}}
	j, err := DumpJob(d, "d1", "latest", true, "")
	if err != nil {
		t.Fatal(err)
	}
	tasks := j.TaskGroups[0].Tasks
	var names []string
	for _, x := range tasks {
		names = append(names, x.Name)
	}
	if strings.Join(names, ",") != "dump,mariadb,mask,hold" || j.Meta["flotila.masked"] != "true" {
		t.Fatalf("tasks %v meta %v", names, j.Meta)
	}
	if l := tasks[1].Lifecycle; l == nil || l.Hook != "prestart" || !l.Sidecar {
		t.Fatalf("throwaway database lifecycle %+v", l)
	}
	if vols := tasks[1].Config["volumes"].([]string); len(vols) != 1 || !strings.HasPrefix(vols[0], "local/data:") {
		t.Fatalf("throwaway database volumes %v", vols)
	}
	if l := tasks[3].Lifecycle; l == nil || l.Hook != "poststop" {
		t.Fatalf("hold lifecycle %+v", l)
	}
	mask := tasks[2].Config["args"].([]string)[0]
	for _, want := range []string{
		"mv /alloc/data/dump.sql \"$RAW\"",
		"RAW=/alloc/tmp/unmasked-dump.sql",
		"< /alloc/tmp/unmasked-dump.sql",
		"SET FOREIGN_KEY_CHECKS=0;\nSTART TRANSACTION;\nUPDATE `users` SET `email` = CONCAT(",
		"DELETE FROM `audit`;\nCOMMIT;",
		"mariadb-dump -h \"$DBHOST\"",
		"mv /alloc/data/dump.sql.tmp /alloc/data/dump.sql",
		"touch " + DumpMasked,
	} {
		if !strings.Contains(mask, want) {
			t.Fatalf("mask script lacks %q:\n%s", want, mask)
		}
	}
	// The unmasked file goes right after the load, before the masking.
	if strings.Index(mask, "-f \"$RAW\"\necho") > strings.Index(mask, `-e "$MASK"`) {
		t.Fatalf("the unmasked file is kept while masking:\n%s", mask)
	}
	if tasks[2].Config["network_mode"] != "container:mariadb-${NOMAD_ALLOC_ID}" {
		t.Fatalf("network %v", tasks[2].Config["network_mode"])
	}
	hold := tasks[3].Config["args"].([]string)[0]
	if !strings.HasPrefix(hold, "set -e; [ -f "+DumpMasked+" ] || ") || !strings.Contains(hold, "gzip -1 /alloc/data/dump.sql") {
		t.Fatalf("hold: %s", hold)
	}

	// Postgres: the rules run in one psql transaction; the dump is the
	// custom format again.
	d.Kind, d.Version = "postgres", "17"
	d.Masking = []app.MaskRule{{Table: "users", Column: "name", Rule: "fixed:it's ${x}"}}
	j, err = DumpJob(d, "d2", "", true, "")
	if err != nil {
		t.Fatal(err)
	}
	tasks = j.TaskGroups[0].Tasks
	mask = tasks[2].Config["args"].([]string)[0]
	for _, want := range []string{
		`-v ON_ERROR_STOP=1 -qAt -1 -c "$MASK"`,
		`MASK='UPDATE "users" SET "name" = '\''it'\'''\''s $${x}'\'' WHERE "name" IS NOT NULL'`,
		"--single-transaction --exit-on-error /alloc/tmp/unmasked-dump.pgc",
		"pg_dump -h \"$DBHOST\" -p \"$DBPORT\" -U app --no-owner -Fc main -f /alloc/data/dump.pgc.tmp",
	} {
		if !strings.Contains(mask, want) {
			t.Fatalf("mask script lacks %q:\n%s", want, mask)
		}
	}
	// The live dump task stays first and reads this job's variable.
	if tmpl := *tasks[0].Templates[0].EmbeddedTmpl; !strings.Contains(tmpl, `"nomad/jobs/flotila-dump-shop--prod--main"`) {
		t.Fatalf("dump task reads %s", tmpl)
	}
	d.Kind = "mongodb"
	if _, err := DumpJob(d, "d3", "", true, ""); err == nil {
		t.Fatal("masked mongodb")
	}
}
