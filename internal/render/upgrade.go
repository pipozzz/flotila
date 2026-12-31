package render

import (
	"fmt"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// A major version upgrade copies a database into a new one that runs the
// target version: the copy job (one shot, the target's image, so its
// client tools are the newer ones, which read the older server) dumps the
// source over the network, loads the dump into the target and counts the
// rows of every table on both sides. The source is only read.

// UpgradeJobID is the copy job of an upgrade into database dstID.
func UpgradeJobID(dstID string) string { return "flotila-upgrade-" + dstID }

// UpgradeLine prefixes the lines the control plane reads back:
// "table <source rows> <target rows> <name>" ("-": no such table there).
const UpgradeLine = "flotila: "

// upgradeCount prints "<table>\t<rows>" for every table of the database
// $D at $H:$P with password $W, sorted by name.
func upgradeCount(kind string) string {
	switch kind {
	case "postgres":
		// Exact counts per table through query_to_xml (one statement);
		// TimescaleDB's own schemas (catalog, chunks) are left out: a
		// hypertable's count covers its chunks.
		q := `SELECT n.nspname || '.' || c.relname, (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind = 'r' AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE '\_timescaledb%' ORDER BY 1`
		return fmt.Sprintf(`count() { H=$1 P=$2 W=$3 D=$4; PGPASSWORD="$W" psql -h "$H" -p "$P" -U %s -d "$D" -v ON_ERROR_STOP=1 -tA -F '	' -c %s; }`, app.DBUser, shellQuote(q))
	default: // mysql, mariadb
		cli := "mysql"
		if kind == "mariadb" {
			cli = "mariadb"
		}
		return fmt.Sprintf(`count() { H=$1 P=$2 W=$3 D=$4
  MYSQL_PWD="$W" %[1]s -h "$H" -P "$P" -u %[2]s --default-character-set=utf8mb4 -N -B "$D" -e "SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE' ORDER BY 1" |
  while IFS= read -r t; do printf '%%s\t%%s\n' "$t" "$(MYSQL_PWD="$W" %[1]s -h "$H" -P "$P" -u %[2]s --default-character-set=utf8mb4 -N -B "$D" -e "SELECT COUNT(*) FROM %[3]s$t%[3]s")"; done; }`, cli, app.DBUser, "\\`")
	}
}

// upgradeCopy dumps the source, with the databases inside it, and loads
// it into the target.
func upgradeCopy(src, dst *app.Database) string {
	file := "/alloc/data/" + DumpFile[dst.Kind]
	script := dumpOne(dst.Kind, "SRC", "SRC_PASSWORD", src.Name, file) + dumpInner(dst.Kind, "SRC", "SRC_PASSWORD", src.Name) + fmt.Sprintf(`
for db in $dbs; do [ "$db" != "%[1]s" ] || { echo "%[2]sthe source has a database $db, the new add-on's own name: pick another name" >&2; exit 1; }; done
ls -l /alloc/data
`, dst.Name, UpgradeLine)
	if dst.Kind == "postgres" {
		script += pgRestoreFn + pgRestore(dst, "DST", "DST_PASSWORD", dst.Name, file)
	} else {
		cli, _ := myTools(dst.Kind)
		script += sqlClient(cli, "DST", "DST_PASSWORD", app.DBUser) + " " + dst.Name + " < " + file
	}
	return script + loadInner(dst, "DST", "DST_PASSWORD")
}

// UpgradeJob copies src into dst (same kind, newer version) and checks
// the row counts. Both passwords are in the job's own variable
// (SRC_PASSWORD, DST_PASSWORD); the addresses come from Consul. A table
// whose counts differ (a write to the source during the copy) fails the
// job after listing every table.
func UpgradeJob(src, dst *app.Database, runID string) *api.Job {
	id := UpgradeJobID(dst.ID)
	job, tg := oneShot(id, map[string]string{"flotila": "upgrade", "flotila.app": dst.ID, "flotila.from": src.ID, "flotila.upgrade": runID})
	// The main databases have their own names; tables of one inside are
	// counted as "<database>/<table>".
	counts := func(at, main, out string) string {
		return fmt.Sprintf(`count "$%[1]sHOST" "$%[1]sPORT" "$%[1]s_PASSWORD" %[2]s > %[3]s
for db in $dbs; do
  count "$%[1]sHOST" "$%[1]sPORT" "$%[1]s_PASSWORD" "$db" > /alloc/data/count.tsv
  sed "s|^|$db/|" /alloc/data/count.tsv >> %[3]s
done
`, at, main, out)
	}
	script := "set -e\n" + upgradeCount(dst.Kind) + "\n" +
		fmt.Sprintf(`echo "%[1]scopying %[2]s (%[3]s) into %[4]s (%[5]s)"
`, UpgradeLine, src.ID, src.Version, dst.ID, dst.Version) +
		upgradeCopy(src, dst) + "\n" +
		fmt.Sprintf("echo \"%[1]scopied; counting rows\"\n", UpgradeLine) +
		counts("SRC", src.Name, "/alloc/data/src.tsv") +
		counts("DST", dst.Name, "/alloc/data/dst.tsv") +
		fmt.Sprintf(`bad=0
cut -f1 /alloc/data/src.tsv /alloc/data/dst.tsv | sort -u > /alloc/data/tables
while IFS= read -r t; do
  a=$(awk -F '\t' -v t="$t" '$1 == t { print $2 }' /alloc/data/src.tsv); b=$(awk -F '\t' -v t="$t" '$1 == t { print $2 }' /alloc/data/dst.tsv)
  echo "%[1]stable ${a:--} ${b:--} $t"
  [ -n "$a" ] && [ "$a" = "$b" ] || bad=$((bad+1))
done < /alloc/data/tables
[ "$bad" -eq 0 ] || { echo "%[1]scheck failed: $bad tables differ (writes during the copy?)" >&2; exit 1; }
echo "%[1]scheck passed"`, UpgradeLine)
	t := api.NewTask("copy", "docker").
		SetConfig("image", dst.Image()).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript(literal(script)))
	burst(t, 500, 512)
	t.Templates = []*api.Template{{
		EmbeddedTmpl: ptr(ownVar(id) + fmt.Sprintf(`{{ range service %q }}SRCHOST={{ .Address }}
SRCPORT={{ .Port }}
{{ end }}{{ range service %q }}DSTHOST={{ .Address }}
DSTPORT={{ .Port }}
{{ end }}`, src.ID, dst.ID)),
		DestPath: ptr("secrets/db.env"),
		Envvars:  ptr(true),
	}}
	consulReader(t)
	tg.Tasks = []*api.Task{t}
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(4096)} // room for the dump
	return job
}
