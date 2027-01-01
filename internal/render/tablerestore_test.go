package render

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/pipozzz/flotila/internal/app"
)

// awks are the awk implementations on this machine: the database images
// run busybox (alpine) or gawk/mawk.
func awks(t *testing.T) [][]string {
	var out [][]string
	for _, a := range [][]string{{"gawk"}, {"mawk"}, {"busybox", "awk"}, {"awk"}} {
		if _, err := exec.LookPath(a[0]); err == nil {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		t.Skip("no awk")
	}
	return out
}

func runAwk(t *testing.T, a []string, prog, in string) (string, error) {
	t.Helper()
	cmd := exec.Command(a[0], append(a[1:], prog)...)
	cmd.Stdin = strings.NewReader(in)
	out, err := cmd.Output()
	return string(out), err
}

const pgList = `;
; Archive created at 2026-12-21 10:00:00 UTC
;
215; 1259 16389 TABLE public users app
216; 1259 16395 TABLE public orders app
217; 1259 16400 SEQUENCE public users_id_seq app
218; 1259 16410 TABLE billing Invoices app
3421; 0 16389 TABLE DATA public users app
3422; 0 16395 TABLE DATA public orders app
3423; 0 16410 TABLE DATA billing Invoices app
3250; 2606 16420 CONSTRAINT public users users_pkey app
`

const pgSQL = `SET statement_timeout = 0;
SELECT pg_catalog.set_config('search_path', '', false);
CREATE TABLE public.users (
    id integer NOT NULL,
    name text
);
CREATE TABLE billing."Invoices" (
    n integer
);
COPY public.users (id, name) FROM stdin;
1	CREATE TABLE public.users (
2	bob
\.
COPY billing."Invoices" (n) FROM stdin;
7
\.
`

func TestPgTableAwk(t *testing.T) {
	tables := app.TableTargets("postgres", []string{"public.users", "billing.Invoices"}, app.TablesRename, "202612211000")
	if tables[0].As != "public.users_restored_202612211000" || tables[1].As != "billing.Invoices_restored_202612211000" {
		t.Fatalf("targets %v", tables)
	}
	tr := TableRestore{Tables: tables, Target: app.TablesRename}
	for _, a := range awks(t) {
		out, err := runAwk(t, a, pgSelectAwk(tr), pgList)
		if err != nil || out != "215; 1259 16389 TABLE public users app\n218; 1259 16410 TABLE billing Invoices app\n3421; 0 16389 TABLE DATA public users app\n3423; 0 16410 TABLE DATA billing Invoices app\n" {
			t.Fatalf("%v select: %v\n%s", a, err, out)
		}
		out, err = runAwk(t, a, pgSelectAwk(TableRestore{Tables: tables, Replace: true}), pgList)
		if err != nil || out != "3421; 0 16389 TABLE DATA public users app\n3423; 0 16410 TABLE DATA billing Invoices app\n" {
			t.Fatalf("%v select data: %v\n%s", a, err, out)
		}
		if _, err := runAwk(t, a, pgSelectAwk(TableRestore{Tables: []app.TableTarget{{Table: "public.nope"}}}), pgList); err == nil {
			t.Fatalf("%v: a table not in the list passed", a)
		}
		out, err = runAwk(t, a, pgRenameAwk(tables), pgSQL)
		if err != nil {
			t.Fatalf("%v rename: %v", a, err)
		}
		for _, want := range []string{
			"CREATE TABLE \"public\".\"users_restored_202612211000\" (\n",
			"CREATE TABLE \"billing\".\"Invoices_restored_202612211000\" (\n",
			"COPY \"public\".\"users_restored_202612211000\" (id, name) FROM stdin;\n1\tCREATE TABLE public.users (\n", // data untouched
			"COPY \"billing\".\"Invoices_restored_202612211000\" (n) FROM stdin;\n7\n\\.\n",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("%v rename: no %q in\n%s", a, want, out)
			}
		}
		// A table whose lines are not found fails: never loaded under
		// its own name.
		if _, err := runAwk(t, a, pgRenameAwk([]app.TableTarget{{Table: "public.orders", As: "public.orders_restored_x"}}), pgSQL); err == nil {
			t.Fatalf("%v: rename without the table passed", a)
		}
	}
}

const myDump = "-- MySQL dump 10.13\n" +
	"/*!40101 SET NAMES utf8mb4 */;\n" +
	"/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;\n" +
	"\n--\n-- Table structure for table `orgs`\n--\n\n" +
	"DROP TABLE IF EXISTS `orgs`;\n" +
	"CREATE TABLE `orgs` (\n  `id` int NOT NULL,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB;\n" +
	"\n--\n-- Dumping data for table `orgs`\n--\n\n" +
	"LOCK TABLES `orgs` WRITE;\n/*!40000 ALTER TABLE `orgs` DISABLE KEYS */;\nINSERT INTO `orgs` VALUES (1);\n/*!40000 ALTER TABLE `orgs` ENABLE KEYS */;\nUNLOCK TABLES;\n" +
	"\n--\n-- Table structure for table `users`\n--\n\n" +
	"DROP TABLE IF EXISTS `users`;\n" +
	"/*!40101 SET character_set_client = utf8 */;\n" +
	"CREATE TABLE `users` (\n  `id` int NOT NULL,\n  `org` int DEFAULT NULL,\n  PRIMARY KEY (`id`),\n  KEY `org` (`org`),\n  CONSTRAINT `users_ibfk_1` FOREIGN KEY (`org`) REFERENCES `orgs` (`id`)\n) ENGINE=InnoDB;\n" +
	"\n--\n-- Dumping data for table `users`\n--\n\n" +
	"LOCK TABLES `users` WRITE;\n/*!40000 ALTER TABLE `users` DISABLE KEYS */;\nINSERT INTO `users` VALUES (1,1),(2,NULL);\n/*!40000 ALTER TABLE `users` ENABLE KEYS */;\nUNLOCK TABLES;\n" +
	"/*!50003 SET @saved_cs_client = @@character_set_client */ ;\nDELIMITER ;;\n/*!50003 CREATE*/ /*!50003 TRIGGER `t1` BEFORE INSERT ON `users` FOR EACH ROW SET NEW.id = NEW.id */;;\nDELIMITER ;\n" +
	"\n--\n-- Temporary view structure for view `v`\n--\n\nCREATE VIEW `v` AS SELECT 1;\n" +
	"\n--\n-- Dumping routines for database 'app'\n--\n" +
	"/*!40014 SET FOREIGN_KEY_CHECKS=@OLD_FOREIGN_KEY_CHECKS */;\n"

func TestMyTableAwk(t *testing.T) {
	ren := TableRestore{Tables: app.TableTargets("mysql", []string{"users"}, app.TablesRename, "1"), Target: app.TablesRename}
	rep := TableRestore{Tables: app.TableTargets("mysql", []string{"users"}, app.TablesOriginal, "1"), Target: app.TablesOriginal, Replace: true}
	for _, a := range awks(t) {
		out, err := runAwk(t, a, myFilterAwk(ren), myDump)
		if err != nil {
			t.Fatalf("%v rename: %v", a, err)
		}
		want := "-- MySQL dump 10.13\n/*!40101 SET NAMES utf8mb4 */;\n/*!40014 SET @OLD_FOREIGN_KEY_CHECKS=@@FOREIGN_KEY_CHECKS, FOREIGN_KEY_CHECKS=0 */;\n\n--\n--\n" +
			"\n/*!40101 SET character_set_client = utf8 */;\n" +
			"CREATE TABLE `users_restored_1` (\n  `id` int NOT NULL,\n  `org` int DEFAULT NULL,\n  PRIMARY KEY (`id`),\n  KEY `org` (`org`)\n) ENGINE=InnoDB;\n\n--\n--\n" +
			"\nLOCK TABLES `users_restored_1` WRITE;\n/*!40000 ALTER TABLE `users_restored_1` DISABLE KEYS */;\nINSERT INTO `users_restored_1` VALUES (1,1),(2,NULL);\n/*!40000 ALTER TABLE `users_restored_1` ENABLE KEYS */;\nUNLOCK TABLES;\n" +
			"/*!50003 SET @saved_cs_client = @@character_set_client */ ;\n\n--\n"
		if out != want {
			t.Fatalf("%v rename:\n%s\nwant:\n%s", a, out, want)
		}
		out, err = runAwk(t, a, myFilterAwk(rep), myDump)
		if err != nil {
			t.Fatalf("%v replace: %v", a, err)
		}
		if !strings.Contains(out, "START TRANSACTION;\nDELETE FROM `users`;\n--\n\nINSERT INTO `users` VALUES (1,1),(2,NULL);\n") || !strings.HasSuffix(out, "COMMIT;\n") ||
			strings.Contains(out, "CREATE TABLE") || strings.Contains(out, "LOCK TABLES") || strings.Contains(out, "orgs") || strings.Contains(out, "TRIGGER") {
			t.Fatalf("%v replace:\n%s", a, out)
		}
		if _, err := runAwk(t, a, myFilterAwk(TableRestore{Tables: []app.TableTarget{{Table: "nope", As: "nope"}}}), myDump); err == nil {
			t.Fatalf("%v: a table not in the dump passed", a)
		}
	}
}

func TestTableRestoreJob(t *testing.T) {
	d := &app.Database{ID: "shop--prod--main", Name: "main", Kind: "postgres", Version: "17"}
	tables := app.TableTargets("postgres", []string{"public.users"}, app.TablesRename, "202612211000")
	j := TableRestoreJob(d, "r1", "abcd1234", TableRestore{Tables: tables, Target: app.TablesRename})
	tg := j.TaskGroups[0]
	if *j.ID != RestoreJobID(d.ID) || j.Meta["flotila.tables"] != "public.users" || j.Meta["flotila.restore"] != "r1" || len(tg.Tasks) != 2 {
		t.Fatalf("job %+v", j)
	}
	fetch := tg.Tasks[0].Config["args"].([]string)[0]
	if !strings.Contains(fetch, "restic dump abcd1234 /alloc/data/dump.pgc > /alloc/data/backup.tmp") || !strings.Contains(fetch, "FLOTILA_REPO_COPY") {
		t.Fatalf("fetch: %s", fetch)
	}
	script := tg.Tasks[1].Config["args"].([]string)[0]
	for _, want := range []string{"pg_restore -L sel.list", "--single-transaction -f prelude.sql -f load.sql", `CREATE SCHEMA IF NOT EXISTS "public";`, "users_restored_202612211000"} {
		if !strings.Contains(script, want) {
			t.Fatalf("no %q in %s", want, script)
		}
	}
	if strings.Contains(script, "presaved") || strings.Contains(script, "${") {
		t.Fatalf("script: %s", script)
	}
	if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v %s", err, out)
	}

	// Replace: a pre-restore dump and its backup first.
	orig := app.TableTargets("postgres", []string{"public.users"}, app.TablesOriginal, "")
	j = TableRestoreJob(d, "r2", "abcd1234", TableRestore{Tables: orig, Target: app.TablesOriginal, Replace: true})
	tg = j.TaskGroups[0]
	if len(tg.Tasks) != 4 || tg.Tasks[2].Name != "predump" || tg.Tasks[2].Lifecycle.Hook != "prestart" || tg.Tasks[3].Name != "presave" || tg.Tasks[3].Lifecycle != nil {
		t.Fatalf("replace tasks: %+v", tg.Tasks)
	}
	if pre := tg.Tasks[2].Config["args"].([]string)[0]; !strings.Contains(pre, `pg_dump`) || !strings.Contains(pre, `-t '"public"."users"'`) || !strings.Contains(pre, "-f /alloc/data/dump.pgc main") {
		t.Fatalf("predump: %s", pre)
	}
	if save := tg.Tasks[3].Config["args"].([]string)[0]; !strings.Contains(save, "restic backup --host flotila --tag pre-restore--shop--prod--main /alloc/data/dump.pgc") || !strings.Contains(save, "--keep-last 10") {
		t.Fatalf("presave: %s", save)
	}
	script = tg.Tasks[1].Config["args"].([]string)[0]
	if !strings.Contains(script, "presaved") || !strings.Contains(script, "SET session_replication_role = replica;") || !strings.Contains(script, `DELETE FROM "public"."users";`) || strings.Contains(script, "awk 'BEGIN {\nfrom") {
		t.Fatalf("replace script: %s", script)
	}
	if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v %s", err, out)
	}

	// MySQL/MariaDB: the existing names are refused before the load.
	d = &app.Database{ID: "shop--prod--my", Name: "my", Kind: "mariadb", Version: "11"}
	j = TableRestoreJob(d, "r3", "abcd1234", TableRestore{Tables: app.TableTargets("mariadb", []string{"users"}, app.TablesOriginal, ""), Target: app.TablesOriginal})
	script = j.TaskGroups[0].Tasks[1].Config["args"].([]string)[0]
	if !strings.Contains(script, "table_name IN ('users')") || !strings.Contains(script, `mariadb -h "$DBHOST"`) || !strings.Contains(script, "backup.sql > load.sql") {
		t.Fatalf("mariadb script: %s", script)
	}
	if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("sh -n: %v %s", err, out)
	}

	// One inside the add-on: its own dump file, its own database.
	j = TableRestoreJob(d, "r4", "abcd1234", TableRestore{Database: "blog", Tables: app.TableTargets("mariadb", []string{"posts"}, app.TablesOriginal, ""), Target: app.TablesOriginal, Replace: true})
	arg := func(i int) string { return j.TaskGroups[0].Tasks[i].Config["args"].([]string)[0] }
	if *j.ID != RestoreJobID(d.ID) || !strings.Contains(arg(0), "restic dump abcd1234 /alloc/data/db--blog.sql") || !strings.Contains(arg(1), "--default-character-set=utf8mb4 blog") ||
		!strings.Contains(arg(2), "blog posts > /alloc/data/db--blog.sql") || !strings.Contains(arg(3), "--tag pre-restore--shop--prod--my /alloc/data/db--blog.sql") || d.Name != "my" {
		t.Fatalf("inner database: %s\n%s\n%s\n%s", arg(0), arg(1), arg(2), arg(3))
	}
	if l := TablesJob(d, "q1", "abcd1234", "blog").TaskGroups[0]; !strings.Contains(l.Tasks[0].Config["args"].([]string)[0], "/alloc/data/db--blog.sql") || !strings.Contains(l.Tasks[1].Config["args"].([]string)[0], "/alloc/data/db--blog.sql") {
		t.Fatalf("tables of an inner database: %+v", l)
	}

	lj := TablesJob(d, "q1", "abcd1234", "")
	if *lj.ID != "flotila-backup-tables-shop--prod--my" || lj.Meta["flotila.req"] != "q1" || lj.TaskGroups[0].Tasks[1].Name != "list" {
		t.Fatalf("tables job %+v", lj)
	}
}
