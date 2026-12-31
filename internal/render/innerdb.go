package render

import (
	"fmt"
	"slices"
	"strings"

	"github.com/pipozzz/flotila/internal/app"
)

// Databases inside an add-on (a link's database, app/linkdb.go) in the
// jobs that copy one: a backup dumps each into a file of its own next to
// the main database's (db--<name>.pgc, .sql), so a snapshot holds the
// whole add-on; restores, drills and upgrades load every file they find
// and make the databases that are missing. Postgres lists them from
// pg_database (also those made by hand); MySQL and MariaDB list what the
// shared user may use, which flotila grants when it makes one.

// innerPrefix starts the dump files of the databases inside an add-on.
const innerPrefix = "db--"

// InnerDumpFile is the dump file of a database inside an add-on.
func InnerDumpFile(kind, name string) string {
	return innerPrefix + name + strings.TrimPrefix(DumpFile[kind], "dump")
}

func hasInner(kind string) bool { return slices.Contains(app.LinkRoleKinds, kind) }

// pgClient and sqlClient start a client command against the server in
// $<at>HOST:$<at>PORT with the password in $<pw>.
func pgClient(bin, at, pw string) string {
	return fmt.Sprintf(`PGPASSWORD="$%s" %s -h "$%sHOST" -p "$%[3]sPORT" -U %[4]s`, pw, bin, at, app.DBUser)
}

func sqlClient(bin, at, pw, user string) string {
	return fmt.Sprintf(`MYSQL_PWD="$%s" %s -h "$%sHOST" -P "$%[3]sPORT" -u %[4]s`, pw, bin, at, user)
}

// myTools are a MySQL-like kind's client and dump commands.
func myTools(kind string) (cli, dump string) {
	if kind == "mariadb" {
		return "mariadb", "mariadb-dump --single-transaction --no-tablespaces"
	}
	return "mysql", "mysqldump --single-transaction --no-tablespaces " + noGTID
}

// dumpOne dumps one database (a name, or a shell variable) into out.
func dumpOne(kind, at, pw, name, out string) string {
	if kind == "postgres" {
		return fmt.Sprintf(`%s --no-owner -Fc %s -f %s`, pgClient("pg_dump", at, pw), name, out)
	}
	_, dump := myTools(kind)
	bin, opts, _ := strings.Cut(dump, " ")
	return fmt.Sprintf(`%s %s %s > %s`, sqlClient(bin, at, pw, app.DBUser), opts, name, out)
}

// listInner prints the names of the databases inside an add-on whose
// main one is main.
func listInner(kind, at, pw, main string) string {
	if kind == "postgres" {
		return fmt.Sprintf(`%s -d %s -v ON_ERROR_STOP=1 -tAc %s`, pgClient("psql", at, pw), main,
			shellQuote(fmt.Sprintf(`SELECT datname FROM pg_database WHERE NOT datistemplate AND datallowconn AND datname NOT IN ('postgres', '%s') AND datname ~ '%s' ORDER BY 1`, main, app.InnerDBPattern)))
	}
	cli, _ := myTools(kind)
	return fmt.Sprintf(`%s -N -B -e %s`, sqlClient(cli, at, pw, app.DBUser),
		shellQuote(fmt.Sprintf(`SELECT schema_name FROM information_schema.schemata WHERE schema_name NOT IN ('mysql', 'sys', 'information_schema', 'performance_schema', '%s') AND schema_name REGEXP '%s' ORDER BY 1`, main, app.InnerDBPattern)))
}

// dumpInner dumps every database inside the add-on, for a script with
// set -e. No ${}: backup scripts are not escaped for Nomad.
func dumpInner(kind, at, pw, main string) string {
	return fmt.Sprintf(`
dbs=$(%s)
for db in $dbs; do
  echo "flotila: dumping the database $db"
  %s
done`, listInner(kind, at, pw, main), dumpOne(kind, at, pw, `"$db"`, `"/alloc/data/`+InnerDumpFile(kind, "$db")+`"`))
}

// makeInner makes the database $db when it is missing; only roles that
// were granted it connect.
func makeInner(kind, at, pw, main string) string {
	if kind == "postgres" {
		psql := pgClient("psql", at, pw) + " -d " + main + " -v ON_ERROR_STOP=1 -q"
		return fmt.Sprintf(`[ "$(%[1]s -tAc "SELECT 1 FROM pg_database WHERE datname = '$db'")" = 1 ] || %[1]s -c "CREATE DATABASE \"$db\""
  %[1]s -c "REVOKE ALL ON DATABASE \"$db\" FROM PUBLIC"`, psql)
	}
	cli, _ := myTools(kind)
	// As root: the shared user may not make databases.
	return fmt.Sprintf(`%s -e "CREATE DATABASE IF NOT EXISTS \`+"`"+`$db\`+"`"+`; GRANT ALL PRIVILEGES ON \`+"`"+`$(echo "$db" | sed 's/_/\\_/g')\`+"`"+`.* TO '%s'@'%%'"`,
		sqlClient(cli, at, pw, "root"), app.DBUser)
}

// loadInner loads every dump file of a database inside an add-on.
func loadInner(d *app.Database, at, pw string) string {
	var load string
	if d.Kind == "postgres" {
		load = pgRestore(d, at, pw, `"$db"`, `"$f"`)
	} else {
		cli, _ := myTools(d.Kind)
		load = sqlClient(cli, at, pw, app.DBUser) + ` "$db" < "$f"`
	}
	ext := strings.TrimPrefix(DumpFile[d.Kind], "dump")
	return fmt.Sprintf(`
for f in /alloc/data/%[1]s*%[2]s; do
  [ -f "$f" ] || continue
  db=$(basename "$f" %[2]s); db=${db#%[1]s}
  [ "$db" != "%[3]s" ] || { echo "flotila: the database $db is not restored: this add-on's main database has its name" >&2; continue; }
  echo "flotila: restoring the database $db"
  %[4]s
  %[5]s
done`, innerPrefix, ext, d.Name, makeInner(d.Kind, at, pw, d.Name), load)
}

// pgRestoreFn is the shell function pgr: pg_restore in one transaction,
// and again without the grants when the dump names roles this server does
// not have (a backup of another add-on: its apps' users are not here).
// The password is its first argument.
const pgRestoreFn = `pgr() {
  pw=$1; shift
  if PGPASSWORD="$pw" pg_restore "$@" 2>/tmp/pgr.err; then cat /tmp/pgr.err >&2; return 0; fi
  if ! grep -q 'role ".*" does not exist' /tmp/pgr.err; then cat /tmp/pgr.err >&2; return 1; fi
  echo "flotila: the dump names users this add-on does not have; restoring without its grants"
  PGPASSWORD="$pw" pg_restore --no-acl "$@"
}
`

// pgRestore loads file into database name; the script starts with
// pgRestoreFn. --clean drops the objects in the dump first; one
// transaction, so a failed restore leaves the database as it was.
func pgRestore(d *app.Database, at, pw, name, file string) string {
	return timescaleRestore(d, pgClient("psql", at, pw)+" -d "+name,
		fmt.Sprintf(`pgr "$%s" -h "$%sHOST" -p "$%[2]sPORT" -U %[3]s -d `, pw, at, app.DBUser)+name+` --clean --if-exists --no-owner --single-transaction --exit-on-error `+file)
}
