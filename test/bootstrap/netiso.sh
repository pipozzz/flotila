#!/usr/bin/env bash
# Network isolation between projects (#579) on a test/bootstrap cluster
# (after NODES=3 up.sh): two projects, each a web app linked to its redis,
# a platform job and an unknown job; off, audit, enforce, a Docker restart
# on one node and off again. Every case connects with nc and reads redis's
# answer (-NOAUTH counts as reached).
set -euo pipefail
command -v jq >/dev/null || jq() { docker run --rm -i ghcr.io/jqlang/jq:1.7.1 "$@"; }
cd "$(dirname "$0")"
nomad() { docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_CLI_SHOW_HINTS=0 NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"; }
api() { # METHOD PATH [BODY]
  docker exec bs1 sh -c 'a=$(curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[0].Service | \"\(.Address):\(.Port)\"")
    curl -fsS -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" "http://$a$2" ${3:+-d "$3"}' sh "$@"
}
wait_for() { # SECONDS DESCRIPTION COMMAND...
  local s=$1 d=$2; shift 2
  for ((t = 0; t < s; t += 3)); do "$@" >/dev/null 2>&1 && { echo "    $d after ${t}s"; return; }; sleep 3; done
  echo "FAIL: $d" >&2; exit 1
}
FAILED=0
check() { # NAME GOT WANT
  if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1: got $2, want $3"; FAILED=1; fi
}

echo "==> two projects"
for p in nia nib; do
  api PUT /api/projects/$p '{"environments":["prod"]}' >/dev/null
  api PUT /api/addons/$p--prod--cache '{"kind":"redis","version":"7-alpine"}' >/dev/null
  api PUT /api/apps/$p--prod--web "{\"image\":\"nginx:1.27-alpine\",\"addons\":[{\"addon\":\"$p--prod--cache\",\"env\":\"REDIS_URL\"}],\"services\":[{\"name\":\"web\",\"port\":80,\"count\":1,\"cpu\":100,\"memory_mb\":64,\"domains\":[\"$p.bs.localhost\"]}]}" >/dev/null
done
# Jobs outside the projects: one the agent counts as platform, one unknown.
for ns in flotila-system default; do
  nomad job run - >/dev/null <<EOF
job "flotila-nitest" {
  namespace = "$ns"
  group "t" {
    task "t" {
      driver = "docker"
      config {
        image   = "busybox:1.36"
        command = "sleep"
        args    = ["86400"]
      }
      resources {
        cpu    = 20
        memory = 16
      }
    }
  }
}
EOF
done
nomad job run - >/dev/null <<'EOF'
job "nitest-other" {
  group "t" {
    task "t" {
      driver = "docker"
      config {
        image   = "busybox:1.36"
        command = "sleep"
        args    = ["86400"]
      }
      resources {
        cpu    = 20
        memory = 16
      }
    }
  }
}
EOF
running() { [ "$(nomad job allocs -namespace "${2:-default}" -json "$1" | jq '[.[] | select(.ClientStatus == "running")] | length')" -ge 1 ]; }
for j in nia--prod--web nib--prod--web nia--prod--cache nib--prod--cache nitest-other; do wait_for 600 "$j running" running "$j"; done
wait_for 300 "platform test job running" running flotila-nitest flotila-system

alloc() { nomad job allocs -namespace "${2:-default}" -json "$1" | jq -r '[.[] | select(.ClientStatus == "running")][0] | "\(.ID) \(.NodeName)"'; }
addr() { docker exec bs1 curl -fsS "127.0.0.1:8500/v1/catalog/service/$1" | jq -r '.[0] | "\(.ServiceAddress) \(.ServicePort)"'; }
read -r A_ADDR A_PORT < <(addr nia--prod--cache)
read -r B_ADDR B_PORT < <(addr nib--prod--cache)
read -r AW AW_NODE < <(alloc nia--prod--web)
read -r BW BW_NODE < <(alloc nib--prod--web)
read -r PL PL_NODE < <(alloc flotila-nitest flotila-system)
read -r OT OT_NODE < <(alloc nitest-other)
A_NODE=$(nomad job allocs -json nia--prod--cache | jq -r '[.[] | select(.ClientStatus == "running")][0].NodeName')
echo "  nia cache $A_ADDR:$A_PORT on $A_NODE; nia web on $AW_NODE, nib web on $BW_NODE, platform job on $PL_NODE, unknown job on $OT_NODE"

# reach ALLOC NAMESPACE TASK ADDR PORT: yes when redis answered
reach() {
  local out
  out=$(nomad alloc exec -namespace "$2" -task "$3" "$1" sh -c "printf 'PING\r\n' | timeout 4 nc $4 $5" 2>/dev/null | head -c 20 || true)
  case $out in -NOAUTH* | +PONG* | -ERR*) echo yes ;; *) echo no ;; esac
}
# The same from a container on the cache's own node.
cache_ip() { docker exec "$A_NODE" sh -c 'docker inspect -f "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}" $(docker ps -q --filter label=com.hashicorp.nomad.job_name=nia--prod--cache | head -1)'; }
neighbour() { # ADDR PORT
  local out
  out=$(docker exec "$A_NODE" docker run --rm busybox:1.36 sh -c "printf 'PING\r\n' | timeout 4 nc $1 $2" 2>/dev/null | head -c 20 || true)
  case $out in -NOAUTH* | +PONG* | -ERR*) echo yes ;; *) echo no ;; esac
}
edge() { docker exec bs1 curl -sk -m 5 -o /dev/null -w '%{http_code}' --resolve "$1:443:127.0.0.1" "https://$1/"; }
matrix() { # WANT-for-cross-project
  check "nia web → nia cache (own link)" "$(reach "$AW" default app "$A_ADDR" "$A_PORT")" yes
  check "nib web → nib cache (own link)" "$(reach "$BW" default app "$B_ADDR" "$B_PORT")" yes
  check "nib web → nia cache (other project)" "$(reach "$BW" default app "$A_ADDR" "$A_PORT")" "$1"
  check "nia web → nib cache (other project)" "$(reach "$AW" default app "$B_ADDR" "$B_PORT")" "$1"
  check "platform job → nia cache" "$(reach "$PL" flotila-system t "$A_ADDR" "$A_PORT")" yes
  check "unknown job → nia cache, by the node's address" "$(neighbour "$A_ADDR" "$A_PORT")" "$1"
  check "unknown container → nia cache, on the bridge" "$(neighbour "$(cache_ip)" 6379)" "$1"
  check "unknown job → nia cache" "$(reach "$OT" default t "$A_ADDR" "$A_PORT")" "$1"
  check "edge → nia web" "$(edge nia.bs.localhost)" 200
  check "edge → nib web" "$(edge nib.bs.localhost)" 200
}
state() { api GET /api/cluster/network-isolation; }
all_nodes() { state | jq -e --arg s "$1" '(.nodes | length) >= 3 and all(.nodes[]; .state == $s and .in_sync)'; }

echo "==> off (dry run)"
api PUT /api/cluster/network-isolation '{"mode":"off"}' >/dev/null # a run that stopped half way
wait_for 120 "every node off" all_nodes off
state | jq -c '{mode, projects: [.projects[] | {project, allocations, endpoints, nodes, cross_links}], unknown_jobs, warnings}'
matrix yes

echo "==> audit"
api PUT /api/cluster/network-isolation '{"mode":"audit"}' >/dev/null
wait_for 120 "every node applied" all_nodes applied
matrix yes
state | jq -c '{projects: [.projects[] | {project, blocked}], nodes: [.nodes[] | {name, state, containers, unknown, blocked}]}'
# Agents report their counters at least every 2 minutes.
counted() { state | jq -e '[.projects[].blocked] | add > 0'; }
wait_for 180 "audit counted the connections enforce would drop" counted

echo "==> enforce"
api PUT /api/cluster/network-isolation '{"mode":"enforce"}' >/dev/null
wait_for 120 "every node applied" all_nodes applied
matrix no
docker exec "$A_NODE" iptables -S | grep -c FLOTILA-ISO | sed 's/^/  rules on the cache node: /'

echo "==> a new deployment connects at once"
api PUT /api/apps/nia--prod--web '{"image":"nginx:1.27-alpine","env":{"V":"'"$(date +%s)"'"},"addons":[{"addon":"nia--prod--cache","env":"REDIS_URL"}],"services":[{"name":"web","port":80,"count":1,"cpu":100,"memory_mb":64,"domains":["nia.bs.localhost"]}]}' >/dev/null
newer() { [ "$(alloc nia--prod--web | cut -d' ' -f1)" != "$AW" ] && running nia--prod--web; }
wait_for 300 "new nia web allocation" newer
read -r AW AW_NODE < <(alloc nia--prod--web)
check "new nia web → nia cache" "$(reach "$AW" default app "$A_ADDR" "$A_PORT")" yes

echo "==> Docker restart on $A_NODE"
docker exec "$A_NODE" systemctl restart docker
hooked() { docker exec "$A_NODE" iptables -C DOCKER-USER -i docker0 -j FLOTILA-ISO && docker exec "$A_NODE" iptables -C INPUT -i docker0 -j FLOTILA-ISO; }
wait_for 180 "hook back on $A_NODE" hooked
# The restart counts against the database's restart attempts (2 in 30
# minutes): run this script at most twice in half an hour.
read -r PL PL_NODE < <(alloc flotila-nitest flotila-system)
cache_up() { read -r A_ADDR A_PORT < <(addr nia--prod--cache) && [ "$(reach "$PL" flotila-system t "$A_ADDR" "$A_PORT")" = yes ]; }
wait_for 300 "nia cache answers the platform job again" cache_up
read -r A_ADDR A_PORT < <(addr nia--prod--cache)
read -r AW AW_NODE < <(alloc nia--prod--web)
read -r BW BW_NODE < <(alloc nib--prod--web)
check "after the restart: nia web → nia cache" "$(reach "$AW" default app "$A_ADDR" "$A_PORT")" yes
check "after the restart: nib web → nia cache" "$(reach "$BW" default app "$A_ADDR" "$A_PORT")" no

echo "==> off"
api PUT /api/cluster/network-isolation '{"mode":"off"}' >/dev/null
wait_for 120 "every node off" all_nodes off
for n in bs1 bs2 bs3; do check "$n: no FLOTILA-ISO rules" "$(docker exec $n iptables -S | grep -c FLOTILA-ISO || true)" 0; done
check "nib web → nia cache again" "$(reach "$BW" default app "$A_ADDR" "$A_PORT")" yes

[ "$FAILED" = 0 ] && echo "==> ok" || { echo "==> FAILED"; exit 1; }
