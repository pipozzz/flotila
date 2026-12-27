#!/usr/bin/env bash
# Disaster recovery drill (docs/guide/disaster-recovery.md): a cluster with
# backups to a restic REST server, an app with a secret and basic auth, a
# Postgres database with a row; then every node is destroyed and a new
# cluster is built from the backups alone and the snapshot key (the age
# identity the first run wrote, kept outside the cluster).
#   test/bootstrap/dr.sh            (NODES=2: the new cluster also joins a node)
set -euo pipefail
cd "$(dirname "$0")"
NET=flotila-bs
export RESTIC_REPOSITORY=rest:http://10.88.0.7:8000/flotila RESTIC_PASSWORD=drill-password
NODES=${NODES:-2}
# jq in a container when the host has none (the nodes come and go here).
command -v jq >/dev/null || jq() { docker run --rm -i ghcr.io/jqlang/jq:1.7.1 "$@"; }

docker network inspect $NET >/dev/null 2>&1 || docker network create --subnet 10.88.0.0/24 $NET >/dev/null
docker rm -f flotila-bs-restic >/dev/null 2>&1 || true
docker run -d --name flotila-bs-restic --network $NET --ip 10.88.0.7 -e DISABLE_AUTHENTICATION=1 restic/rest-server:0.13.0 >/dev/null

nomad() { docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"; }
api() { # METHOD PATH [json]
  docker exec bs1 sh -c 'curl -sk -m 60 -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" -H "Content-Type: application/json" --resolve admin.bs.localhost:443:127.0.0.1 "https://admin.bs.localhost$2" ${3:+--data-binary "$3"}' sh "$@"
}
web() { docker exec bs1 curl -sk -o /dev/null -w '%{http_code}' --resolve web.bs.localhost:443:127.0.0.1 "$@" https://web.bs.localhost/; }
psql() { nomad alloc exec -job shop--prod--main psql -U app -d main -tAc "$1"; }
until_ok() { # seconds description cmd...
  local t=$1 d=$2; shift 2
  for _ in $(seq $((t / 5))); do "$@" >/dev/null 2>&1 && return 0; sleep 5; done
  echo "timeout: $d" >&2; return 1
}
restic_snaps() { docker run --rm --network $NET -e RESTIC_REPOSITORY -e RESTIC_PASSWORD restic/restic:0.17.3 snapshots --json; }
api_up() { api GET /api/system | grep -q '"version"'; }
db_up() { nomad alloc exec -job shop--prod--main pg_isready; }
db_snap() { restic_snaps | jq -e 'length >= 1'; }
two_snaps() { [ "$(restic_snaps | jq length)" -ge 2 ]; }

echo "==> old cluster"
NODES=1 ./up.sh >/dev/null
until_ok 600 "flotila API" api_up
api PUT /api/projects/shop '{"environments":["prod"]}' >/dev/null
api PUT /api/addons/shop--prod--main '{"kind":"postgres","version":"17-alpine","backup":{"schedule":"0 3 * * *"}}' >/dev/null
api PUT /api/apps/shop--prod--web '{"image":"traefik/whoami:v1.10","env":{"SECRET_KEY":"s3cr3t-value"},"addons":[{"addon":"shop--prod--main","env":"DATABASE_URL"}],"services":[{"name":"web","port":80,"count":1,"cpu":100,"memory_mb":32,"domains":["web.bs.localhost"],"basic_auth":[{"user":"ops","password":"correct horse"}]}]}' >/dev/null
until_ok 600 "database" db_up
psql "create table orders(id int, item text); insert into orders values (1,'boat'),(2,'oar')" >/dev/null
nomad job periodic force -namespace flotila-system flotila-backup-shop--prod--main >/dev/null
until_ok 300 "database backup" db_snap
nomad job periodic force -namespace flotila-ops flotila-snapshot >/dev/null
until_ok 300 "Nomad snapshot" two_snaps
restic_snaps | jq -r '.[] | "  backup: \(.tags | join(",")) \(.time)"'
# The snapshot in the repository is encrypted; the key leaves the node
# before the disaster (as the summary asks).
snap_head() { docker run --rm --network $NET -e RESTIC_REPOSITORY -e RESTIC_PASSWORD restic/restic:0.17.3 dump --host flotila --tag nomad-snapshot latest /alloc/data/nomad.snap | head -c 21; }
enc_head=$(snap_head || true)
recipient=$(nomad job inspect -namespace flotila-ops -t '{{ index .Meta "flotila.recipient" }}' flotila-snapshot)
mkdir -p .state
keyfile=$(docker exec bs1 sh -c 'ls /etc/flotila/snapshot-key-*.txt' | head -1)
docker exec bs1 cat "$keyfile" >.state/dr-snapshot-key.txt
chmod 600 .state/dr-snapshot-key.txt

echo "==> disaster: every node destroyed"
docker rm -f -v bs1 >/dev/null
start=$(date +%s)

echo "==> new cluster from the backups (bootstrap.sh --restore latest)"
RESTORE=latest NODES=$NODES BS1_ARGS="--snapshot-key /root/flotila/test/bootstrap/.state/dr-snapshot-key.txt" ./up.sh |
  grep -E '==>|Restored|bootstrap:|warning' || true
until_ok 600 "flotila API" api_up
id=$(api GET /api/addons/shop--prod--main/backups | jq -r '.[0].id')
api PUT /api/addons/shop--prod--main "$(api GET /api/addons/shop--prod--main | jq -c '.addon | {kind, version, backup}')" >/dev/null
until_ok 600 "database" db_up
start_restore() { api POST /api/addons/shop--prod--main/restore "{\"snapshot\":\"$id\"}" | grep -q restore_id; }
until_ok 300 "restore accepted (database healthy)" start_restore
restored() { [ "$(api GET /api/addons/shop--prod--main/restore | jq -r .status)" = succeeded ]; }
until_ok 600 "database restore" restored
echo "==> recovered in $(($(date +%s) - start)) s"

fail=0
check() { if [ "$2" = "$3" ]; then echo "  ok    $1: $2"; else echo "  FAIL  $1: $2 (want $3)"; fail=1; fi; }
envof() { docker exec bs1 sh -c 'pid=$(pgrep -f "^/whoami" | head -1); tr "\0" "\n" < /proc/$pid/environ' | grep -c "^$1=" || true; }
has_dburl() { [ "$(envof DATABASE_URL)" = 1 ]; }
until_ok 300 "app restarted with its database link" has_dburl || true
check "snapshot encrypted" "$enc_head" "age-encryption.org/v1"
check "recipient kept" "$(nomad job inspect -namespace flotila-ops -t '{{ index .Meta "flotila.recipient" }}' flotila-snapshot)" "$recipient"
check "no new snapshot key" "$(docker exec bs1 sh -c 'ls /etc/flotila/snapshot-key-*.txt 2>/dev/null | wc -l')" 0
check "apps" "$(api GET /api/apps | jq -r '[.[].id] | join(",")')" shop--prod--web
check "orders" "$(psql "select string_agg(item, ',' order by id) from orders" | tr -d '\r')" "boat,oar"
check "app secret" "$(envof SECRET_KEY)" 1
check "app DATABASE_URL" "$(envof DATABASE_URL)" 1
check "edge without password" "$(web)" 401
check "edge with password" "$(web -u 'ops:correct horse')" 200
check "nodes ready" "$(nomad node status -json | jq '[.[] | select(.Status == "ready")] | length')" "$NODES"
# Platform components with a sticky disk come back too (their allocations
# waited for the lost node before bootstrap.sh stopped them).
running() { # job [namespace]
  nomad job allocs -namespace "${2:-flotila-system}" -json "$1" | jq -e '[.[] | select(.ClientStatus == "running")] | length > 0'
}
for j in flotila-logs flotila-autoscaler; do
  until_ok 300 "$j" running "$j" && check "$j running" yes yes || check "$j running" no yes
done
until_ok 300 "flotila-registry" running flotila-registry default && check "flotila-registry running" yes yes || check "flotila-registry running" no yes
nomad job periodic force -namespace flotila-ops flotila-snapshot >/dev/null
three_snaps() { [ "$(restic_snaps | jq '[.[] | select(.tags | index("nomad-snapshot"))] | length')" -ge 2 ]; }
until_ok 300 "new snapshot" three_snaps && check "backups after recovery" yes yes || check "backups after recovery" no yes
exit $fail
