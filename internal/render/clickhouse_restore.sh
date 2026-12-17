# Loads /alloc/data/clickhouse (clickhouse_dump.sh) into the database $DB:
# drops each table of the dump (views first), then creates the tables in
# order and inserts their rows. Tables that are not in the dump stay. A dump
# of another database (a clone) has its name replaced by $DB in the
# statements.
# shellcheck disable=SC2016 # backticks quote ClickHouse identifiers
set -e
D=/alloc/data/clickhouse
q() { curl -sS --fail-with-body -H "X-ClickHouse-User: app" -H "X-ClickHouse-Key: $PASSWORD" "http://$DBHOST:$DBPORT/" --url-query "database=$DB" "$@"; }
ident() { printf '`%s`' "$(printf '%s' "$1" | sed 's/`/\\`/g')"; }
SRC=$(cat "$D/database")
curl -sS --fail-with-body -H "X-ClickHouse-User: app" -H "X-ClickHouse-Key: $PASSWORD" "http://$DBHOST:$DBPORT/" --data-binary "CREATE DATABASE IF NOT EXISTS $DB" >/dev/null
n=$(wc -l < "$D/tables")
i=$n
while [ "$i" -gt 0 ]; do
  name=$(sed -n "${i}p" "$D/tables" | cut -f1)
  q --data-binary "DROP TABLE IF EXISTS $(ident "$name") SYNC" >/dev/null
  i=$((i-1))
done
i=0
while IFS="$(printf '\t')" read -r name _; do
  i=$((i+1))
  if [ "$SRC" = "$DB" ]; then cat "$D/$i.sql"; else sed -E "s/(^|[ (,\`])$SRC\./\1$DB./g" "$D/$i.sql"; fi | q --data-binary @- >/dev/null
  if [ -f "$D/$i.native" ]; then
    q --url-query "query=INSERT INTO $(ident "$name") FORMAT Native" --data-binary @"$D/$i.native" >/dev/null
  fi
done < "$D/tables"
echo "flotila: restored $n tables into $DB"
