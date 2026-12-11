set -e
# Loads a dump (libsql_dump.sh: one JSON-escaped statement per line) in one
# transaction, dropping every table and view there first: a failure
# changes nothing.
A="Authorization: Bearer $PASSWORD"; U="http://$DBHOST:$DBPORT/v2/pipeline"
esc() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'; }
USER="name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'libsql\_%' ESCAPE '\'"
sql="SELECT 'DROP ' || type || ' IF EXISTS \"' || replace(name, '\"', '\"\"') || '\";' FROM sqlite_schema WHERE type IN ('table', 'view') AND $USER"
curl -fsS -H "$A" -H 'content-type: application/json' "$U" \
  -d "{\"requests\":[{\"type\":\"execute\",\"stmt\":{\"sql\":\"$(esc "$sql")\"}},{\"type\":\"close\"}]}" > /tmp/drops.json
drops=$(grep -o '"value":"\([^"\\]\|\\.\)*"' /tmp/drops.json | sed 's/^"value":"//; s/"$//' | tr '\n' ' ')
{
  printf '{"requests":[{"type":"sequence","sql":"PRAGMA foreign_keys=OFF; BEGIN; %s' "$drops"
  sed 's/$/\\n/' "$DUMP" | tr -d '\n'
  printf 'COMMIT;"},{"type":"close"}]}'
} > /tmp/restore.json
r=$(curl -fsS -H "$A" -H 'content-type: application/json' "$U" -d @/tmp/restore.json)
case "$r" in *'"type":"error"'*) echo "restore failed: $r" >&2; exit 1 ;; esac
echo "libsql: restored $(wc -l < "$DUMP") statements"
