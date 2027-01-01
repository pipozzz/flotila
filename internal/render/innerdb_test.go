package render

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

func TestInnerDatabases(t *testing.T) {
	for _, kind := range app.LinkRoleKinds {
		d := &app.Database{ID: "shop--prod--main", Name: "main", Kind: kind, Version: "17", MemoryMB: 256,
			Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7}}
		// script is a task's script, checked by the shell's parser.
		script := func(j *api.Job, name string) string {
			for _, tk := range j.TaskGroups[0].Tasks {
				a, ok := tk.Config["args"].([]string)
				if tk.Name != name || !ok || len(a) == 0 {
					continue
				}
				if out, err := exec.Command("sh", "-n", "-c", strings.ReplaceAll(a[0], "$${", "${")).CombinedOutput(); err != nil {
					t.Fatalf("%s %s: %v %s\n%s", kind, name, err, out, a[0])
				}
				return a[0]
			}
			t.Fatalf("%s: no task %s", kind, name)
			return ""
		}
		ext := strings.TrimPrefix(DumpFile[kind], "dump")

		b := script(DBBackupJob(d), "dump")
		if !strings.Contains(b, `for db in $dbs`) || !strings.Contains(b, "/alloc/data/db--$db"+ext) || strings.Contains(b, "${") {
			t.Errorf("%s backup:\n%s", kind, b)
		}
		r := RestoreJob(d, "r1", "abcd1234", false, false)
		if f := script(r, "fetch"); !strings.Contains(f, "--include '/db--*'") {
			t.Errorf("%s fetch: %s", kind, f)
		}
		if s := script(r, "restore"); !strings.Contains(s, "CREATE DATABASE") {
			t.Errorf("%s restore: %s", kind, s)
		}
		// A masked copy takes the main database only.
		if f := script(RestoreJob(d, "r1", "abcd1234", true, false), "fetch"); strings.Contains(f, "db--") {
			t.Errorf("%s main only: %s", kind, f)
		}
		dst := *d
		dst.ID, dst.Name = "shop--prod--main18", "main18"
		if u := script(UpgradeJob(d, &dst, "u1"), "copy"); !strings.Contains(u, `count "$DSTHOST" "$DSTPORT" "$DST_PASSWORD" "$db"`) ||
			!strings.Contains(u, `count "$SRCHOST" "$SRCPORT" "$SRC_PASSWORD" main >`) {
			t.Errorf("%s upgrade:\n%s", kind, u)
		}

		j, err := DumpJob(d, "d1", "", false, "")
		if err != nil {
			t.Fatal(err)
		}
		if s := script(j, "dump"); strings.Contains(s, "db--") {
			t.Errorf("%s: a dump of the main database takes others:\n%s", kind, s)
		}
		for _, snap := range []string{"", "latest"} {
			if j, err = DumpJob(d, "d1", snap, false, "blog"); err != nil {
				t.Fatal(err)
			}
			if s := script(j, "dump"); !strings.Contains(s, "/alloc/data/db--blog"+ext) {
				t.Errorf("%s dump of blog from %q:\n%s", kind, snap, s)
			}
		}
		if _, err := DumpJob(d, "d1", "", true, "blog"); err == nil {
			t.Errorf("%s: masked dump of a database the rules do not cover", kind)
		}

		a := &app.App{ID: "shop--prod--blog", Name: "blog"}
		url, parts := linkExprs(a, app.DBLink{DB: d.ID, Name: "main", Kind: kind, Role: "owner", Database: "blog"})
		if !strings.Contains(url, "/blog") || !strings.Contains(url, app.LinkUser(a.ID)) || parts["database"] != `"blog"` {
			t.Errorf("%s link: %s %v", kind, url, parts)
		}
	}
	// With PITR the dumps are one snapshot next to the base backup's.
	d := &app.Database{ID: "x", Name: "x", Kind: "postgres", Version: "17", Backup: &app.DBBackup{Schedule: "0 3 * * *", KeepDaily: 7, PITR: true}}
	s := DBBackupJob(d).TaskGroups[0].Tasks[1].Config["args"].([]string)[0]
	if !strings.Contains(s, "/alloc/data --exclude /alloc/data/base") || !strings.Contains(s, "--group-by host") {
		t.Errorf("pitr:\n%s", s)
	}
}
