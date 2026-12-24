#!/usr/bin/env bash
# CrowdSec at the edge: run after up.sh (any number of nodes). Turns CrowdSec
# on through the API (without the Central API: no internet registration),
# waits for the Local API and the agents, lets the edge trust the bs network
# as proxies (TRUSTED_PROXIES), so a scanner's X-Forwarded-For address
# (203.0.113.x, not private) is the client address, then scans the edge and
# expects a ban by an agent and 403 from the edge; unblocks through the API,
# blocks by hand, turns it off.
#   test/bootstrap/crowdsec.sh
# wait_for evaluates its expression later, so it is single-quoted.
# shellcheck disable=SC2016
set -euo pipefail
cd "$(dirname "$0")"

nomad_on() {
  docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_CLI_SHOW_HINTS=0 NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"
}
api() { # METHOD PATH [BODY]: the flotila API through the first instance from Consul that answers
  docker exec bs1 sh -c 'for a in $(curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[].Service | \"\(.Address):\(.Port)\""); do
      curl -sS -m 30 -X "$1" -H "Authorization: Bearer $(cat /etc/flotila/flotila-token)" "http://$a$2" ${3:+-d "$3"} && exit
    done; exit 1' sh "$@"
}
wait_for() { # DESCRIPTION SECONDS EXPRESSION
  local what=$1 max=$2
  for ((t = 0; t < max; t += 5)); do
    if eval "$3"; then
      echo "    $what after ${t}s"
      return
    fi
    sleep 5
  done
  echo "FAIL: $what" >&2
  api GET /api/crowdsec | jq . >&2
  agent metrics show acquisition parsers scenarios >&2 2>&1 || true
  exit 1
}
edge() { # IP PATH: a request to the edge on bs1 as client IP, prints the status
  docker exec bs1 curl -s -o /dev/null -w '%{http_code}' -H "X-Forwarded-For: $1" "http://10.88.0.11$2" || true
}

agent() { # cscli ARGS... in bs1's agent
  docker exec bs1 sh -c 'a=$(docker ps -q --filter label=com.hashicorp.nomad.job_name=flotila-crowdsec-agent | head -1)
    [ -n "$a" ] && docker exec "$a" cscli "$@"' sh "$@"
}
reads() { # lines bs1's agent read from the edge (0 while it starts: no JSON yet)
  local n
  n=$(agent metrics show acquisition -o json 2>/dev/null | jq '[.acquisition // {} | to_entries[] | select(.key | test("caddy")) | .value.reads // 0] | add // 0' 2>/dev/null) || n=0
  echo "${n:-0}"
}

echo "==> the edge trusts the bs network as proxies"
vars=$(nomad_on var get -out json nomad/jobs/flotila-edge 2>/dev/null | jq -c '.Items // {}' || echo '{}')
echo "$vars" | jq '{Items: (. + {TRUSTED_PROXIES: "10.88.0.0/24"})}' | nomad_on var put -force -in json nomad/jobs/flotila-edge - >/dev/null
trap 'echo "$vars" | jq "{Items: .}" | nomad_on var put -force -in json nomad/jobs/flotila-edge - >/dev/null' EXIT

echo "==> PUT /api/crowdsec"
api PUT /api/crowdsec '{"enabled":true,"community":false}' | jq -c '{enabled, community, edge_image, edge_image_ok}'
wait_for "Local API healthy" 300 '[ "$(api GET /api/crowdsec | jq -r .healthy)" = true ]'
nodes=$(api GET /api/crowdsec | jq .edge_nodes)
wait_for "agents running on $nodes edge nodes" 300 '[ "$(api GET /api/crowdsec | jq .agents)" = "$nodes" ]'
wait_for "the edge has the bouncer" 180 'docker exec bs1 sh -c "cat /opt/nomad/data/alloc/*/caddy/local/Caddyfile 2>/dev/null || cat /var/lib/nomad/alloc/*/caddy/local/Caddyfile" | grep -q "order crowdsec first"'
# The agent reads only lines written after it connected to the edge's
# container logs, a few seconds after its start (hub, parsers), while the
# API already counts it running. So: a harmless request (/healthz from
# another address) until bs1's agent has read lines from the edge.
wait_for "bs1's agent reads the edge's logs" 180 'edge 192.0.2.10 /healthz >/dev/null; [ "$(reads)" -gt 0 ]'
# The agents wait for the Local API in a prestart task (#650): none of them
# failed or restarted on the way.
restarted=$(nomad_on operator api -X GET "/v1/job/flotila-crowdsec-agent/allocations?namespace=flotila-system" </dev/null |
  jq -r '.[] | select(.ClientStatus == "failed" or ([.TaskStates // {} | .[] | select(.Restarts > 0 or .Failed)] | length > 0)) | .ID[0:8]')
if [ -n "$restarted" ]; then
  echo "FAIL: agent allocations failed or restarted: $restarted" >&2
  nomad_on job status -namespace flotila-system flotila-crowdsec-agent >&2 || true
  exit 1
fi
echo "    no agent failed or restarted"

echo "==> 203.0.113.50 scans the edge"
before=$(edge 203.0.113.50 /)
for p in .env .git/config wp-login.php admin.php phpmyadmin/ backup.zip config.php .aws/credentials server-status a1 a2 a3 a4 a5 a6 a7 a8 a9 b1 b2 b3 b4; do edge 203.0.113.50 "/$p" >/dev/null; done
wait_for "banned by an agent" 90 'api GET /api/crowdsec/decisions | jq -e "any(.[]; .value == \"203.0.113.50\" and .origin == \"crowdsec\")" >/dev/null'
api GET /api/crowdsec/decisions | jq -c '.[] | {id, value, origin, scenario}'
wait_for "the edge answers 403 (was $before)" 60 '[ "$(edge 203.0.113.50 /)" = 403 ]'
echo "    another client: $(edge 203.0.113.51 /)"

echo "==> unblock through the API"
id=$(api GET /api/crowdsec/decisions | jq -r '[.[] | select(.value == "203.0.113.50")][0].id')
api DELETE "/api/crowdsec/decisions/$id"
wait_for "the edge lets it through" 60 '[ "$(edge 203.0.113.50 /)" != 403 ]'

echo "==> block 198.51.100.0/24 by hand"
api POST /api/crowdsec/decisions '{"value":"198.51.100.0/24","duration":"1h","reason":"bootstrap test"}'
wait_for "198.51.100.9 gets 403" 60 '[ "$(edge 198.51.100.9 /)" = 403 ]'
api GET /api/crowdsec | jq -c '{healthy, agents, decisions, scenarios}'

echo "==> turn it off"
api PUT /api/crowdsec '{"enabled":false}' | jq -c '{enabled}'
wait_for "the edge dropped the bouncer" 180 '[ "$(edge 198.51.100.9 /)" != 403 ]'
nomad_on job status -namespace flotila-system flotila-crowdsec >/dev/null 2>&1 && { echo "FAIL: LAPI job still there" >&2; exit 1; }
echo "==> crowdsec ok"
