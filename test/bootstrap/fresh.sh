#!/usr/bin/env bash
# A fresh three-server cluster end to end, as a new user builds it: backups
# to a restic REST server and the admin UI limited to private addresses from
# the first run, the build registry out of the box, a static site uploaded
# and built in the cluster and run on every node (registry push and pulls),
# the edge on every node, the health checks, a token rotation, and what the
# cluster says about itself in its first minutes (events and alerts).
#   test/bootstrap/fresh.sh          (builds the cluster with up.sh, NODES=3)
#   LOGS_MAX_DISK_MB=1000 test/bootstrap/fresh.sh   on a host with little free disk
#   SOAK=3600 test/bootstrap/fresh.sh                watch the events for an hour
set -euo pipefail
cd "$(dirname "$0")"
NET=flotila-bs
export RESTIC_REPOSITORY=rest:http://10.88.0.7:8000/fresh RESTIC_PASSWORD=fresh-password
SOAK=${SOAK:-600}
fail=0
# jq from the first node: the host needs only Docker.
jq() { docker exec -i bs1 jq "$@"; }
check() { # name got want
  if [ "$2" = "$3" ]; then echo "  ok    $1: $2"; else echo "  FAIL  $1: $2 (want $3)"; fail=1; fi
}
until_ok() { # seconds description cmd...
  local t=$1 d=$2; shift 2
  for _ in $(seq $((t / 5))); do "$@" >/dev/null 2>&1 && return 0; sleep 5; done
  echo "timeout: $d" >&2; return 1
}

if [ -z "${SKIP_UP:-}" ]; then # SKIP_UP=1: the checks again on the running cluster
  docker network inspect $NET >/dev/null 2>&1 || docker network create --subnet 10.88.0.0/24 $NET >/dev/null
  docker rm -f flotila-bs-restic >/dev/null 2>&1 || true
  docker run -d --name flotila-bs-restic --network $NET --ip 10.88.0.7 -e DISABLE_AUTHENTICATION=1 restic/rest-server:0.13.0 >/dev/null
  echo "==> cluster (up.sh, NODES=3)"
  start=$(date +%s)
  NODES=3 BS1_ARGS='--admin-allow private' ./up.sh >/tmp/fresh-up.$$ 2>&1 || { cat /tmp/fresh-up.$$; rm -f /tmp/fresh-up.$$; exit 1; }
  summary=$(sed -n '/^flotila is installed/,/^==> bs2/p' /tmp/fresh-up.$$)
  grep -E '^(==>|warning)' /tmp/fresh-up.$$ || true
  rm -f /tmp/fresh-up.$$
  echo "  up.sh: $(($(date +%s) - start)) s"
  printf '%s\n' "$summary" | sed -n '/^Health/,/^Nomad management/p'
  has() { printf '%s\n' "$summary" | grep -qF -- "$1" && echo yes || echo no; }
  check "summary: health shown" "$(has 'ok, ')" yes
  check "summary: backups set" "$(has 'NO BACKUPS')" no
fi

nomad() { docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"; }
# The API from bs1 through the edge (a private address: --admin-allow lets it
# in), with the install token.
api() { # METHOD PATH [json]
  docker exec -i bs1 sh -c 'curl -sk -m 120 -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" -H "Content-Type: application/json" --resolve admin.bs.localhost:443:127.0.0.1 "https://admin.bs.localhost$2" ${3:+--data-binary "$3"}' sh "$@"
}
api_up() { api GET /api/system | grep -q '"version"'; }
until_ok 300 "flotila API" api_up || true

echo "==> nodes"
check "Nomad servers" "$(nomad server members -json 2>/dev/null | jq '[.[] | select(.Status == "alive")] | length')" 3
check "nodes ready" "$(nomad node status -json | jq '[.[] | select(.Status == "ready")] | length')" 3
for n in bs1 bs2 bs3; do
  check "$n: insecure registries" "$(docker exec $n jq -c '."insecure-registries"' /etc/docker/daemon.json)" '["10.88.0.11:5000","127.0.0.0/8"]'
done

echo "==> build registry"
reg_up() { nomad job status -json flotila-registry | jq -e '.[0].Allocations // [] | map(select(.ClientStatus == "running")) | length > 0' ; }
reg_up2() { docker exec bs2 curl -s -m 5 -o /dev/null -w '%{http_code}' http://10.88.0.11:5000/v2/ | grep -q 401; }
until_ok 600 "registry job" reg_up && check "registry running" yes yes || check "registry running" no yes
until_ok 120 "registry from bs2" reg_up2 && check "registry answers bs2 (401 without login)" yes yes || check "registry answers bs2 (401 without login)" no yes
feat() { api GET /api/system | jq -r '.features.builds'; }
builds_ok() { [ "$(feat)" = true ]; }
until_ok 300 "builds feature" builds_ok || true
check "system: builds available" "$(feat)" true

echo "==> a static site uploaded, built and run on every node"
api PUT /api/projects/fresh '{"environments":["prod"]}' >/dev/null
# shellcheck disable=SC2016
site='{"source":{"upload":true,"static":{}},"services":[{"name":"web","port":8080,"count":3,"cpu":50,"memory_mb":32,"domains":["site.bs.localhost"],"placement":{"spread":"node"}}]}'
api PUT /api/apps/fresh--prod--site "$site" | jq -c '{waiting, warnings}'
tmp=$(mktemp -d)
printf '<h1>fresh %s</h1>\n' "$(date +%s)" >"$tmp/index.html"
tar -czf "$tmp/site.tgz" -C "$tmp" index.html
build=$(docker exec -i bs1 sh -c 'curl -sk -m 120 -X POST -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" -H "Content-Type: application/gzip" --resolve admin.bs.localhost:443:127.0.0.1 --data-binary @- https://admin.bs.localhost/api/apps/fresh--prod--site/source' <"$tmp/site.tgz")
rm -rf "$tmp"
echo "  upload: $build"
running() { api GET /api/apps/fresh--prod--site/status | jq -e '[.[] | select(.status == "running" and .healthy == true)] | length == 3'; }
until_ok 900 "site on three instances" running || { api GET /api/apps/fresh--prod--site/builds | jq -c '.[0] | {status, error}'; api GET /api/apps/fresh--prod--site/explain | jq -c '{kind, hint}'; }
check "instances healthy" "$(api GET /api/apps/fresh--prod--site/status | jq '[.[] | select(.healthy == true)] | length')" 3
check "nodes running it" "$(api GET /api/apps/fresh--prod--site/status | jq '[.[] | select(.healthy == true) | .node] | unique | length')" 3

echo "==> edge on every node"
for ip in 10.88.0.11 10.88.0.12 10.88.0.13; do
  page() { docker exec bs1 curl -sk --resolve "site.bs.localhost:443:$1" https://site.bs.localhost/; }
  ok() { page "$ip" | grep -q '<h1>fresh'; }
  until_ok 300 "site via $ip" ok && check "site via $ip" yes yes || check "site via $ip" no yes
done

echo "==> admin UI only from private addresses"
check "admin_allow" "$(api GET /api/hardening | jq -c '.admin_allow')" '["private"]'

echo "==> backups"
snap() { nomad job periodic force -namespace flotila-ops flotila-snapshot >/dev/null; }
snap || true
snaps() { docker run --rm --network $NET -e RESTIC_REPOSITORY -e RESTIC_PASSWORD restic/restic:0.17.3 snapshots --json | jq -e 'length >= 1'; }
until_ok 300 "Nomad snapshot in the repository" snaps && check "Raft snapshot backed up" yes yes || check "Raft snapshot backed up" no yes
# No management token in the cluster: the job saves with its identity (#578).
check "snapshot job in flotila-ops" "$(api GET /api/components/snapshots | jq -r '.namespace + " " + .installer')" "flotila-ops bootstrap.sh"
check "no stored snapshot token" "$(nomad var get -namespace flotila-system nomad/jobs/flotila-snapshot >/dev/null 2>&1 || nomad var get -namespace flotila-ops nomad/jobs/flotila-snapshot >/dev/null 2>&1 && echo yes || echo no)" no
check "backup repository in the API" "$(api GET /api/backups/repository | jq -r '.repository // .address // empty' | grep -c 10.88.0.7)" 1

echo "==> health checks"
api GET '/api/health/checks?refresh=true' | jq -r '.checks[] | select(.status != "ok") | "  \(.status)\t\(.id): \(.finding)"'

echo "==> --rotate-token"
old=$(docker exec bs1 cat /etc/flotila/flotila-token)
RC=0; docker exec bs1 sh /root/flotila/deploy/bootstrap.sh --rotate-token >/dev/null 2>&1 || RC=$?
check "rotate exit code" $RC 0
check "token changed" "$([ "$(docker exec bs1 cat /etc/flotila/flotila-token)" != "$old" ] && echo yes || echo no)" yes
until_ok 300 "API with the new token" api_up && check "API with the new token" yes yes || check "API with the new token" no yes
oldtok() { docker exec bs1 curl -sk -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $old" --resolve admin.bs.localhost:443:127.0.0.1 https://admin.bs.localhost/api/system; }
check "old token refused" "$(oldtok)" 401

echo "==> the first minutes: events and alerts (${SOAK} s)"
sleep "$SOAK"
api GET '/api/events?limit=200' | jq -r '.events[] | "  \(.time[11:19]) \(.type)\t\(.name // "") \(.detail // "" | .[0:100])"' | grep -v '\taudit\b' | tail -60 || true
echo "  alerts firing:"
api GET /api/alerts | jq -r '.firing[]? | "  \(.kind) \(.key): \(.detail // "")"' || true

exit $fail
