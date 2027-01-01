package render

import (
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/nomad/api"
	"github.com/pipozzz/flotila/internal/app"
)

// An import fills a database from an external one by URL: a one-shot job
// in the database's own image (its client tools) whose prestart task
// "fetch" dumps the source into the allocation's directory, the way a
// restore's fetch task puts a backup there, and whose "restore" task
// loads that file with the restore's own script (restoreScript). The
// source's address, user and password are items of the job's own
// variable (app.ImportSource.Env), next to the database's PASSWORD:
// nothing secret is in the job's spec or on a command line, and the
// scripts never print them.
//
// SQL kinds count the rows of every table in the source right after the
// dump and in the database after the load: "flotila: table <source>
// <database> <name>" lines ("-": no such table in the database).

// ImportJobID is the import job of a database.
func ImportJobID(dbID string) string { return "flotila-import-" + dbID }

// ImportLine prefixes the lines the control plane reads back.
const ImportLine = "flotila: "

// importSrcCount prints "<table>\t<rows>" for every table of the source.
func importSrcCount(kind string) string {
	switch kind {
	case "postgres":
		q := `SELECT n.nspname || '.' || c.relname, (xpath('/row/c/text()', query_to_xml(format('SELECT count(*) AS c FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind = 'r' AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE '\_timescaledb%' ORDER BY 1`
		return fmt.Sprintf(`srccount() { PGPASSWORD="$SRC_PASSWORD" psql -d "$SRC_URL" -v ON_ERROR_STOP=1 -tA -F '	' -c %s; }`, shellQuote(q))
	case "mysql", "mariadb":
		cli := "mysql"
		if kind == "mariadb" {
			cli = "mariadb"
		}
		return fmt.Sprintf(`srccount() {
  MYSQL_PWD="$SRC_PASSWORD" %[1]s -h "$SRC_HOST" -P "$SRC_PORT" -u "$SRC_USER" $SRC_SSL --default-character-set=utf8mb4 -N -B "$SRC_DB" -e "SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE' ORDER BY 1" > /alloc/data/src.names
  while IFS= read -r t; do printf '%%s\t%%s\n' "$t" "$(MYSQL_PWD="$SRC_PASSWORD" %[1]s -h "$SRC_HOST" -P "$SRC_PORT" -u "$SRC_USER" $SRC_SSL --default-character-set=utf8mb4 -N -B "$SRC_DB" -e "SELECT COUNT(*) FROM %[2]s$t%[2]s")"; done < /alloc/data/src.names; }`, cli, "\\`")
	}
	return ""
}

// redisDumpLua reads a batch of keys of the selected database: the next
// SCAN cursor, then key, DUMP payload (both hex, so binary-safe through
// redis-cli --raw) and the TTL in milliseconds (0: none) per key.
const redisDumpLua = `local function hex(s) return (s:gsub('.', function(c) return string.format('%02x', string.byte(c)) end)) end ` +
	`local r = redis.call('SCAN', ARGV[1], 'COUNT', 200) local out = {r[1]} ` +
	`for _, k in ipairs(r[2]) do local d = redis.call('DUMP', k) if d then local t = redis.call('PTTL', k) if t < 0 then t = 0 end ` +
	`out[#out+1] = hex(k) out[#out+1] = hex(d) out[#out+1] = tostring(t) end end return out`

// redisLoadLua restores one key from redisDumpLua's hex.
const redisLoadLua = `local function unhex(h) return (h:gsub('..', function(x) return string.char(tonumber(x, 16)) end)) end ` +
	`redis.call('RESTORE', unhex(ARGV[1]), ARGV[3], unhex(ARGV[2]), 'REPLACE') return 1`

// importFetch dumps the source into /alloc/data/<DumpFile>.
func importFetch(kind string) string {
	out := "/alloc/data/" + DumpFile[kind]
	switch kind {
	case "postgres":
		// No owners or grants: the source's roles do not exist here.
		return fmt.Sprintf(`PGPASSWORD="$SRC_PASSWORD" pg_dump -d "$SRC_URL" --no-owner --no-acl -Fc -f %[1]s.tmp
mv %[1]s.tmp %[1]s`, out)
	case "mysql":
		// DEFINER clauses name the source's users; the database's own user
		// may not create objects for others.
		return fmt.Sprintf("MYSQL_PWD=\"$SRC_PASSWORD\" mysqldump -h \"$SRC_HOST\" -P \"$SRC_PORT\" -u \"$SRC_USER\" $SRC_SSL --single-transaction --no-tablespaces --set-gtid-purged=OFF --column-statistics=0 \"$SRC_DB\" > %[1]s.tmp\n"+
			"sed -i -E 's/DEFINER=`[^`]*`@`[^`]*`//g' %[1]s.tmp\nmv %[1]s.tmp %[1]s", out)
	case "mariadb":
		return fmt.Sprintf("MYSQL_PWD=\"$SRC_PASSWORD\" mariadb-dump -h \"$SRC_HOST\" -P \"$SRC_PORT\" -u \"$SRC_USER\" $SRC_SSL --single-transaction --no-tablespaces \"$SRC_DB\" > %[1]s.tmp\n"+
			"sed -i -E 's/DEFINER=`[^`]*`@`[^`]*`//g' %[1]s.tmp\nmv %[1]s.tmp %[1]s", out)
	case "mongodb":
		// The password through a config file (escaped for YAML), not argv.
		return fmt.Sprintf(`set --
if [ -n "$SRC_PASSWORD" ]; then
  printf 'password: "%%s"\n' "$(printf '%%s' "$SRC_PASSWORD" | sed 's/[\\"]/\\&/g')" > "$NOMAD_SECRETS_DIR/src.yaml"
  set -- --config "$NOMAD_SECRETS_DIR/src.yaml"
fi
mongodump --uri "$SRC_URL" "$@" --db "$SRC_DB" --archive=%[1]s.tmp
mv %[1]s.tmp %[1]s`, out)
	default: // redis, valkey
		// A snapshot of the whole source (SYNC) when it allows one; else the
		// keys of the URL's database one by one (DUMP + RESTORE through Lua)
		// into a throwaway server here, saved as the same file.
		return redisBins(kind, fmt.Sprintf(`set -- -h "$SRC_HOST" -p "$SRC_PORT" $SRC_TLS --no-auth-warning
[ -z "$SRC_USER" ] || set -- "$@" --user "$SRC_USER"
if [ -n "$SRC_PASSWORD" ]; then export REDISCLI_AUTH="$SRC_PASSWORD"; fi
echo "%[2]sthe source's database $SRC_DB holds $(redis-cli "$@" -n "$SRC_DB" dbsize) keys"
if redis-cli "$@" --rdb %[1]s.tmp >/alloc/data/rdb.log 2>&1; then
  mv %[1]s.tmp %[1]s
  echo "%[2]scopied the source's snapshot (every database)"
else
  tail -2 /alloc/data/rdb.log
  echo "%[2]sthe source refused a snapshot; copying the keys of database $SRC_DB one by one"
  rm -f %[1]s.tmp
  redis-server --port 6390 --bind 127.0.0.1 --dir /alloc/data --dbfilename %[3]s --appendonly no --save "" --daemonize yes --logfile /alloc/data/copy.log
  L="redis-cli -p 6390"
  i=0; until [ "$($L ping 2>/dev/null)" = PONG ]; do i=$((i+1)); [ $i -gt 60 ] && { tail -5 /alloc/data/copy.log; exit 1; }; sleep 1; done
  DUMP=%[4]s
  LOAD=%[5]s
  cursor=0
  while :; do
    redis-cli "$@" -n "$SRC_DB" --raw EVAL "$DUMP" 0 "$cursor" > /alloc/data/batch
    cursor=$(head -n 1 /alloc/data/batch)
    tail -n +2 /alloc/data/batch | awk -v lua="$LOAD" 'NR%%3==1{k=$0} NR%%3==2{d=$0} NR%%3==0{printf "*6\r\n$4\r\nEVAL\r\n$%%d\r\n%%s\r\n$1\r\n0\r\n$%%d\r\n%%s\r\n$%%d\r\n%%s\r\n$%%d\r\n%%s\r\n", length(lua), lua, length(k), k, length(d), d, length($0), $0}' > /alloc/data/batch.resp
    [ ! -s /alloc/data/batch.resp ] || $L --pipe < /alloc/data/batch.resp > /dev/null
    [ "$cursor" != 0 ] || break
  done
  rm -f /alloc/data/batch /alloc/data/batch.resp
  echo "%[2]scopied $($L dbsize) keys"
  $L save > /dev/null
  $L shutdown nosave > /dev/null 2>&1 || true
fi`, out, ImportLine, DumpFile[kind], shellQuote(redisDumpLua), shellQuote(redisLoadLua)))
	}
}

// ImportJob renders the import of d; importID is in its meta
// (flotila.import) so each import is a new job version. database names one
// inside the add-on to fill instead of its main one.
func ImportJob(d *app.Database, importID, database string) (*api.Job, error) {
	if !slices.Contains(app.ImportKinds, d.Kind) {
		return nil, fmt.Errorf("import is for %s, not %s", strings.Join(app.ImportKinds, ", "), d.Kind)
	}
	d, _ = inDatabase(d, database)
	id := ImportJobID(d.ID)
	job, tg := oneShot(id, map[string]string{"flotila": "import", "flotila.app": d.ID, "flotila.import": importID})
	sql := importSrcCount(d.Kind) != ""

	fetch := "set -e\n"
	if sql {
		fetch += importSrcCount(d.Kind) + "\n"
	}
	fetch += fmt.Sprintf(`echo "%[1]sdumping the source into %[2]s"
`, ImportLine, d.ID) + importFetch(d.Kind) + "\nls -l /alloc/data\n"
	if sql {
		fetch += fmt.Sprintf(`if srccount > /alloc/data/src.tsv.tmp; then mv /alloc/data/src.tsv.tmp /alloc/data/src.tsv; else echo "%[1]sthe source's rows could not be counted" >&2; : > /alloc/data/src.tsv; fi
echo "%[1]sthe source has $(wc -l < /alloc/data/src.tsv) tables"
`, ImportLine)
	}
	ft := api.NewTask("fetch", "docker").
		SetConfig("image", d.Image()).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript(literal(fetch))).
		SetLifecycle(&api.TaskLifecycle{Hook: "prestart"})
	mem := 512
	if app.RedisLike(d.Kind) {
		// The key copy fills a throwaway server of the database's size.
		mem = max(mem, d.MemoryMB+256)
	}
	burst(ft, 500, mem)
	ft.Templates = []*api.Template{{EmbeddedTmpl: ptr(ownVar(id)), DestPath: ptr("secrets/db.env"), Envvars: ptr(true)}}

	load := "set -e\n"
	if sql {
		load += upgradeCount(d.Kind) + "\n"
	}
	load += fmt.Sprintf(`echo "%[1]sloading into %[2]s"
`, ImportLine, d.ID) + restoreScript(d) + "\n" + fmt.Sprintf(`echo "%[1]sloaded"
`, ImportLine)
	if sql {
		load += fmt.Sprintf(`if ! count "$DBHOST" "$DBPORT" "$PASSWORD" %[2]s > /alloc/data/dst.tsv; then echo "%[1]sthe database's rows could not be counted" >&2; : > /alloc/data/dst.tsv; fi
awk -F '\t' 'NR == FNR { n[$1] = $2; next } { b = ($1 in n) ? n[$1] : "-"; print "%[1]stable " $2 " " b " " $1 }' /alloc/data/dst.tsv /alloc/data/src.tsv
`, ImportLine, d.Name)
	}
	rt := api.NewTask("restore", "docker").
		SetConfig("image", d.Image()).
		SetConfig("entrypoint", []string{"/bin/sh", "-c"}).
		SetConfig("args", batchScript(literal(load)))
	burst(rt, 500, 512)
	rt.Templates = []*api.Template{{
		EmbeddedTmpl: ptr(ownVar(id) + fmt.Sprintf(`{{ range service %q }}DBHOST={{ .Address }}
DBPORT={{ .Port }}
{{ end }}`, backupService(d))),
		DestPath: ptr("secrets/db.env"),
		Envvars:  ptr(true),
	}}
	consulReader(rt)
	if app.RedisLike(d.Kind) {
		// The database replicates from the throwaway server on this port
		// (redisRestore).
		tg.Networks = []*api.NetworkResource{{DynamicPorts: []api.Port{{Label: "src", To: 6379}}}}
		rt.SetConfig("ports", []string{"src"})
	}
	tg.Tasks = []*api.Task{ft, rt}
	tg.EphemeralDisk = &api.EphemeralDisk{SizeMB: ptr(4096)} // room for the dump
	return job, nil
}
