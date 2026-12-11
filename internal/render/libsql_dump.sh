set -e
# A libSQL dump over the Hrana HTTP API, in one read transaction (sqld's own
# /dump stops silently at a table whose name needs quotes). Output: one SQL
# statement per line, JSON-string-escaped, which restore embeds as is.
A="Authorization: Bearer $PASSWORD"; U="http://$DBHOST:$DBPORT/v2/pipeline"
baton=null
# call <requests>: runs them on the stream (keeping the baton) and prints the
# text values of the results in order, still JSON-escaped, one per line.
call() {
  r=$(curl -fsS -H "$A" -H 'content-type: application/json' "$U" -d "{\"baton\":$baton,\"requests\":[$1]}")
  case "$r" in *'"type":"error"'*) echo "libsql: $r" >&2; return 1 ;; esac
  b=$(printf '%s' "$r" | grep -o '"baton":"[^"]*"' | head -n 1 | cut -d'"' -f4)
  baton=null; [ -z "$b" ] || baton="\"$b\""
  printf '%s' "$r" | grep -o '"value":"\([^"\\]\|\\.\)*"' | sed 's/^"value":"//; s/"$//'
}
esc() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'; }
q() { printf '{"type":"execute","stmt":{"sql":"%s"}}' "$(esc "$1")"; }
qraw() { printf '{"type":"execute","stmt":{"sql":"%s"}}' "$1"; }
USER="name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'libsql\_%' ESCAPE '\'"
# id <expr>: SQL that quotes the identifier <expr> evaluates to.
id() { printf '%s' "'\"' || replace($1, '\"', '\"\"') || '\"'"; }
call "$(q 'BEGIN')" > /dev/null
call "$(q "SELECT sql || ';' FROM sqlite_schema WHERE type = 'table' AND $USER ORDER BY rowid")"
# Per table a SELECT whose rows are its INSERT statements: quote() renders
# text, blobs and NULL exactly; reals keep 17 significant digits.
col="CASE typeof(' || $(id c.name) || ') WHEN ''real'' THEN printf(''%!.17g'', ' || $(id c.name) || ') ELSE quote(' || $(id c.name) || ') END"
gen="SELECT 'SELECT ''' || replace('INSERT INTO ' || $(id s.name) || '(' || (SELECT group_concat($(id c.name), ',') FROM pragma_table_info(s.name) c) || ') VALUES(', '''', '''''') || ''' || ' || (SELECT group_concat('$col', ' || '','' || ') FROM pragma_table_info(s.name) c) || ' || '');'' FROM ' || $(id s.name) FROM sqlite_schema s WHERE type = 'table' AND $USER ORDER BY rowid"
call "$(q "$gen")" > /tmp/selects
while IFS= read -r sel; do call "$(qraw "$sel")"; done < /tmp/selects
call "$(q "SELECT 'y' FROM sqlite_schema WHERE name = 'sqlite_sequence'")" > /tmp/seq
if [ -s /tmp/seq ]; then
  echo 'DELETE FROM sqlite_sequence;'
  call "$(q "SELECT 'INSERT INTO sqlite_sequence VALUES(' || quote(name) || ',' || seq || ');' FROM sqlite_sequence")"
fi
call "$(q "SELECT sql || ';' FROM sqlite_schema WHERE type IN ('index', 'trigger', 'view') AND sql IS NOT NULL AND $USER ORDER BY rowid"),$(q 'COMMIT'),{\"type\":\"close\"}"
