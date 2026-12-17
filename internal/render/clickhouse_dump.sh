# Dumps the ClickHouse database $DB over HTTP into /alloc/data/clickhouse:
# "tables" lists the tables in creation order (TSV: name, has data), and
# each table N has its CREATE statement in N.sql and its rows in N.native.
# Views come after the tables they read; a materialized view without a TO
# table keeps its rows (its inner table is not listed). Dictionaries and
# tables of other engines (Kafka, URL, Distributed, ...) keep only their
# definition.
# shellcheck disable=SC2016 # backticks quote ClickHouse identifiers
set -e
D=/alloc/data/clickhouse
q() { curl -sS --fail-with-body -H "X-ClickHouse-User: app" -H "X-ClickHouse-Key: $PASSWORD" "http://$DBHOST:$DBPORT/" --url-query "database=$DB" "$@"; }
rm -rf "$D"; mkdir -p "$D"
printf '%s' "$DB" > "$D/database"
q --data-binary "SELECT name, engine LIKE '%MergeTree' OR engine IN ('Log', 'TinyLog', 'StripeLog', 'Memory') OR (engine = 'MaterializedView' AND NOT match(create_table_query, '^CREATE MATERIALIZED VIEW \\\\S+ TO ')) FROM system.tables WHERE database = currentDatabase() AND NOT is_temporary AND NOT startsWith(name, '.inner') AND engine != 'Dictionary' ORDER BY engine IN ('View', 'MaterializedView', 'LiveView', 'WindowView'), metadata_modification_time, name FORMAT TSV" > "$D/tables"
n=0
while IFS="$(printf '\t')" read -r name data; do
  n=$((n+1))
  id="\`$(printf '%s' "$name" | sed 's/`/\\`/g')\`"
  q --data-binary "SHOW CREATE TABLE $id FORMAT TSVRaw" > "$D/$n.sql"
  if [ "$data" = 1 ]; then
    q --data-binary "SELECT * FROM $id FORMAT Native" > "$D/$n.native"
  fi
done < "$D/tables"
echo "flotila: dumped $n tables of $DB"
