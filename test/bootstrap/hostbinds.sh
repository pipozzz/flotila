#!/usr/bin/env bash
# No bind mounts of host paths on the nodes (#589), on one node with
# backups: the Docker plugin refuses them, flotila's jobs use host volumes
# instead (an app's volume backed up and restored through its alias, the
# volume usage run, the log collector with the socket from flotila-docker),
# the health check, and --host-binds / --no-host-binds on a re-run.
#   test/bootstrap/hostbinds.sh               (builds the node with up.sh, NODES=1)
#   SKIP_UP=1 test/bootstrap/hostbinds.sh     the checks again on the running node
set -euo pipefail
cd "$(dirname "$0")"
NET=flotila-bs
export RESTIC_REPOSITORY=rest:http://10.88.0.7:8000/binds RESTIC_PASSWORD=binds-password
fail=0
jq() { docker exec -i bs1 jq "$@"; }
check() { # name got want
  if [ "$2" = "$3" ]; then echo "  ok    $1: $2"; else echo "  FAIL  $1: $2 (want $3)"; fail=1; fi
}
until_ok() { # seconds description cmd...
  local t=$1 d=$2; shift 2
  for _ in $(seq $((t / 5))); do "$@" >/dev/null 2>&1 && return 0; sleep 5; done
  echo "timeout: $d" >&2; return 1
}

if [ -z "${SKIP_UP:-}" ]; then
  docker network inspect $NET >/dev/null 2>&1 || docker network create --subnet 10.88.0.0/24 $NET >/dev/null
  docker rm -f flotila-bs-restic >/dev/null 2>&1 || true
  docker run -d --name flotila-bs-restic --network $NET --ip 10.88.0.7 -e DISABLE_AUTHENTICATION=1 restic/rest-server:0.13.0 >/dev/null
  echo "==> node (up.sh, NODES=1)"
  log=$(mktemp)
  NODES=1 BS1_ARGS='--admin-allow private' ./up.sh >"$log" 2>&1 || { cat "$log"; rm -f "$log"; exit 1; }
  grep -E '^(==>|warning)' "$log" || true
  rm -f "$log"
fi

nomad() { docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"; }
api() { # METHOD PATH [json]
  docker exec -i bs1 sh -c 'curl -sk -m 120 -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" -H "Content-Type: application/json" --resolve admin.bs.localhost:443:127.0.0.1 "https://admin.bs.localhost$2" ${3:+--data-binary "$3"}' sh "$@"
}
api_up() { api GET /api/system | grep -q '"version"'; }
until_ok 300 "flotila API" api_up || true
node() { nomad node status -json "$(nomad node status -json | jq -r '.[0].ID')"; }

echo "==> the node"
# Nomad sets the attribute only when they are on.
check "Docker bind mounts" "$(node | jq -r '.Drivers.docker.Attributes["driver.docker.volumes.enabled"] // "false"')" false
check "flotila-alias plugin" "$(node | jq -r '.Attributes["plugins.host_volume.flotila-alias.version"] // "none"')" 1.0.0
check "host volume flotila-docker" "$(node | jq -r '.HostVolumes["flotila-docker"].Path // "none"')" /run/flotila-docker
check "meta flotila_docker_volume" "$(node | jq -r '.Meta.flotila_docker_volume // "unset"')" true
check "socket linked" "$(docker exec bs1 sh -c 'test -S /run/flotila-docker/docker.sock && echo yes || echo no')" yes

echo "==> a job binding / is refused"
docker exec -i bs1 sh -c 'cat >/tmp/bind.json' <<'EOF'
{"Job":{"ID":"bind-test","Type":"batch","Datacenters":["*"],"TaskGroups":[{"Name":"g","RestartPolicy":{"Attempts":0,"Mode":"fail"},"ReschedulePolicy":{"Attempts":0,"Unlimited":false},
"Tasks":[{"Name":"t","Driver":"docker","Config":{"image":"busybox:1.37","command":"ls","args":["/host"],"volumes":["/:/host:ro"]},"Resources":{"CPU":50,"MemoryMB":32}}]}]}}
EOF
nomad job run -detach -json /tmp/bind.json >/dev/null 2>&1 || nomad job run -detach /tmp/bind.json >/dev/null 2>&1 || true
bindfail() { nomad job status -json bind-test | jq -e '.[0].Allocations // [] | map(select(.ClientStatus == "failed")) | length > 0'; }
until_ok 120 "bind job fails" bindfail && check "bind of / refused" yes yes || check "bind of / refused" no yes
nomad alloc status "$(nomad job status -json bind-test | jq -r '.[0].Allocations[0].ID')" 2>/dev/null | grep -i -m1 'volume' || true
nomad job stop -purge bind-test >/dev/null 2>&1 || true

echo "==> log collector through flotila-docker"
if nomad job status -namespace flotila-system flotila-log-collector >/dev/null 2>&1; then
  lc() { nomad job status -namespace flotila-system -json flotila-log-collector | jq -r '.[0].Allocations // [] | map(select(.ClientStatus == "running")) | .[0].TaskGroup // empty' | grep -q .; }
  until_ok 300 "log collector running" lc || true
  check "collector group" "$(nomad job status -namespace flotila-system -json flotila-log-collector | jq -r '.[0].Allocations // [] | map(select(.ClientStatus == "running")) | .[0].TaskGroup // "none"')" collector-docker-volume
else
  echo "  (no log collector: CENTRAL_LOGS=false)"
fi

echo "==> an app's volume backed up and restored through its alias"
id=binds--prod--files
api PUT /api/projects/binds '{"environments":["prod"]}' >/dev/null
app='{"image":"busybox:1.37","services":[{"name":"files","count":1,"cpu":50,"memory_mb":32,"command":["sh","-c","[ -f /data/f ] || echo v1 > /data/f; exec sleep 36000"],"volumes":[{"name":"data","path":"/data"}]}],"backup":{"kind":"volumes","schedule":"0 3 * * *","keep_daily":3}}'
api PUT /api/apps/$id "$app" | jq -c '{warnings, error}'
running() { api GET /api/apps/$id/status | jq -e '[.[] | select(.status == "running")] | length == 1'; }
until_ok 300 "app running" running || true
check "backup job claims the alias" "$(nomad job inspect -namespace flotila-system flotila-backup-$id | jq -r '.Job.TaskGroups[0].Volumes["vol-data"].Source // "none" | startswith("flotila-vol-")')" true
check "no bind in the backup job" "$(nomad job inspect -namespace flotila-system flotila-backup-$id | jq -r '.Job.TaskGroups[0].Tasks[0].Config.volumes // [] | length')" 0
api POST /api/apps/$id/backups >/dev/null
snaps() { api GET /api/apps/$id/backups | jq -e 'length > 0'; }
until_ok 300 "snapshot" snaps && check "snapshot made" yes yes || { check "snapshot made" no yes; nomad job status -namespace flotila-system flotila-backup-$id | tail -5; }
snap=$(api GET /api/apps/$id/backups | jq -r '.[0].id // empty')
paths=$(docker run --rm --network $NET -e RESTIC_REPOSITORY -e RESTIC_PASSWORD restic/restic:0.17.3 ls --json latest 2>/dev/null | grep -c '"path":"/data/files/data/f"' || true)
check "snapshot path unchanged" "$paths" 1
alloc() { nomad job status -json $id | jq -r '.[0].Allocations // [] | map(select(.ClientStatus == "running")) | .[0].ID'; }
nomad alloc exec -task app "$(alloc)" sh -c 'echo v2 > /data/f' || true
api POST /api/apps/$id/restore "{\"snapshot\":\"$snap\",\"service\":\"files\"}" | jq -c '{status, error}'
restored() { [ "$(api GET /api/apps/$id | jq -r '.app.restoring // "none"')" = none ]; }
until_ok 600 "restore ends" restored || true
check "restore status" "$(api GET /api/apps/$id/restore | jq -r '.status')" succeeded
until_ok 300 "app running again" running || true
check "file restored" "$(nomad alloc exec -task app "$(alloc)" cat /data/f 2>/dev/null | tr -d '\r')" v1

echo "==> volume usage through the node's alias"
api POST /api/volumes/measure >/dev/null
measured() { api GET /api/volumes | jq -e --arg id "$id" '.volumes[] | select(.owner == $id) | .bytes != null'; }
until_ok 300 "volume measured" measured && check "volume measured" yes yes || { check "volume measured" no yes; api GET /api/volumes | jq -c '.volumes[] | {name, error}'; }
check "node alias" "$(nomad volume status -namespace flotila-system -type host -json | jq -r '[.[] | select(.Name | startswith("flotila-volumes-"))] | length')" 1

echo "==> health check"
hc() { api GET '/api/health/checks?refresh=true' | jq -r '.checks[] | select(.id == "host_binds") | .status'; }
check "host_binds" "$(hc)" ok

echo "==> --host-binds, then --no-host-binds"
docker exec bs1 sh /root/flotila/deploy/bootstrap.sh --host-binds >/dev/null 2>&1 || echo "  re-run failed"
binds() { node | jq -r '.Drivers.docker.Attributes["driver.docker.volumes.enabled"] // "false"'; }
on() { [ "$(binds)" = true ]; }
until_ok 120 "binds on" on || true
check "--host-binds" "$(binds)" true
until_ok 120 "flotila API" api_up || true
check "host_binds with binds on" "$(hc)" warn
docker exec bs1 sh /root/flotila/deploy/bootstrap.sh --no-host-binds >/dev/null 2>&1 || echo "  re-run failed"
off() { [ "$(binds)" = false ]; }
until_ok 120 "binds off" off || true
check "--no-host-binds" "$(binds)" false

api DELETE "/api/apps/$id?purge=true&purge_data=true" >/dev/null || true
exit $fail
