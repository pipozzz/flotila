#!/usr/bin/env bash
# Rolling upgrades through the node agents, on a bs cluster made with older
# Nomad/Consul:
#   NODES=4 NOMAD_VERSION=2.1.0 CONSUL_VERSION=2.1.0 test/bootstrap/up.sh
#   test/bootstrap/upgrade.sh [2.1.1]
# - every node runs flotila-agent and reported itself
# - Nomad and Consul to 2.1.1, node by node; an app keeps running (same allocation)
# - a version that does not exist: the first node fails, the upgrade stops
# - flotila: bootstrap.sh again on every node, the first node first (the
#   mounted checkout instead of a release: FLOTILA_AGENT_SCRIPT/ARGS)
set -euo pipefail
cd "$(dirname "$0")"
TO=${1:-2.1.1}
REG=127.0.0.1:5000/pipozzz TAG=0.0.0-test
nomad_on() {
  docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_CLI_SHOW_HINTS=0 NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"
}
api() { # METHOD PATH [BODY] → body; fails on HTTP errors unless the status is in $OK
  docker exec bs1 sh -c 'a=$(curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[0].Service | \"\(.Address):\(.Port)\"")
    curl -sS -w "\n%{http_code}" -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" "http://$a$2" ${3:+-d "$3"}' sh "$@" |
    awk -v ok="${OK:-}" 'NR > 1 { print prev } { prev = $0 } END { if ($0 >= 400 && index(ok, $0) == 0) { print "HTTP " $0 > "/dev/stderr"; exit 1 } }'
}
wait_for() { # SECONDS DESCRIPTION COMMAND...
  local s=$1 d=$2; shift 2
  for ((t = 0; t < s; t += 3)); do "$@" >/dev/null 2>&1 && { echo "    $d after ${t}s"; return; }; sleep 3; done
  echo "FAIL: $d" >&2; exit 1
}
finished() { api GET /api/cluster/upgrade | jq -e '.upgrade.state != "running"'; }
show() {
  api GET /api/cluster/upgrade | jq -r '.upgrade | "    \(.state)\(if .error then ": " + .error else "" end)",
    (.steps[] | "      \(.name)\(if .server then " (server)" else "" end)\(if .first then " (first)" else "" end): \(.state)" +
      (if .finished and .started then " in \((.finished | sub("\\.[0-9]+"; "") | fromdate) - (.started | sub("\\.[0-9]+"; "") | fromdate)) s" else "" end) +
      (if .message then " — \(.message)" else "" end))'
}

echo "==> node agents"
api GET /api/cluster | jq -r '.nodes[] | "    \(.name) nomad=\(.nomad_version) consul=\(.consul_version) agent=\(.agent.version // "none") mode=\(.agent.mode // "-")"'
api GET /api/cluster | jq -e 'all(.nodes[]; .agent.version == "1") and ([.nodes[] | select(.agent.mode == "init")] | length) == 1' >/dev/null

echo "==> an app that must keep running"
OK=404 api DELETE /api/apps/upg--production--who >/dev/null || true
api PUT /api/projects/upg '{"environments":["production"]}' >/dev/null
api PUT /api/apps/upg--production--who '{"image":"traefik/whoami:v1.10","services":[{"name":"web","port":80,"count":2}]}' >/dev/null
allocs() { nomad_on job allocs -json upg--production--who | jq -r '[.[] | select(.ClientStatus == "running") | .ID] | sort | join(",")'; }
wait_for 180 "2 running" bash -c "$(declare -f nomad_on allocs); [ \"\$(allocs | tr ',' '\n' | grep -c .)\" = 2 ]"
before=$(allocs)

echo "==> Nomad and Consul to $TO"
api POST /api/cluster/upgrade "{\"kind\":\"hashicorp\",\"nomad\":\"$TO\",\"consul\":\"$TO\"}" | jq -c '{state, order: [.steps[].name]}'
start=$(date +%s)
wait_for 1500 "upgrade finished" finished
show
api GET /api/cluster/upgrade | jq -e '.upgrade.state == "done"' >/dev/null
echo "    total $(($(date +%s) - start)) s"
api GET /api/cluster | jq -r '.nodes[] | "    \(.name) \(.status) nomad=\(.nomad_version) consul=\(.consul_version)"'
api GET /api/cluster | jq -e --arg v "$TO" 'all(.nodes[]; .status == "ready" and .nomad_version == $v and .consul_version == $v) and .healthy' >/dev/null
nomad_on server members | sed 's/^/    /'
[ "$(allocs)" = "$before" ] && echo "    the app's allocations are the same ($before)"

echo "==> a version that does not exist"
api POST /api/cluster/upgrade '{"kind":"hashicorp","nomad":"9.9.9"}' >/dev/null
wait_for 300 "stopped" finished
show
api GET /api/cluster/upgrade | jq -e '.upgrade.state == "failed" and .upgrade.steps[0].state == "failed" and .upgrade.steps[1].state == "pending"' >/dev/null

echo "==> flotila: bootstrap.sh on every node (the mounted checkout)"
for n in bs1 bs2 bs3 bs4; do
  args=''
  [ "$n" != bs1 ] || args="--src /root/flotila --image $REG/flotila:$TAG --edge-image $REG/flotila-caddy:$TAG"
  docker exec "$n" sh -c "grep -v '^FLOTILA_AGENT_' /etc/flotila/agent.env > /tmp/a; echo \"FLOTILA_AGENT_SCRIPT='file:///root/flotila/deploy/bootstrap.sh'\" >> /tmp/a
    echo \"FLOTILA_AGENT_ARGS='$args'\" >> /tmp/a; install -m 0600 /tmp/a /etc/flotila/agent.env"
done
api POST /api/cluster/upgrade '{"kind":"flotila","version":"0.0.1"}' | jq -c '{state, order: [.steps[].name]}'
wait_for 2400 "upgrade finished" finished
show
api GET /api/cluster/upgrade | jq -e '.upgrade.state == "done" and .upgrade.steps[0].first' >/dev/null
for n in bs1 bs2 bs3 bs4; do
  docker exec "$n" sh -c 'echo "    $(hostname): agent $(systemctl is-active flotila-agent); $(tail -n 1 /var/lib/flotila-agent/bootstrap.log)"'
done
[ "$(allocs)" = "$before" ] && echo "    the app's allocations are still the same"

api DELETE /api/apps/upg--production--who >/dev/null
api DELETE /api/projects/upg >/dev/null
echo "==> upgrade ok"
