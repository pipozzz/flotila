package render

import (
	"fmt"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// Table restore: chosen tables of a database backup, without touching the
// rest. Postgres: pg_restore -l lists the custom-format dump, a list file
// with the chosen TABLE (and TABLE DATA) entries makes pg_restore -L write
// only them as SQL, awk renames them (rename mode), psql loads it in one
// transaction. MySQL/MariaDB: awk keeps the chosen tables' blocks of the
// mysqldump text. Replace keeps the live tables' structure and replaces
// their rows (in one transaction), after a pre-restore dump of them is
// backed up with the tag PreRestoreTag.

// TablesJobID lists the tables in one of a name's snapshots.
func TablesJobID(name string) string { return "flotila-backup-tables-" + name }

// PreRestoreTag tags the snapshot a replacing table restore takes of the
// tables first. Scheduled forgets (--tag <id>) never touch it; the
// restore keeps the newest 10.
func PreRestoreTag(id string) string { return "pre-restore--" + id }

// TableRestore is what a table restore does.
type TableRestore struct {
	Tables  []app.TableTarget // postgres: schema.table
	Target  string            // app.TablesRename or app.TablesOriginal
	Replace bool              // original names, rows replaced
	// Database: the one inside the add-on they belong to; "": its main one.
	Database string
}

// inDatabase is the add-on as the scripts of a job see it from one of the
// databases inside it ("": the main one), and that database's dump file.
func inDatabase(d *app.Database, name string) (*app.Database, string) {
	if name == "" || name == d.Name {
		return d, DumpFile[d.Kind]
	}
	in := *d
	in.Name = name
	return &in, InnerDumpFile(d.Kind, name)
}

// TablesJob fetches a snapshot's dump and prints its tables, one per line
// (postgres schema.table). Its own variable may switch the fetch to the
// second repository (FLOTILA_REPO_COPY). req makes every request a new
// job version. database names one inside the add-on.
func TablesJob(d *app.Database, req, snapshot, database string) *api.Job {
	_, file := inDatabase(d, database)
	id := TablesJobID(d.ID)
	job, tg := oneShot(id, map[string]string{"flotila": "tables", "flotila.app": d.ID, "flotila.req": req, "flotila.snapshot": snapshot})
	fetch := resticTask("fetch", `if [ -n "$FLOTILA_REPO_COPY" ]; then `+CopyRepoEnv+`fi; `+fetchDump(snapshot, file), repoCreds+optVar(id))
	fetch.SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: false})
	var script string
	if d.Kind == "postgres" {
		script = `pg_restore -l /alloc/data/` + file + ` | awk '$4 == "TABLE" && $5 != "DATA" { print $5 "." $6 }'`
	} else {
		script = "sed -n 's/^-- Table structure for table `\\(.*\\)`$/\\1/p' /alloc/data/" + file
	}
	list := api.NewTask("list", "docker").
		SetConfig("image", d.Image()).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript("set -e; "+script))
	list.Resources = &api.Resources{CPU: ptr(200), MemoryMB: ptr(256)}
	tg.Tasks = []*api.Task{fetch, list}
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(2048)}
	return job
}

// TableRestoreJob restores chosen tables of a snapshot into the running
// database d: the restore job's shape (fetch, restore) plus, with
// Replace, a pre-restore dump of the live tables (prestart "predump") that
// a restic task ("presave") backs up before the restore task loads
// anything.
func TableRestoreJob(d *app.Database, restoreID, snapshot string, tr TableRestore) *api.Job {
	d, file := inDatabase(d, tr.Database)
	ext := file[strings.LastIndex(file, "."):]
	fetch := fmt.Sprintf(`restic dump %s /alloc/data/%s > /alloc/data/backup.tmp && mv /alloc/data/backup.tmp /alloc/data/backup%s && ls -l /alloc/data/backup%[3]s`, snapshot, file, ext)
	var names []string
	for _, t := range tr.Tables {
		names = append(names, t.Table)
	}
	dbEnv := []*api.Template{{
		EmbeddedTmpl: ptr(ownVar(RestoreJobID(d.ID)) + fmt.Sprintf(`{{ range service %q }}DBHOST={{ .Address }}
DBPORT={{ .Port }}
{{ end }}`, d.ID)),
		DestPath: ptr("secrets/db.env"),
		Envvars:  ptr(true),
	}}
	into := d.ID
	if tr.Database != "" {
		into += " (database " + d.Name + ")"
	}
	what := fmt.Sprintf("tables %s of %s into %s", strings.Join(names, ", "), snapshot, into)
	restore := shTask(d.Image(), what, tableRestoreScript(d, tr))
	restore.Templates = dbEnv
	consulReader(restore)
	job, tg := restoreJob(d.ID, restoreID, snapshot, fetch, restore)
	job.Meta["flotila.tables"] = strings.Join(names, ",")
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(4096)}
	if tr.Replace {
		pre := api.NewTask("predump", "docker").
			SetConfig("image", d.Image()).
			SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
			SetConfig("args", batchScript("set -e; "+preDumpScript(d, names, file)))
		pre.Resources = &api.Resources{CPU: ptr(300), MemoryMB: ptr(256)}
		pre.Templates = []*api.Template{{EmbeddedTmpl: dbEnv[0].EmbeddedTmpl, DestPath: ptr("secrets/db.env"), Envvars: ptr(true)}}
		pre.SetLifecycle(&api.TaskLifecycle{Hook: "prestart", Sidecar: false})
		consulReader(pre)
		tag := PreRestoreTag(d.ID)
		save := resticTask("presave", fmt.Sprintf(`if restic backup --host flotila --tag %[1]s /alloc/data/%[2]s; then touch /alloc/data/presaved; restic forget --host flotila --tag %[1]s --keep-last 10 || true; else touch /alloc/data/presave.failed; exit 1; fi`, tag, file), repoCreds)
		tg.Tasks = append(tg.Tasks, pre, save)
	}
	return job
}

// preDumpScript dumps the live tables to /alloc/data/<file>: a backup
// of only them, restorable like any other.
func preDumpScript(d *app.Database, tables []string, file string) string {
	if d.Kind == "postgres" {
		var ts []string
		for _, t := range tables {
			s, n, _ := strings.Cut(t, ".")
			ts = append(ts, `-t '"`+s+`"."`+n+`"'`)
		}
		return fmt.Sprintf(`PGPASSWORD="$PASSWORD" pg_dump -h "$DBHOST" -p "$DBPORT" -U %s --no-owner -Fc %s -f /alloc/data/%s %s && echo "flotila: the live tables are dumped"`, app.DBUser, strings.Join(ts, " "), file, d.Name)
	}
	bin := "mysqldump " + noGTID
	if d.Kind == "mariadb" {
		bin = "mariadb-dump"
	}
	return fmt.Sprintf(`MYSQL_PWD="$PASSWORD" %s -h "$DBHOST" -P "$DBPORT" -u %s --single-transaction --no-tablespaces %s %s > /alloc/data/%s && echo "flotila: the live tables are dumped"`, bin, app.DBUser, d.Name, strings.Join(tables, " "), file)
}

// waitPresave holds the load until the pre-restore backup is stored.
const waitPresave = `echo "flotila: waiting for the pre-restore backup"
i=0; until [ -e /alloc/data/presaved ]; do [ -e /alloc/data/presave.failed ] && { echo "flotila: the pre-restore backup failed; nothing was changed"; exit 1; }; i=$((i+1)); [ $i -gt 1800 ] && { echo "flotila: no pre-restore backup after 30 minutes; nothing was changed"; exit 1; }; sleep 1; done
echo "flotila: pre-restore backup stored (tag ` + "%s" + `)"
`

func tableRestoreScript(d *app.Database, tr TableRestore) string {
	wait := ""
	if tr.Replace {
		wait = fmt.Sprintf(waitPresave, PreRestoreTag(d.ID))
	}
	if d.Kind == "postgres" {
		return pgTableScript(d, tr, wait)
	}
	return myTableScript(d, tr, wait)
}

// pgTableScript: the chosen entries of the dump as SQL, renamed, loaded
// by psql in one transaction (a failure changes nothing). New tables get
// columns and rows; indexes, constraints, defaults and triggers are
// separate entries of the dump and stay out. Replace deletes the live
// rows and copies the backup's in with session_replication_role =
// replica: no triggers, no foreign key actions or checks.
func pgTableScript(d *app.Database, tr TableRestore, wait string) string {
	var prelude strings.Builder
	schemas := map[string]bool{}
	if tr.Replace {
		prelude.WriteString("SET session_replication_role = replica;\n")
	}
	for _, t := range tr.Tables {
		s, n, _ := strings.Cut(t.Table, ".")
		if tr.Replace {
			fmt.Fprintf(&prelude, "DELETE FROM \"%s\".\"%s\";\n", s, n)
		} else if !schemas[s] {
			schemas[s] = true
			fmt.Fprintf(&prelude, "CREATE SCHEMA IF NOT EXISTS \"%s\";\n", s)
		}
	}
	var b strings.Builder
	b.WriteString("cd /alloc/data\nexport PGPASSWORD=\"$PASSWORD\"\n")
	b.WriteString("pg_restore -l backup.pgc > all.list\n")
	b.WriteString("awk '" + pgSelectAwk(tr) + "' all.list > sel.list\n")
	b.WriteString("pg_restore -L sel.list --no-owner --no-acl -f sel.sql backup.pgc\n")
	if tr.Target != app.TablesOriginal {
		b.WriteString("awk '" + pgRenameAwk(tr.Tables) + "' sel.sql > load.sql\n")
	} else {
		b.WriteString("mv sel.sql load.sql\n")
	}
	b.WriteString("printf '%s' '" + prelude.String() + "' > prelude.sql\n")
	b.WriteString(wait)
	psql := fmt.Sprintf(`psql -h "$DBHOST" -p "$DBPORT" -U %s -d %s`, app.DBUser, d.Name)
	b.WriteString(psql + " -v ON_ERROR_STOP=1 -q --single-transaction -f prelude.sql -f load.sql\n")
	for _, t := range tr.Tables {
		s, n, _ := strings.Cut(t.As, ".")
		fmt.Fprintf(&b, `echo "flotila: table %s as %s: $(%s -qtAc 'SELECT count(*) FROM "%s"."%s"') rows"`+"\n", t.Table, t.As, psql, s, n)
	}
	return strings.TrimSpace(b.String())
}

// pgSelectAwk keeps the lines of `pg_restore -l` for the chosen tables:
// their TABLE entries (not with Replace) and TABLE DATA entries; it fails
// when a table has either missing.
func pgSelectAwk(tr TableRestore) string {
	var want []string
	for _, t := range tr.Tables {
		want = append(want, t.Table)
	}
	dataOnly := "0"
	if tr.Replace {
		dataOnly = "1"
	}
	return `BEGIN { n = split("` + strings.Join(want, " ") + `", w, " "); for (i = 1; i <= n; i++) want[w[i]] = 1 }
$4 == "TABLE" && $5 == "DATA" { k = $6 "." $7; if (k in want) { print; data[k] = 1 }; next }
$4 == "TABLE" { k = $5 "." $6; if (k in want) { if (!` + dataOnly + `) print; def[k] = 1 } }
END { for (k in want) if (!(k in def) || !(k in data)) { print "flotila: " k " is not a table with data in the backup" > "/dev/stderr"; bad = 1 }; exit bad }`
}

// pgRenameAwk rewrites the CREATE TABLE and COPY lines of the chosen
// tables to their new names (pg_dump writes each on a line of its own, a
// name quoted or not) and fails unless each table had both; COPY data
// lines pass untouched.
func pgRenameAwk(tables []app.TableTarget) string {
	var b strings.Builder
	b.WriteString("BEGIN {\n")
	i := 0
	for j, t := range tables {
		s, n, _ := strings.Cut(t.Table, ".")
		_, as, _ := strings.Cut(t.As, ".")
		for _, p := range []string{"CREATE TABLE ", "CREATE UNLOGGED TABLE ", "COPY "} {
			for _, sf := range []string{s, `\"` + s + `\"`} {
				for _, nf := range []string{n, `\"` + n + `\"`} {
					i++
					kind := "c"
					if p == "COPY " {
						kind = "d"
					}
					fmt.Fprintf(&b, "from[%d] = \"%s%s.%s \"; to[%d] = \"%s\\\"%s\\\".\\\"%s\\\" \"; tab[%d] = %d; kind[%d] = \"%s\"\n", i, p, sf, nf, i, p, s, as, i, j+1, i, kind)
				}
			}
		}
	}
	fmt.Fprintf(&b, "n = %d; m = %d\n}\n", i, len(tables))
	b.WriteString(`incopy { print; if ($0 == "\\.") incopy = 0; next }
{
  for (i = 1; i <= n; i++) if (index($0, from[i]) == 1) { $0 = to[i] substr($0, length(from[i]) + 1); hit[tab[i] kind[i]] = 1; break }
  if ($0 ~ /^COPY /) incopy = 1
  print
}
END { for (j = 1; j <= m; j++) if (!((j "c") in hit) || !((j "d") in hit)) { print "flotila: table " j " was not found to rename; nothing was changed" > "/dev/stderr"; bad = 1 }; exit bad }`)
	return b.String()
}

// myTableScript keeps the chosen tables' blocks of the mysqldump text.
// New tables (rename, original): their structure without DROP TABLE and
// without foreign keys and check constraints (their names are unique per
// database), refused before anything is loaded when a name exists.
// Replace: only the rows, after a DELETE, in one transaction with
// foreign key checks off; triggers are never restored.
func myTableScript(d *app.Database, tr TableRestore, wait string) string {
	bin := "mysql"
	if d.Kind == "mariadb" {
		bin = "mariadb"
	}
	var quoted strings.Builder
	for i, t := range tr.Tables {
		if i > 0 {
			quoted.WriteString(",")
		}
		quoted.WriteString("'" + t.As + "'")
	}
	my := fmt.Sprintf(`%s -h "$DBHOST" -P "$DBPORT" -u %s --default-character-set=utf8mb4 %s`, bin, app.DBUser, d.Name)
	var b strings.Builder
	b.WriteString("cd /alloc/data\nexport MYSQL_PWD=\"$PASSWORD\"\n")
	b.WriteString("awk '" + myFilterAwk(tr) + "' backup.sql > load.sql\n")
	if !tr.Replace {
		fmt.Fprintf(&b, `exist=$(%s -N -B -e "SELECT GROUP_CONCAT(table_name) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name IN (%s)")`+"\n", my, quoted.String())
		b.WriteString(`if [ -n "$exist" ] && [ "$exist" != NULL ]; then echo "flotila: these tables exist already: $exist; nothing was changed"; exit 1; fi` + "\n")
	}
	b.WriteString(wait)
	b.WriteString(my + " < load.sql\n")
	for _, t := range tr.Tables {
		fmt.Fprintf(&b, `echo "flotila: table %s as %s: $(%s -N -B -e 'SELECT COUNT(*) FROM `+"`%s`"+`') rows"`+"\n", t.Table, t.As, my, t.As)
	}
	return strings.TrimSpace(b.String())
}

// myFilterAwk is the awk program myTableScript filters the dump with.
func myFilterAwk(tr TableRestore) string {
	replace := "0"
	if tr.Replace {
		replace = "1"
	}
	var nm strings.Builder
	for _, t := range tr.Tables {
		fmt.Fprintf(&nm, "nm[\"%s\"] = \"%s\"; ", t.Table, t.As)
	}
	return `function tname(l) { sub(/^[^` + "`" + `]*` + "`" + `/, "", l); sub(/` + "`" + `[^` + "`" + `]*$/, "", l); return l }
function rn(l,   q, i) { q = "` + "`" + `" cur "` + "`" + `"; i = index(l, q); if (i) l = substr(l, 1, i - 1) "` + "`" + `" nm[cur] "` + "`" + `" substr(l, i + length(q)); return l }
BEGIN { st = "h"; R = ` + replace + `; ` + nm.String() + `}
/^-- Table structure for table / { cur = tname($0); st = (cur in nm) ? "s" : "x"; if (st == "s") S[cur] = 1; next }
/^-- Dumping data for table / { cur = tname($0); st = (cur in nm) ? "d" : "x"; if (st == "d") { D[cur] = 1; if (R) { if (!tx) { print "START TRANSACTION;"; tx = 1 }; print "DELETE FROM ` + "`" + `" cur "` + "`" + `;" } }; next }
/^-- .* for (view|database) / || /^-- Dumping (routines|events)/ { st = "x"; next }
st == "x" { next }
st == "h" { print; next }
trig { if ($0 ~ /^DELIMITER ;[ \t\r]*$/) trig = 0; next }
/^DELIMITER ;;/ { trig = 1; next }
st == "s" && R { next }
st == "s" && increate {
  if ($0 ~ /^  CONSTRAINT ` + "`" + `[^` + "`" + `]*` + "`" + ` (FOREIGN KEY|CHECK)/) next
  if ($0 ~ /^\)/) { if (held != "") { sub(/,$/, "", held); print held; held = "" }; increate = 0; print; next }
  if (held != "") print held
  held = $0; next
}
st == "s" && /^DROP TABLE / { next }
st == "s" && /^CREATE TABLE / { increate = 1; print rn($0); next }
st == "s" { print; next }
st == "d" && R && (/^(LOCK|UNLOCK) TABLES/ || /^\/\*!40000 ALTER TABLE/) { next }
st == "d" && (/^LOCK TABLES / || /^INSERT INTO / || /^\/\*!40000 ALTER TABLE /) { print rn($0); next }
st == "d" { print; next }
END { if (tx) print "COMMIT;"; for (t in nm) if (!(t in S) || !(t in D)) { print "flotila: " t " is not a table in the backup" > "/dev/stderr"; bad = 1 }; exit bad }`
}
