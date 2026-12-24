#!/usr/bin/env bash
# Upgrading a running cluster from a release with Docker bind mounts (FROM,
# 0.31.0) to the checkout, which turns them off (#589, #639): two servers
# from FROM's bootstrap.sh with an app whose volume is backed up
# (backup.kind volumes), postgres with backups, central logs and CrowdSec;
# then the checkout's bootstrap.sh on bs1, then on bs2, as the upgrade guide
# says. Checks that the apps keep running, the log collector and CrowdSec
# agents move to their *-docker-volume groups node by node, the host_binds
# health check goes from warn to ok, the next volume backup claims the alias
# with the same restic paths (old snapshots still listed) and a snapshot
# taken before the upgrade restores.
#   LOGS_MAX_DISK_MB=1000 test/bootstrap/upgrade-binds.sh
set -euo pipefail
cd "$(dirname "$0")"
NET=flotila-bs
FROM=${FROM:-0.31.0}
REG=127.0.0.1:5000/pipozzz TAG=0.0.0-test
export RESTIC_REPOSITORY=rest:http://10.88.0.7:8000/binds-upgrade RESTIC_PASSWORD=upgrade-password
command -v jq >/dev/null || jq() { docker run --rm -i ghcr.io/jqlang/jq:1.7.1 "$@"; }
fail=0
check() { if [ "$2" = "$3" ]; then echo "  ok    $1: $2"; else echo "  FAIL  $1: $2 (want $3)"; fail=1; fi; }
until_ok() { # seconds description cmd...
  local t=$1 d=$2; shift 2
  for _ in $(seq $((t / 5))); do "$@" >/dev/null 2>&1 && return 0; sleep 5; done
  echo "timeout: $d" >&2; return 1
}
nomad() { docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_CLI_SHOW_HINTS=0 NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"; }
# The API at the control plane's Consul address (no edge, no admin_allow).
api() { # METHOD PATH [json]
  docker exec -i bs1 sh -c 'a=$(curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[0].Service | \"\(.Address):\(.Port)\"")
    curl -sS -m 120 -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" -H "X-Flotila-Break-Glass: upgrade test" -H "Content-Type: application/json" "http://$a$2" ${3:+--data-binary "$3"}' sh "$@"
}
api_up() { [[ $(api GET /api/system) == *'"version"'* ]]; }
version() { api GET /api/system | jq -r .version; }
versions() {
  docker exec bs1 sh -c 'for x in $(curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[] | .Service | \"\(.Address):\(.Port)\""); do
    curl -s -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" -H "X-Flotila-Break-Glass: upgrade test" "http://$x/api/system" | jq -r .version; done' | sort -u | tr '\n' ' '
}
all_new() { [ "$(versions)" = "v$TAG " ]; }
restic() { docker run --rm --network $NET -e RESTIC_REPOSITORY -e RESTIC_PASSWORD restic/restic:0.17.3 "$@"; }

app=ub--prod--files db=ub--prod--main
psql() { nomad alloc exec -job $db psql -U app -d main -tAc "$1"; }
db_up() { nomad alloc exec -job $db pg_isready; }
running() { api GET /api/apps/$app/status | jq -e '[.[] | select(.status == "running")] | length == 1'; }
alloc_of() { nomad job allocs -json "$1" | jq -r '[.[] | select(.ClientStatus == "running") | .ID] | sort | join(",")'; }
file() { nomad alloc exec -task app "$(alloc_of $app)" cat /data/f 2>/dev/null | tr -d '\r'; }
node_id() { nomad node status -json | jq -r --arg n "$1" '.[] | select(.Name == $n) | .ID'; }
binds() { nomad node status -json "$(node_id "$1")" | jq -r '.Drivers.docker.Attributes["driver.docker.volumes.enabled"] // "false"'; }
# The task group of a system job's running allocation on a node.
group_on() { # namespace job node
  local n; n=$(node_id "$3" 2>/dev/null) || true
  nomad job allocs -namespace "$1" -json "$2" 2>/dev/null | jq -r --arg n "$n" '[.[] | select(.ClientStatus == "running" and .NodeID == $n) | .TaskGroup] | sort | join(",")' 2>/dev/null || true
}
groups() { # label node collector-group agent-group: waits for both, then checks the last read
  local lc ag
  for _ in $(seq 120); do
    lc=$(group_on flotila-system flotila-log-collector "$2") ag=$(group_on flotila-system flotila-crowdsec-agent "$2")
    [ "$lc" = "$3" ] && [ "$ag" = "$4" ] && break
    sleep 5
  done
  check "$1: log collector on $2" "${lc:-none}" "$3"
  check "$1: CrowdSec agent on $2" "${ag:-none}" "$4"
}
host_binds() { api GET '/api/health/checks?refresh=true' | jq -r '.checks[] | select(.id == "host_binds") | .status'; }

docker network inspect $NET >/dev/null 2>&1 || docker network create --subnet 10.88.0.0/24 $NET >/dev/null
docker rm -f flotila-bs-restic >/dev/null 2>&1 || true
docker run -d --name flotila-bs-restic --network $NET --ip 10.88.0.7 -e DISABLE_AUTHENTICATION=1 restic/rest-server:0.13.0 >/dev/null

echo "==> v$FROM cluster (two servers)"
RELEASE=$FROM NODES=2 ./up.sh | grep -E '^==> bs|warning|FAIL' || true
until_ok 600 "flotila API" api_up
check "version" "$(version)" "v$FROM"
check "v$FROM: bind mounts on bs1" "$(binds bs1)" true
check "v$FROM: bind mounts on bs2" "$(binds bs2)" true

echo "==> an app with volume backups, postgres with backups, CrowdSec"
api PUT /api/projects/ub '{"environments":["prod"]}' >/dev/null
api PUT /api/dbs/$db '{"kind":"postgres","version":"17-alpine","backup":{"schedule":"0 3 * * *"}}' >/dev/null
api PUT /api/apps/$app '{"image":"busybox:1.37","services":[{"name":"files","count":1,"cpu":50,"memory_mb":32,"command":["sh","-c","[ -f /data/f ] || echo v1 > /data/f; exec sleep 36000"],"volumes":[{"name":"data","path":"/data"}]}],"backup":{"kind":"volumes","schedule":"0 3 * * *","keep_daily":3}}' | jq -c '{warnings, error}'
api PUT /api/crowdsec '{"enabled":true,"community":false}' | jq -c '{enabled}'
until_ok 600 "database" db_up
psql "create table orders(id int, item text); insert into orders values (1,'boat')" >/dev/null
until_ok 300 "app running" running
cs() { api GET /api/crowdsec | jq -e '.healthy == true and .agents == .edge_nodes and .agents == 2'; }
until_ok 300 "CrowdSec agents" cs || true
lcs() { [ "$(nomad job allocs -namespace flotila-system -json flotila-log-collector | jq '[.[] | select(.ClientStatus == "running")] | length')" -eq 2 ]; }
until_ok 300 "log collectors" lcs || true
groups "v$FROM" bs1 collector agent
groups "v$FROM" bs2 collector agent
check "v$FROM: app backup binds the volume" "$(nomad job inspect -namespace flotila-system flotila-backup-$app | jq -r '.Job.TaskGroups[0].Tasks[0].Config.volumes // [] | map(select(startswith("/"))) | length > 0')" true

api POST /api/apps/$app/backups >/dev/null
snaps() { api GET /api/apps/$app/backups | jq -e 'length > 0'; }
until_ok 300 "app snapshot" snaps && check "v$FROM: app snapshot" yes yes || check "v$FROM: app snapshot" no yes
snap_old=$(api GET /api/apps/$app/backups | jq -r 'if type == "array" then .[0].id // empty else empty end')
paths_old=$(restic ls --json "$snap_old" 2>/dev/null | grep -c '"path":"/data/files/data/f"' || true)
check "v$FROM: snapshot path" "$paths_old" 1
nomad job periodic force -namespace flotila-system flotila-backup-$db >/dev/null
dbsnaps() { [ "$(restic snapshots --json --tag $db | jq length)" -ge 1 ]; }
until_ok 300 "database snapshot" dbsnaps && check "v$FROM: database snapshot" yes yes || check "v$FROM: database snapshot" no yes
app_alloc=$(alloc_of $app) db_alloc=$(alloc_of $db)

src() { # node args...: the checkout
  local n=$1; shift
  docker exec ${LOGS_MAX_DISK_MB:+-e LOGS_MAX_DISK_MB=$LOGS_MAX_DISK_MB} "$n" sh /root/flotila/deploy/bootstrap.sh --src /root/flotila --image $REG/flotila:$TAG "$@" | grep -E '^(==>|warning|bootstrap:)' || true
}

echo "==> the checkout on bs1"
start=$(date +%s)
src bs1 --edge-image $REG/flotila-caddy:$TAG
echo "  bs1: $(($(date +%s) - start)) s"
until_ok 600 "every replica on v$TAG" all_new || true
check "bs1 upgraded: version" "$(version)" "v$TAG"
check "bs1 upgraded: bind mounts on bs1" "$(binds bs1)" false
check "bs1 upgraded: bind mounts on bs2" "$(binds bs2)" true
check "bs1 upgraded: host_binds" "$(host_binds)" warn
groups "bs1 upgraded" bs1 collector-docker-volume agent-docker-volume
groups "bs1 upgraded" bs2 collector agent

echo "==> the checkout on bs2"
start=$(date +%s)
src bs2
echo "  bs2: $(($(date +%s) - start)) s"
until_ok 600 "every replica on v$TAG" all_new || true
check "both upgraded: bind mounts on bs2" "$(binds bs2)" false
hb() { [ "$(host_binds)" = ok ]; }
until_ok 120 "host_binds ok" hb || true
check "both upgraded: host_binds" "$(host_binds)" ok
groups "both upgraded" bs1 collector-docker-volume agent-docker-volume
groups "both upgraded" bs2 collector-docker-volume agent-docker-volume
check "both upgraded: CrowdSec" "$(api GET /api/crowdsec | jq -c '{healthy, agents, edge_nodes}')" '{"healthy":true,"agents":2,"edge_nodes":2}'

echo "==> apps keep running"
until_ok 300 "app running" running || true
check "app: same allocation" "$(alloc_of $app)" "$app_alloc"
check "database: same allocation" "$(alloc_of $db)" "$db_alloc"
check "orders" "$(psql 'select item from orders' | tr -d '\r')" boat

echo "==> the next volume backup through the alias"
rr() { api GET /api/system/rerender | jq -e --arg v "v$TAG" '.last_run.version == $v'; }
until_ok 600 "platform jobs re-rendered" rr || true
alias() { nomad job inspect -namespace flotila-system flotila-backup-$app | jq -r '.Job.TaskGroups[0].Volumes["vol-data"].Source // "none" | startswith("flotila-vol-")'; }
until_ok 300 "backup job claims the alias" alias || true
check "app backup claims the alias" "$(alias)" true
check "no bind in the app backup" "$(nomad job inspect -namespace flotila-system flotila-backup-$app | jq -r '.Job.TaskGroups[0].Tasks[0].Config.volumes // [] | map(select(startswith("/"))) | length')" 0
api POST /api/apps/$app/backups >/dev/null
two() { api GET /api/apps/$app/backups | jq -e 'length >= 2'; }
until_ok 300 "second app snapshot" two && check "app snapshot after" yes yes || check "app snapshot after" no yes
snap_new=$(api GET /api/apps/$app/backups | jq -r 'if type == "array" then .[0].id // empty else empty end')
check "new snapshot path" "$(restic ls --json "$snap_new" 2>/dev/null | grep -c '"path":"/data/files/data/f"' || true)" 1
check "old snapshot still listed" "$(api GET /api/apps/$app/backups | jq --arg s "$snap_old" '[.[] | select(.id == $s)] | length')" 1
# Same paths and host: restic's parent detection (and forget's grouping) see one series.
check "same restic paths" "$(restic snapshots --json "$snap_old" "$snap_new" | jq -c '[.[].paths] | unique | length')" 1
n=$(restic snapshots --json --tag $db | jq -r 'map(.time) | max')
nomad job periodic force -namespace flotila-system flotila-backup-$db >/dev/null
more() { [ "$(restic snapshots --json --tag $db | jq -r 'map(.time) | max')" != "$n" ]; }
until_ok 300 "database backup after" more && check "database backup after" yes yes || check "database backup after" no yes

echo "==> restore of the snapshot taken before the upgrade"
nomad alloc exec -task app "$(alloc_of $app)" sh -c 'echo v2 > /data/f' || true
check "file changed" "$(file)" v2
api POST /api/apps/$app/restore "{\"snapshot\":\"$snap_old\",\"service\":\"files\"}" | jq -c '{status, error}'
restored() { [ "$(api GET /api/apps/$app | jq -r '.app.restoring // "none"')" = none ]; }
until_ok 600 "restore ends" restored || true
check "restore status" "$(api GET /api/apps/$app/restore | jq -r '.status')" succeeded
until_ok 300 "app running again" running || true
check "file restored" "$(file)" v1

echo "==> health"
api GET '/api/health/checks?refresh=true' | jq -r '.checks[] | select(.status != "ok") | "  \(.status)\t\(.id): \(.finding)"'
exit $fail
