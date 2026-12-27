# Loads /alloc/data/qdrant (qdrant_backup.sh) into the Qdrant service at
# $DBHOST:$DBPORT: each collection's snapshot is uploaded with priority
# "snapshot" (the collection is created, or its data replaced), then the
# aliases are created again. Collections that are not in the backup stay.
set -e
D=/alloc/data/qdrant
U="http://$DBHOST:$DBPORT"
api() { curl -fsS -H "api-key: $PASSWORD" "$@"; }
enc() { printf '%s' "$1" | sed 's/%/%25/g; s/ /%20/g; s/#/%23/g; s/?/%3F/g'; }
[ -r "$D/collections" ] || { echo "flotila: the backup's list of collections cannot be read" >&2; exit 1; }
i=0
while IFS= read -r c; do
  i=$((i+1))
  api -X POST "$U/collections/$(enc "$c")/snapshots/upload?priority=snapshot&wait=true" -F "snapshot=@$D/$i.snapshot" >/dev/null
  echo "flotila: restored collection $c"
done < "$D/collections"
if [ -f "$D/aliases.json" ]; then
  grep -o '"alias_name":"[^"]*","collection_name":"[^"]*"' "$D/aliases.json" | while IFS= read -r a; do
    name=$(printf '%s' "$a" | cut -d'"' -f4)
    api -X POST "$U/collections/aliases?wait=true" -H 'content-type: application/json' \
      -d "{\"actions\":[{\"delete_alias\":{\"alias_name\":\"$name\"}}]}" >/dev/null 2>&1 || true
    api -X POST "$U/collections/aliases?wait=true" -H 'content-type: application/json' \
      -d "{\"actions\":[{\"create_alias\":{$a}}]}" >/dev/null
    echo "flotila: alias $name"
  done
fi
echo "flotila: restored $i collections"
