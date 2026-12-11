#!/usr/bin/env bash
# Edge DNS against a fake Cloudflare API (fakecf/): run after up.sh with at
# least three nodes (NODES=3: freezing one of two servers would take quorum).
# Gives every node a "public" address (--public-ip = its 10.88.0.x), points
# flotila at the fake, sets up edge DNS for edge.bs.test, then freezes the
# last node (docker pause) and waits for the control plane's own loop to drop
# it from DNS, and lets it come back.
#   test/bootstrap/edgedns.sh
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
NODES=$(docker ps --format '{{.Names}}' | grep -cE '^bs[0-9]+$')
[ "$NODES" -ge 3 ] || { echo "needs at least 3 bs nodes (NODES=3 up.sh)" >&2; exit 1; }
last=bs$NODES lastip=10.88.0.$((10 + NODES))
arch=$(docker version -f '{{.Server.Arch}}')
(cd fakecf && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$ROOT/test/bootstrap/.state/fakecf" .)
docker rm -f flotila-bs-cf >/dev/null 2>&1 || true
docker run -d --name flotila-bs-cf --network flotila-bs --ip 10.88.0.6 \
  -v "$ROOT/test/bootstrap/.state/fakecf:/fakecf:ro" --entrypoint /fakecf alpine:3 >/dev/null
echo "==> fake Cloudflare API on http://10.88.0.6:8080/client/v4 (logs: docker logs -f flotila-bs-cf)"
records() { docker exec bs1 curl -fsS http://10.88.0.6:8080/records | jq -c '.["edge.bs.test"] // [] | sort'; }

for ((i = 1; i <= NODES; i++)); do
  echo "==> bs$i: bootstrap.sh --public-ip 10.88.0.$((10 + i))"
  docker exec "bs$i" sh /root/flotila/deploy/bootstrap.sh --public-ip "10.88.0.$((10 + i))" >/dev/null
done

nomad_on() {
  docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_CLI_SHOW_HINTS=0 NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"
}
nomad_on job inspect -json flotila |
  jq '{Job: (.Job // . | .TaskGroups[0].Tasks[0].Env.FLOTILA_CLOUDFLARE_ENDPOINT = "http://10.88.0.6:8080/client/v4")}' |
  nomad_on operator api -X POST /v1/jobs >/dev/null
echo "==> flotila on bs1 uses the fake (job updated); waiting for the new version"
api() { # METHOD PATH [BODY]: the flotila API through a healthy instance from Consul
  docker exec bs1 sh -c 'a=$(curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[0].Service | \"\(.Address):\(.Port)\"")
    curl -sS -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" "http://$a$2" ${3:+-d "$3"}' sh "$@"
}
for _ in $(seq 60); do
  v=$(nomad_on job inspect -json flotila | jq -r '(.Job // .).Version')
  nomad_on job deployments -json -latest flotila 2>/dev/null | jq -e --argjson v "$v" '.JobVersion == $v and .Status == "successful"' >/dev/null && break
  sleep 5
done

echo "==> PUT /api/edge/dns (a wrong token first: 422)"
api PUT /api/edge/dns '{"token":"wrong","names":["edge.bs.test"]}' | jq -c .
api PUT /api/edge/dns '{"token":"cf-test","names":["edge.bs.test"],"ttl":30}' | jq -c '{names,ttl,token_set}'
all=$(for ((i = 1; i <= NODES; i++)); do echo "10.88.0.$((10 + i))"; done | jq -Rsc 'split("\n")[:-1] | sort')
wait_records() { # WANT SECONDS
  for ((t = 0; t < $2; t += 5)); do
    [ "$(records)" = "$1" ] && { echo "    $(records) after ${t}s"; return; }
    sleep 5
  done
  echo "FAIL: records $(records), want $1" >&2
  api GET /api/edge/dns | jq .status >&2
  exit 1
}
echo "==> waiting for the loop to publish every node: $all"
wait_records "$all" 90

echo "==> docker pause $last (no answer on 443, Nomad heartbeat lost)"
docker pause "$last" >/dev/null
trap 'docker unpause "$last" >/dev/null 2>&1 || true' EXIT
without=$(echo "$all" | jq -c --arg ip "$lastip" 'map(select(. != $ip))')
start=$(date +%s)
wait_records "$without" 150
echo "    removed $(($(date +%s) - start)) s after the pause"
api GET /api/edge/dns | jq -c '.status.nodes[] | {name, healthy, reason, failures, in_dns}'

echo "==> docker unpause $last"
docker unpause "$last" >/dev/null
trap - EXIT
wait_records "$all" 150

echo "==> DELETE /api/edge/dns: the records stay"
api DELETE /api/edge/dns
[ "$(records)" = "$all" ] && echo "    $(records)"
echo "==> edge DNS ok"
