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
// at $H:$P with password $W, sorted by name.
func upgradeCount(kind, name string) string {
	switch kind {
	case "postgres":
		// Exact counts per table through query_to_xml (one statement);
		// TimescaleDB's own schemas (catalog, chunks) are left out: a
		// hypertable's count covers its chunks.
		q := `SELECT n.nspname || '.' || c.relname, (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind = 'r' AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE '\_timescaledb%' ORDER BY 1`
		return fmt.Sprintf(`count() { H=$1 P=$2 W=$3; PGPASSWORD="$W" psql -h "$H" -p "$P" -U %s -d %s -v ON_ERROR_STOP=1 -tA -F '	' -c %s; }`, app.DBUser, name, shellQuote(q))
	default: // mysql, mariadb
		cli := "mysql"
		if kind == "mariadb" {
			cli = "mariadb"
		}
		return fmt.Sprintf(`count() { H=$1 P=$2 W=$3
  MYSQL_PWD="$W" %[1]s -h "$H" -P "$P" -u %[2]s --default-character-set=utf8mb4 -N -B %[3]s -e "SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE' ORDER BY 1" |
  while IFS= read -r t; do printf '%%s\t%%s\n' "$t" "$(MYSQL_PWD="$W" %[1]s -h "$H" -P "$P" -u %[2]s --default-character-set=utf8mb4 -N -B %[3]s -e "SELECT COUNT(*) FROM %[4]s$t%[4]s")"; done; }`, cli, app.DBUser, name, "\\`")
	}
}

// upgradeCopy dumps the source and loads it into the target.
func upgradeCopy(src, dst *app.Database) string {
	switch dst.Kind {
	case "postgres":
		restore := fmt.Sprintf(`PGPASSWORD="$DST_PASSWORD" pg_restore -h "$DSTHOST" -p "$DSTPORT" -U %[1]s -d %[2]s --clean --if-exists --no-owner --single-transaction --exit-on-error /alloc/data/dump.pgc`, app.DBUser, dst.Name)
		return fmt.Sprintf(`PGPASSWORD="$SRC_PASSWORD" pg_dump -h "$SRCHOST" -p "$SRCPORT" -U %[1]s --no-owner -Fc %[2]s -f /alloc/data/dump.pgc
ls -l /alloc/data/dump.pgc
%[3]s`, app.DBUser, src.Name, timescaleRestore(dst, `PGPASSWORD="$DST_PASSWORD" psql -h "$DSTHOST" -p "$DSTPORT" -U `+app.DBUser+" -d "+dst.Name, restore))
	case "mysql":
		return fmt.Sprintf(`MYSQL_PWD="$SRC_PASSWORD" mysqldump -h "$SRCHOST" -P "$SRCPORT" -u %[1]s --single-transaction --no-tablespaces `+noGTID+` %[2]s > /alloc/data/dump.sql
ls -l /alloc/data/dump.sql
MYSQL_PWD="$DST_PASSWORD" mysql -h "$DSTHOST" -P "$DSTPORT" -u %[1]s %[3]s < /alloc/data/dump.sql`, app.DBUser, src.Name, dst.Name)
	default: // mariadb
		return fmt.Sprintf(`MYSQL_PWD="$SRC_PASSWORD" mariadb-dump -h "$SRCHOST" -P "$SRCPORT" -u %[1]s --single-transaction --no-tablespaces %[2]s > /alloc/data/dump.sql
ls -l /alloc/data/dump.sql
MYSQL_PWD="$DST_PASSWORD" mariadb -h "$DSTHOST" -P "$DSTPORT" -u %[1]s %[3]s < /alloc/data/dump.sql`, app.DBUser, src.Name, dst.Name)
	}
}

// UpgradeJob copies src into dst (same kind, newer version) and checks
// the row counts. Both passwords are in the job's own variable
// (SRC_PASSWORD, DST_PASSWORD); the addresses come from Consul. A table
// whose counts differ (a write to the source during the copy) fails the
// job after listing every table.
func UpgradeJob(src, dst *app.Database, runID string) *api.Job {
	id := UpgradeJobID(dst.ID)
	job, tg := oneShot(id, map[string]string{"flotila": "upgrade", "flotila.app": dst.ID, "flotila.from": src.ID, "flotila.upgrade": runID})
	script := "set -e\n" + upgradeCount(dst.Kind, src.Name) + "\n" +
		fmt.Sprintf(`echo "%[1]scopying %[2]s (%[3]s) into %[4]s (%[5]s)"
`, UpgradeLine, src.ID, src.Version, dst.ID, dst.Version) +
		upgradeCopy(src, dst) + "\n" +
		fmt.Sprintf(`echo "%[1]scopied; counting rows"
count "$SRCHOST" "$SRCPORT" "$SRC_PASSWORD" > /alloc/data/src.tsv
`, UpgradeLine) +
		// The target's database has its own name: count it there.
		upgradeCount(dst.Kind, dst.Name) + "\n" +
		fmt.Sprintf(`count "$DSTHOST" "$DSTPORT" "$DST_PASSWORD" > /alloc/data/dst.tsv
bad=0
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
	t.Resources = &api.Resources{CPU: ptr(500), MemoryMB: ptr(512)}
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
