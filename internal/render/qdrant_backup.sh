# Backs up the Qdrant service at $DBHOST:$DBPORT (API key in $PASSWORD)
# into /alloc/data/qdrant: a snapshot of each collection (<n>.snapshot, the
# n-th line of "collections" names it) and the aliases (aliases.json). Each
# snapshot is taken through the API, downloaded and deleted on the server.
set -e
D=/alloc/data/qdrant
U="http://$DBHOST:$DBPORT"
api() { curl -fsS -H "api-key: $PASSWORD" "$@"; }
enc() { printf '%s' "$1" | sed 's/%/%25/g; s/ /%20/g; s/#/%23/g; s/?/%3F/g'; }
rm -rf "$D"
mkdir -p "$D"
: > "$D/collections"
api "$U/collections" > "$D/list.json"
{ grep -o '"name":"[^"]*"' "$D/list.json" || true; } | cut -d'"' -f4 > "$D/names"
i=0
while IFS= read -r c; do
  [ -n "$c" ] || continue
  i=$((i+1))
  e=$(enc "$c")
  snap=$(api -X POST "$U/collections/$e/snapshots?wait=true" | grep -o '"name":"[^"]*"' | head -1 | cut -d'"' -f4)
  [ -n "$snap" ] || { echo "flotila: no snapshot of collection $c" >&2; exit 1; }
  api "$U/collections/$e/snapshots/$(enc "$snap")" -o "$D/$i.snapshot"
  api -X DELETE "$U/collections/$e/snapshots/$(enc "$snap")?wait=true" >/dev/null
  printf '%s\n' "$c" >> "$D/collections"
  echo "flotila: collection $c: $(wc -c < "$D/$i.snapshot") bytes"
done < "$D/names"
rm -f "$D/names" "$D/list.json"
api "$U/aliases" > "$D/aliases.json"
echo "flotila: backed up $i collections"
