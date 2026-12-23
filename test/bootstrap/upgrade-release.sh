#!/usr/bin/env bash
# Upgrading a cluster through releases, as an operator does
# (docs/guide/upgrading.md): two servers built with an older release's
# bootstrap.sh (FROM, from flotila.dev and GHCR), an app with a domain, a
# postgres database and a redis with backups, then bootstrap.sh of the next
# release (VIA) on the first node with --version and on the other without
# options, then the checkout (main) the same way. While it runs, a probe
# requests the app through the edge every half second and counts failures.
#   test/bootstrap/upgrade-release.sh                 (FROM=0.23.0 VIA=0.24.1)
#   LOGS_MAX_DISK_MB=1000 test/bootstrap/upgrade-release.sh
set -euo pipefail
cd "$(dirname "$0")"
NET=flotila-bs
FROM=${FROM:-0.26.0} VIA=${VIA:-0.27.0}
REG=127.0.0.1:5000/pipozzz TAG=0.0.0-test
export RESTIC_REPOSITORY=rest:http://10.88.0.7:8000/upgrade RESTIC_PASSWORD=upgrade-password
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
api_up() { api GET /api/system | grep -q '"version"'; }
version() { api GET /api/system | jq -r .version; }
psql() { nomad alloc exec -job up--prod--main psql -U app -d main -tAc "$1"; }
db_up() { nomad alloc exec -job up--prod--main pg_isready; }
snaps() { docker run --rm --network $NET -e RESTIC_REPOSITORY -e RESTIC_PASSWORD restic/restic:0.17.3 snapshots --json --tag "$1" | jq length; }
# The newest snapshot's time (retention keeps one a day, so counts do not grow).
newest() { docker run --rm --network $NET -e RESTIC_REPOSITORY -e RESTIC_PASSWORD restic/restic:0.17.3 snapshots --json --tag "$1" | jq -r 'map(.time) | max // ""'; }
healthy() { api GET /api/apps/up--prod--web/status | jq -e '[.[] | select(.healthy == true)] | length == 2'; }

docker network inspect $NET >/dev/null 2>&1 || docker network create --subnet 10.88.0.0/24 $NET >/dev/null
docker rm -f flotila-bs-restic >/dev/null 2>&1 || true
docker run -d --name flotila-bs-restic --network $NET --ip 10.88.0.7 -e DISABLE_AUTHENTICATION=1 restic/rest-server:0.13.0 >/dev/null

echo "==> v$FROM cluster (two servers)"
RELEASE=$FROM NODES=2 ./up.sh | grep -E '^==> bs|warning|FAIL' || true
until_ok 600 "flotila API" api_up
check "version" "$(version)" "v$FROM"

echo "==> apps and databases"
api PUT /api/projects/up '{"environments":["prod"]}' >/dev/null
api PUT /api/dbs/up--prod--main '{"kind":"postgres","version":"17-alpine","backup":{"schedule":"0 3 * * *"}}' >/dev/null
api PUT /api/dbs/up--prod--cache '{"kind":"redis","version":"7-alpine"}' >/dev/null
api PUT /api/apps/up--prod--web '{"image":"traefik/whoami:v1.10","env":{"SECRET_KEY":"kept"},"databases":[{"db":"up--prod--main","env":"DATABASE_URL"},{"db":"up--prod--cache","env":"REDIS_URL"}],"services":[{"name":"web","port":80,"count":2,"cpu":100,"memory_mb":32,"domains":["web.bs.localhost"]}]}' >/dev/null
until_ok 600 "database" db_up
psql "create table orders(id int, item text); insert into orders values (1,'boat')" >/dev/null
until_ok 600 "web healthy" healthy
nomad job periodic force -namespace flotila-system flotila-backup-up--prod--main >/dev/null
backed() { [ "$(snaps up--prod--main)" -ge 1 ]; }
until_ok 300 "first backup" backed && check "backup before" yes yes || check "backup before" no yes
# Two running allocations before recording them: the status can count an
# instance healthy a moment before Nomad lists its allocation as running.
running_allocs() { nomad job allocs -json up--prod--web | jq -r '[.[] | select(.ClientStatus == "running") | .ID] | sort | join(",")'; }
two_running() { [ "$(running_allocs | tr ',' '\n' | grep -c .)" -eq 2 ]; }
until_ok 300 "two running web allocations" two_running
allocs_before=$(running_allocs)

# The probe: the app through bs1's edge every 0.5 s, one status per line.
docker exec -d bs1 sh -c 'while :; do curl -sk -m 2 -o /dev/null -w "%{http_code}\n" --resolve web.bs.localhost:443:127.0.0.1 https://web.bs.localhost/ >>/root/probe.log; sleep 0.5; done'
probe() { docker exec bs1 sh -c 'sort /root/probe.log | uniq -c | tr "\n" " "'; }

upgrade() { # label first-node-args...
  local label=$1; shift
  echo "==> upgrade to $label"
  local start; start=$(date +%s)
  probes_before=$(failed_probes)
  "$@"
  echo "  bs1: $(($(date +%s) - start)) s"
  start=$(date +%s)
  "${second[@]}"
  echo "  bs2: $(($(date +%s) - start)) s"
  until_ok 600 "flotila API after the upgrade" api_up || true
}
# Every replica answers the new version (the API may still reach an old one).
versions() {
  docker exec bs1 sh -c 'for x in $(curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[] | .Service | \"\(.Address):\(.Port)\""); do
    curl -s -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" -H "X-Flotila-Break-Glass: upgrade test" "http://$x/api/system" | jq -r .version; done' | sort -u | tr '\n' ' '
}
all_new() { [ "$(versions)" = "$1 " ]; }
failed_probes() { docker exec bs1 sh -c 'grep -vc "^200$" /root/probe.log' || true; }
after() { # label version
  until_ok 600 "every replica on $2" all_new "$2" || true
  check "$1: version" "$(version)" "$2"
  echo "  requests not 200 during this upgrade: $(($(failed_probes) - probes_before)) (0.5 s apart)"
  check "$1: read-only" "$(api GET /api/system | jq -r '.read_only // false')" false
  until_ok 300 "web healthy" healthy && check "$1: web healthy" yes yes || check "$1: web healthy" no yes
  check "$1: same web allocations" "$(running_allocs)" "$allocs_before"
  check "$1: orders" "$(psql 'select item from orders' | tr -d '\r')" boat
  # The backup job may just have been re-registered for the new version.
  want=$2
  rr() { api GET /api/system/rerender | jq -e --arg v "$want" '.last_run.version == $v'; }
  until_ok 600 "platform jobs re-rendered for $want" rr || true
  local n; n=$(newest up--prod--main)
  nomad job periodic force -namespace flotila-system flotila-backup-up--prod--main >/dev/null
  more() { local t; t=$(newest up--prod--main); [ -n "$t" ] && [ "$t" != "$n" ]; }
  until_ok 300 "backup after" more && check "$1: backup runs" yes yes || check "$1: backup runs" no yes
  echo "  probe so far: $(probe)"
}

rel() { # node args...: a release's bootstrap.sh
  local n=$1; shift
  docker exec "$n" sh -c "curl -fsSL https://flotila.dev/v$VIA/bootstrap.sh -o /root/bs-via.sh"
  docker exec ${LOGS_MAX_DISK_MB:+-e LOGS_MAX_DISK_MB=$LOGS_MAX_DISK_MB} "$n" sh /root/bs-via.sh "$@" | grep -E '^(==>|warning|bootstrap:)' || true
}
second=(rel bs2)
upgrade "v$VIA" rel bs1 --version "$VIA"
after "v$VIA" "v$VIA"
check "v$VIA: registry job" "$(nomad job status -json flotila-registry 2>/dev/null | jq -r '.[0].Allocations // [] | map(select(.ClientStatus == "running")) | length')" 1
# v0.24.1's bootstrap.sh gives a node that joined earlier no registry
# address (fixed after it: the checkout's re-run below must).
echo "  v$VIA: bs2 daemon.json: $(docker exec bs2 cat /etc/docker/daemon.json 2>/dev/null | tr -d ' \n' || echo none)"

src() { # node args...: the checkout
  local n=$1; shift
  docker exec ${LOGS_MAX_DISK_MB:+-e LOGS_MAX_DISK_MB=$LOGS_MAX_DISK_MB} "$n" sh /root/flotila/deploy/bootstrap.sh --src /root/flotila --image $REG/flotila:$TAG "$@" | grep -E '^(==>|warning|bootstrap:)' || true
}
second=(src bs2)
upgrade "the checkout" src bs1 --edge-image $REG/flotila-caddy:$TAG
after "checkout" "v$TAG"
check "platform jobs re-rendered" "$(api GET /api/system/rerender | jq -r '.last_run.version')" "v$TAG"
# The Raft snapshot job moved out of flotila-system with its token (#578).
check "checkout: snapshot job in flotila-ops" "$(nomad job inspect -namespace flotila-ops -t '{{.ID}}' flotila-snapshot 2>/dev/null)" flotila-snapshot
check "checkout: old snapshot job gone" "$(nomad job inspect -namespace flotila-system -t '{{.ID}}' flotila-snapshot 2>/dev/null)" ""
check "checkout: no snapshot token in flotila-system" "$(nomad var get -namespace flotila-system nomad/jobs/flotila-snapshot >/dev/null 2>&1 && echo yes || echo no)" no
check "checkout: snapshots component" "$(api GET /api/components/snapshots | jq -r '.namespace + " " + (.warning // "-")')" "flotila-ops -"
check "checkout: registry in daemon.json (bs2)" "$(docker exec bs2 jq -c '."insecure-registries"' /etc/docker/daemon.json 2>/dev/null)" '["10.88.0.11:5000","127.0.0.0/8"]'
echo "==> health"
api GET '/api/health/checks?refresh=true' | jq -r '.checks[] | select(.status != "ok") | "  \(.status)\t\(.id): \(.finding)"'

docker exec bs1 pkill -f probe.log || true
p=$(probe)
echo "==> probe: $p"
bad=$(failed_probes)
total=$(docker exec bs1 sh -c 'wc -l </root/probe.log')
echo "  $bad of $total requests not 200 (each upgrade restarts the edge on bs1 when its image changes:"
echo "  a few seconds without it on that node; with two edge nodes in DNS clients go to the other)"
check "requests failed (at most 15 s per upgrade)" "$([ "${bad:-0}" -le 60 ] && echo ok || echo "$bad")" ok
exit $fail
