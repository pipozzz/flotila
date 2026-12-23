#!/usr/bin/env bash
# The cluster page's API on a bs cluster: run after up.sh with NODES=3.
# - GET /api/cluster: nodes, Raft servers (operator read in the ACL policy)
# - a new machine (bs5) joins with the command flotila prints
# - an app lands on bs5 (the others paused), a drain moves it away
# - bs5 is shut down, then removed
#   test/bootstrap/cluster.sh
set -euo pipefail
command -v jq >/dev/null || jq() { docker run --rm -i ghcr.io/jqlang/jq:1.7.1 "$@"; }
cd "$(dirname "$0")"
ROOT=$(cd ../.. && pwd)
REG=127.0.0.1:5000/pipozzz TAG=0.0.0-test
nomad_on() {
  docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_CLI_SHOW_HINTS=0 NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"
}
api() { # METHOD PATH [BODY] → body; fails on HTTP errors unless the status is in $OK
  docker exec bs1 sh -c 'a=$(curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[0].Service | \"\(.Address):\(.Port)\"")
    curl -sS -w "\n%{http_code}" -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" "http://$a$2" ${3:+-d "$3"}' sh "$@" |
    awk -v ok="${OK:-}" 'NR > 1 { print prev } { prev = $0 } END { if ($0 >= 400 && index(ok, $0) == 0) { print "HTTP " $0 > "/dev/stderr"; exit 1 } }'
}
cluster() { api GET /api/cluster; }
node_id() { cluster | jq -r --arg n "$1" '.nodes[] | select(.name == $n) | .id'; }
wait_for() { # SECONDS DESCRIPTION COMMAND...
  local s=$1 d=$2; shift 2
  for ((t = 0; t < s; t += 3)); do "$@" >/dev/null 2>&1 && { echo "    $d after ${t}s"; return; }; sleep 3; done
  echo "FAIL: $d" >&2; exit 1
}

echo "==> GET /api/cluster"
cluster | jq -c '{nodes: [.nodes[] | "\(.name) \(.status) server=\(.server) edge=\(.edge) nomad=\(.nomad_version) consul=\(.consul_version)"],
  servers: [.servers[] | "\(.name) leader=\(.leader) healthy=\(.healthy)"], quorum, failure_tolerance, healthy, join_available}'
cluster | jq -e '(.nodes | length) == 3 and all(.nodes[]; .status == "ready" and .server) and .quorum == 2 and .failure_tolerance == 1 and .healthy and .join_available' >/dev/null

echo "==> join command → bs5 (the script from the mounted checkout, local images)"
docker exec bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; export NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) NOMAD_CLI_SHOW_HINTS=0
  nomad var get -out json flotila/cluster/join | jq "{Items: (.Items + {script: \"file:///root/flotila/deploy/bootstrap.sh\"})}" |
    nomad var put -force -in json flotila/cluster/join - >/dev/null'
cmd=$(api POST /api/cluster/join '{"pool":"default","edge":false}' | jq -r .command)
printf '%s\n' "$cmd" | sed -E "s/(token|pin) '[^']{12}[^']*'/\1 '…'/g"
docker rm -f -v bs5 >/dev/null 2>&1 || true
docker run -d --privileged --cgroupns=host --name bs5 --hostname bs5 --network flotila-bs --ip 10.88.0.15 \
  --tmpfs /run --tmpfs /run/lock -v /var/lib/docker -v /var/lib/containerd -v "$ROOT:/root/flotila:ro" flotila-bs-node >/dev/null
sleep 3
start=$(date +%s)
docker exec bs5 sh -c "${cmd/sudo sh/sh} --src /root/flotila --image $REG/flotila:$TAG --cpu-total-compute 4000" >/dev/null
echo "    bootstrap.sh on bs5: $(($(date +%s) - start)) s"
wait_for 120 "bs5 ready" bash -c "$(declare -f api cluster jq); cluster | jq -e '.nodes[] | select(.name == \"bs5\" and .status == \"ready\")'"
bs5=$(node_id bs5)

echo "==> pause bs1-3, deploy an app: it lands on bs5"
for n in bs1 bs2 bs3; do api PUT "/api/cluster/nodes/$(node_id $n)/eligibility" '{"eligible":false}' >/dev/null; done
OK=404 api DELETE /api/apps/clt--production--who >/dev/null || true
api PUT /api/projects/clt '{"environments":["production"]}' >/dev/null
api PUT /api/apps/clt--production--who '{"image":"traefik/whoami:v1.10","services":[{"name":"web","port":80,"count":1,"domains":["who.bs.localhost"]}]}' >/dev/null
on_node() { nomad_on job allocs -json clt--production--who | jq -r '[.[] | select(.ClientStatus == "running")] | map(.NodeName) | join(",")'; }
wait_for 180 "running on bs5" bash -c "$(declare -f nomad_on on_node jq); [ \"\$(on_node)\" = bs5 ]"
for n in bs1 bs2 bs3; do api DELETE "/api/cluster/nodes/$(node_id $n)/drain" >/dev/null; done

echo "==> drain bs5: the app moves"
api POST "/api/cluster/nodes/$bs5/drain" '{"deadline_seconds":300}' | jq -c .
wait_for 180 "running elsewhere" bash -c "$(declare -f nomad_on on_node jq); x=\$(on_node); [ -n \"\$x\" ] && [ \"\$x\" != bs5 ]"
echo "    now on $(on_node)"
cluster | jq -c '.nodes[] | select(.name == "bs5") | {name, status, eligible, drain, allocs}'
OK=409 api DELETE "/api/cluster/nodes/$bs5" | jq -c .

echo "==> stop bs5, remove it once it is down"
docker stop bs5 >/dev/null
wait_for 180 "bs5 down" bash -c "$(declare -f api cluster jq); cluster | jq -e '.nodes[] | select(.name == \"bs5\" and .status == \"down\")'"
api DELETE "/api/cluster/nodes/$bs5"
cluster | jq -e '(.nodes | length) == 3 and all(.nodes[]; .name != "bs5")' >/dev/null && echo "    removed: $(cluster | jq -c '[.nodes[].name]')"

api DELETE /api/apps/clt--production--who >/dev/null
api DELETE /api/projects/clt >/dev/null
docker rm -f -v bs5 >/dev/null
echo "==> cluster ok"
