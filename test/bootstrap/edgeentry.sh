#!/usr/bin/env bash
# Edge entry against a fake Hetzner API (fakehcloud/ in edge mode): run
# after up.sh with at least three nodes (NODES=3: freezing one of two
# servers would take quorum). Gives every node a "public" address
# (--public-ip = its 10.88.0.x) and the floating IP (--floating-ip), points
# flotila at the fake, then:
#   - a load balancer with proxy protocol: targets = the edge nodes; the
#     edge accepts PROXY headers from the load balancer's private address
#     (10.88.0.7, a curl container stands in for it); a frozen node leaves
#     the targets and comes back;
#   - proxy protocol off: the edge forgets the address after the load
#     balancer stopped sending;
#   - a floating IP: assigned to a node, moves when that node freezes.
#   test/bootstrap/edgeentry.sh
# wait_for evaluates its expression later, so it is single-quoted.
# shellcheck disable=SC2016
set -euo pipefail
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
NODES=$(docker ps --format '{{.Names}}' | grep -cE '^bs[0-9]+$')
[ "$NODES" -ge 3 ] || { echo "needs at least 3 bs nodes (NODES=3 up.sh)" >&2; exit 1; }
FIP=198.51.100.77 LBIP=10.88.0.7
arch=$(docker version -f '{{.Server.Arch}}')
(cd fakehcloud && CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$ROOT/test/bootstrap/.state/fakehcloud" .)
servers=$(for ((i = 1; i <= NODES; i++)); do printf '%d=bs%d=10.88.0.%d ' "$i" "$i" $((10 + i)); done)
docker rm -f flotila-bs-hz >/dev/null 2>&1 || true
docker run -d --name flotila-bs-hz --network flotila-bs --ip 10.88.0.5 -e EDGE_SERVERS="$servers" -e EDGE_LB_PRIVATE_IP=$LBIP \
  -v "$ROOT/test/bootstrap/.state/fakehcloud:/fakehcloud:ro" --entrypoint /fakehcloud alpine:3 >/dev/null
echo "==> fake Hetzner API on http://10.88.0.5:8080/v1 (logs: docker logs -f flotila-bs-hz)"
VIA=bs1 # the node the script talks through (not a paused one)
state() { docker exec "$VIA" curl -fsS http://10.88.0.5:8080/state; }
targets() { state | jq -c '[.load_balancers[0].targets[]?.server.id] | sort'; }
fipserver() { state | jq -c '.floating_ips[0].server'; }

for ((i = 1; i <= NODES; i++)); do
  echo "==> bs$i: bootstrap.sh --public-ip 10.88.0.$((10 + i)) --floating-ip $FIP"
  docker exec "bs$i" sh /root/flotila/deploy/bootstrap.sh --public-ip "10.88.0.$((10 + i))" --floating-ip $FIP >/dev/null
  docker exec "bs$i" ip -o -4 addr show | grep -q " $FIP/32 " || { echo "FAIL: bs$i has no $FIP" >&2; exit 1; }
done
echo "    every node has $FIP on its public interface"

nomad_on() {
  docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_CLI_SHOW_HINTS=0 NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"
}
nomad_on job inspect -json flotila |
  jq '{Job: (.Job // . | .TaskGroups[0].Tasks[0].Env.FLOTILA_HETZNER_ENDPOINT = "http://10.88.0.5:8080/v1")}' |
  nomad_on operator api -X POST /v1/jobs >/dev/null
echo "==> flotila on bs1 uses the fake (job updated); waiting for the new version"
api() { # METHOD PATH [BODY]: the flotila API through the first instance from Consul that answers
  docker exec "$VIA" sh -c 'for a in $(curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[].Service | \"\(.Address):\(.Port)\""); do
      curl -sS -m 10 -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" "http://$a$2" ${3:+-d "$3"} && exit
    done; exit 1' sh "$@"
}
for _ in $(seq 60); do
  v=$(nomad_on job inspect -json flotila | jq -r '(.Job // .).Version')
  nomad_on job deployments -json -latest flotila 2>/dev/null | jq -e --argjson v "$v" '.JobVersion == $v and .Status == "successful"' >/dev/null && break
  sleep 5
done
# A request with a PROXY header from the "load balancer" (its private
# address): 200 once the edge accepts them, 400 before.
pp_status() {
  docker run --rm --network flotila-bs --ip $LBIP curlimages/curl:8.11.1 -s -o /dev/null -w '%{http_code}' \
    --haproxy-protocol --haproxy-clientip 203.0.113.7 http://10.88.0.11/healthz || true
}
echo "    PROXY header before: $(pp_status)"
wait_for() { # DESCRIPTION SECONDS EXPRESSION: until the expression succeeds
  local what=$1 max=$2
  for ((t = 0; t < max; t += 5)); do
    if eval "$3"; then
      echo "    $what after ${t}s"
      return
    fi
    sleep 5
  done
  echo "FAIL: $what" >&2
  api GET /api/edge/entry | jq .status >&2
  state | jq -c . >&2
  exit 1
}
all=$(seq "$NODES" | jq -sc .)

api PUT /api/clouds/hz '{"token":"hz-test"}' | jq -c '{name,provider,token_set}'
echo "==> PUT /api/edge/entry: a new load balancer in network 1, proxy protocol"
api PUT /api/edge/entry '{"kind":"load_balancer","cloud":"hz","proxy_protocol":true,"create":{"location":"fsn1","network":"1"}}' |
  jq -c '{kind,load_balancer,proxy_protocol}'
wait_for "targets $all" 120 '[ "$(targets)" = "$all" ]'
wait_for "the load balancer sends PROXY headers" 120 'state | jq -e "[.load_balancers[0].services[].proxyprotocol] == [true, true]" >/dev/null'
wait_for "the edge accepts them" 120 '[ "$(pp_status)" = 200 ]'
api GET /api/edge/entry | jq -c '{address: .status.address, proxy_protocol_from: .status.proxy_protocol_from}'

last=bs$NODES
echo "==> docker pause $last"
docker pause "$last" >/dev/null
trap 'docker unpause "$last" >/dev/null 2>&1 || true' EXIT
without=$(seq $((NODES - 1)) | jq -sc .)
start=$(date +%s)
wait_for "targets $without" 150 '[ "$(targets)" = "$without" ]'
echo "    removed $(($(date +%s) - start)) s after the pause"
docker unpause "$last" >/dev/null
trap - EXIT
wait_for "targets $all again" 150 '[ "$(targets)" = "$all" ]'

echo "==> proxy protocol off"
lb=$(api GET /api/edge/entry | jq -r .load_balancer)
api PUT /api/edge/entry "{\"kind\":\"load_balancer\",\"cloud\":\"hz\",\"load_balancer\":\"$lb\"}" | jq -c '{kind,proxy_protocol}'
wait_for "the load balancer stopped" 90 'state | jq -e "[.load_balancers[0].services[].proxyprotocol] == [false, false]" >/dev/null'
wait_for "the edge forgot it" 120 '[ "$(pp_status)" = 400 ]'

echo "==> a floating IP instead"
api PUT /api/edge/entry '{"kind":"floating_ip","cloud":"hz","floating_ip":"7"}' | jq -c '{kind,floating_ip}'
wait_for "assigned" 90 '[ "$(fipserver)" != 0 ]'
holder=$(fipserver)
echo "    on server $holder (bs$holder); docker pause bs$holder"
VIA=bs$((holder % NODES + 1))
docker pause "bs$holder" >/dev/null
trap 'docker unpause "bs$holder" >/dev/null 2>&1 || true' EXIT
start=$(date +%s)
wait_for "moved" 150 '[ "$(fipserver)" != "$holder" ]'
echo "    to server $(fipserver), $(($(date +%s) - start)) s after the pause"
docker unpause "bs$holder" >/dev/null
trap - EXIT
VIA=bs1
api GET /api/edge/entry | jq -c '.status.nodes[] | {name, healthy, reason, target}'

echo "==> DELETE /api/edge/entry: the floating IP stays"
api DELETE /api/edge/entry
api DELETE /api/clouds/hz
echo "    on server $(fipserver)"
echo "==> edge entry ok"
