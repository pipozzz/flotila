#!/usr/bin/env bash
# The security changes of v0.27 (#582) on a test/bootstrap cluster (after
# NODES=1 up.sh; more nodes work too): the outbound request guard
# (webhooks, uptime checks, log drains; private networks only when an
# admin allows them, loopback/metadata/Nomad and Consul ports never,
# redirects checked), capped and expiring tokens, the SQL console's client
# commands (postgres, mariadb), file copy uploads with unsafe tar entries,
# and required terminal recording (with central logs: recorded; without:
# refused). Every check prints ok or FAIL; the exit status is 1 on any FAIL.
#
# Targets need no internet: a busybox httpd in bs1's Docker on the host
# network (port 18080) answers on bs1's private address, on loopback and
# on 203.0.113.10, a public-looking address put on bs1's loopback, which
# redirects (/cgi-bin/r?<URL>) to private and loopback addresses. Images
# (busybox, nginx, postgres, mariadb) are pulled from Docker Hub.
set -euo pipefail
command -v jq >/dev/null || jq() { docker run --rm -i ghcr.io/jqlang/jq:1.7.1 "$@"; }
cd "$(dirname "$0")"
nomad() { docker exec -i bs1 sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_CLI_SHOW_HINTS=0 NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"; }
wait_for() { # SECONDS DESCRIPTION COMMAND...
  local s=$1 d=$2; shift 2
  for ((t = 0; t < s; t += 3)); do "$@" >/dev/null 2>&1 && { echo "    $d after ${t}s"; return; }; sleep 3; done
  echo "FAIL: $d" >&2; exit 1
}
FAILED=0
check() { # NAME GOT WANT
  if [ "$2" = "$3" ]; then echo "  ok   $1"; else echo "  FAIL $1: got $2, want $3"; FAILED=1; fi
}
has() { case $1 in *"$2"*) echo yes ;; *) echo "no (${1:0:300})" ;; esac; }
hasnt() { case $1 in *"$2"*) echo "no (${1:0:300})" ;; *) echo yes ;; esac; }

API=$(docker exec bs1 sh -c 'curl -fsS "127.0.0.1:8500/v1/health/service/flotila?passing" | jq -r ".[0].Service | \"\(.Address):\(.Port)\""')
ROOT=$(docker exec bs1 cat /etc/flotila/flotila-token)
# call METHOD PATH [JSON|@FILE] [TOKEN]: sets CODE and BODY.
call() {
  local m=$1 p=$2 b=${3:-} t=${4:-$ROOT} out
  local c=(curl -sS -m 180 -X "$m" -H "Authorization: Bearer $t" -w '\n%{http_code}' "http://$API$p")
  if [[ $b == @* ]]; then
    out=$(docker exec -i bs1 "${c[@]}" --data-binary @- <"${b#@}")
  elif [ -n "$b" ]; then
    out=$(printf '%s' "$b" | docker exec -i bs1 "${c[@]}" -H 'Content-Type: application/json' --data-binary @-)
  else
    out=$(docker exec bs1 "${c[@]}")
  fi
  CODE=${out##*$'\n'} BODY=${out%$'\n'*}
}
TMP=$(mktemp -d)
cleanup() {
  rm -rf "$TMP"
  docker exec bs1 docker rm -f sec-target >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "==> setup: project sec, targets on bs1"
call PUT /api/projects/sec '{"environments":["prod"]}'
check "project sec" "$CODE" 200
docker exec bs1 sh -c 'ip addr show dev lo | grep -q 203.0.113.10 || ip addr add 203.0.113.10/32 dev lo'
docker exec -i bs1 sh -c 'mkdir -p /root/sec-www/cgi-bin && cat >/root/sec-www/cgi-bin/ok && chmod +x /root/sec-www/cgi-bin/ok' <<'EOF'
#!/bin/sh
[ -z "$CONTENT_LENGTH" ] || head -c "$CONTENT_LENGTH" >/dev/null
printf 'Content-Type: text/plain\r\n\r\nok\n'
EOF
docker exec -i bs1 sh -c 'cat >/root/sec-www/cgi-bin/r && chmod +x /root/sec-www/cgi-bin/r' <<'EOF'
#!/bin/sh
printf 'HTTP/1.1 302 Found\r\nLocation: %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n' "$QUERY_STRING"
EOF
docker exec bs1 docker rm -f sec-target >/dev/null 2>&1 || true
docker exec bs1 docker run -d --name sec-target --network host -v /root/sec-www:/w busybox:1.36 httpd -f -p 18080 -h /w >/dev/null
PRIV=http://10.88.0.11:18080/cgi-bin/ok
PUB=http://203.0.113.10:18080/cgi-bin/r
wait_for 60 "target answers" docker exec bs1 curl -fsS -m 3 "$PRIV"
check "redirect target answers 302" "$(docker exec bs1 curl -s -m 3 -o /dev/null -w '%{http_code}' "$PUB?$PRIV")" 302

# Apps and databases start while the guard is checked.
call PUT /api/apps/sec--prod--web '{"image":"nginx:1.27-alpine","services":[{"name":"web","port":80,"count":1,"cpu":100,"memory_mb":64}]}'
check "app sec/prod/web" "$CODE" 200
call PUT /api/addons/sec--prod--pg '{"kind":"postgres","memory_mb":256}'
check "database sec/prod/pg (postgres)" "$CODE" 200
call PUT /api/addons/sec--prod--my '{"kind":"mariadb","memory_mb":256}'
check "database sec/prod/my (mariadb)" "$CODE" 200

echo "==> 1. outbound guard: private targets refused by default"
call PUT /api/hardening '{"outbound_private":[]}'
check "outbound_private emptied" "$CODE" 200
sleep 31 # other replicas cache the policy for 30 s
call PUT /api/projects/sec/webhooks/priv "{\"url\":\"$PRIV\"}"
check "webhook to a private address: 422" "$CODE" 422
check "  names the private network" "$(has "$BODY" "private network")" yes
call PUT /api/checks/sec--http "{\"type\":\"http\",\"target\":\"$PRIV\",\"interval_seconds\":60}"
check "http check of a private address: 422" "$CODE" 422
check "  names the private network" "$(has "$BODY" "private network")" yes
call PUT /api/checks/sec--tcp '{"type":"tcp","target":"10.88.0.11:18080","interval_seconds":60}'
check "tcp check of a private address: 422" "$CODE" 422
check "  names the private network" "$(has "$BODY" "private network")" yes
call PUT /api/projects/sec/log-drains/priv "{\"kind\":\"http\",\"url\":\"$PRIV\"}"
check "log drain to a private address: 422" "$CODE" 422
check "  names the private network" "$(has "$BODY" "private network")" yes

echo "==> 1. a redirect from a public-looking address to a private one"
call PUT /api/checks/sec--redir "{\"type\":\"http\",\"target\":\"$PUB?$PRIV\",\"interval_seconds\":60}"
check "check of 203.0.113.10 saved" "$CODE" 200
call POST /api/checks/sec--redir/run
check "run: down" "$(jq -r .ok <<<"$BODY")" false
check "  the redirect refused as a private network" "$(has "$BODY" "private network")" yes

echo "==> 1. allowed: outbound_private webhooks, checks, log_drains"
call PUT /api/hardening '{"outbound_private":["webhooks","checks","log_drains"]}'
check "outbound_private set" "$CODE" 200
check "  read back" "$(jq -c '.outbound_private' <<<"$BODY")" '["checks","log_drains","webhooks"]'
sleep 31
call PUT /api/projects/sec/webhooks/priv "{\"url\":\"$PRIV\"}"
check "webhook to a private address saved" "$([ "$CODE" = 200 ] || [ "$CODE" = 201 ] && echo yes || echo "no ($CODE)")" yes
call POST /api/projects/sec/webhooks/priv/test
check "  test delivery answered 200" "$(jq -r '.status' <<<"$BODY")" 200
call PUT /api/checks/sec--http "{\"type\":\"http\",\"target\":\"$PRIV\",\"interval_seconds\":60}"
check "http check of a private address saved" "$CODE" 200
call POST /api/checks/sec--http/run
check "  run: up" "$(jq -r .ok <<<"$BODY")" true
call PUT /api/checks/sec--tcp '{"type":"tcp","target":"10.88.0.11:18080","interval_seconds":60}'
check "tcp check of a private address saved" "$CODE" 200
call POST /api/checks/sec--tcp/run
check "  run: up" "$(jq -r .ok <<<"$BODY")" true
call PUT /api/projects/sec/log-drains/priv "{\"kind\":\"http\",\"url\":\"$PRIV\"}"
check "log drain to a private address saved" "$CODE" 200
call POST /api/projects/sec/log-drains/priv/test
check "  test send ok" "$(jq -r .ok <<<"$BODY")" true
call POST /api/checks/sec--redir/run
check "redirect to the private address now followed: up" "$(jq -r .ok <<<"$BODY")" true

echo "==> 1. still refused with private networks allowed"
for t in "loopback|http://127.0.0.1:18080/cgi-bin/ok" "metadata|http://169.254.169.254/latest/meta-data/" \
  "Nomad port|https://10.88.0.11:4646/v1/jobs" "Consul port|http://10.88.0.11:8500/v1/kv/x"; do
  call PUT /api/projects/sec/webhooks/bad "{\"url\":\"${t#*|}\"}"
  check "webhook to ${t%%|*}: 422" "$CODE" 422
  call PUT /api/checks/sec--bad "{\"type\":\"http\",\"target\":\"${t#*|}\",\"interval_seconds\":60}"
  check "http check of ${t%%|*}: 422" "$CODE" 422
  call PUT /api/projects/sec/log-drains/bad "{\"kind\":\"http\",\"url\":\"${t#*|}\"}"
  check "log drain to ${t%%|*}: 422" "$CODE" 422
done
for t in 127.0.0.1:18080 169.254.169.254:80 10.88.0.11:4646 10.88.0.11:4647 10.88.0.11:8500 10.88.0.11:8300; do
  call PUT /api/checks/sec--badtcp "{\"type\":\"tcp\",\"target\":\"$t\",\"interval_seconds\":60}"
  check "tcp check of $t: 422" "$CODE" 422
done
call PUT /api/projects/sec/log-drains/badsys '{"kind":"syslog","url":"tcp://10.88.0.11:8301"}'
check "syslog drain to Consul's serf port: 422" "$CODE" 422
call PUT /api/checks/sec--redirlo "{\"type\":\"http\",\"target\":\"$PUB?http://127.0.0.1:18080/cgi-bin/ok\",\"interval_seconds\":60}"
check "check redirecting to loopback saved (the first hop is public)" "$CODE" 200
call POST /api/checks/sec--redirlo/run
check "  run: down" "$(jq -r .ok <<<"$BODY")" false
check "  the redirect refused as loopback" "$(has "$BODY" "loopback")" yes
call PUT /api/checks/sec--redirmd "{\"type\":\"http\",\"target\":\"$PUB?http://169.254.169.254/latest/meta-data/\",\"interval_seconds\":60}"
call POST /api/checks/sec--redirmd/run
check "check redirecting to the metadata address: down" "$(jq -r .ok <<<"$BODY")" false
check "  refused as metadata" "$(has "$BODY" "metadata")" yes
call PUT /api/checks/sec--redirnomad "{\"type\":\"http\",\"target\":\"$PUB?https://10.88.0.11:4646/v1/jobs\",\"interval_seconds\":60}"
call POST /api/checks/sec--redirnomad/run
check "check redirecting to Nomad's port: down" "$(jq -r .ok <<<"$BODY")" false
check "  refused as a Nomad or Consul port" "$(has "$BODY" "Nomad or Consul port")" yes
for c in sec--http sec--tcp sec--redir sec--redirlo sec--redirmd sec--redirnomad; do call DELETE "/api/checks/$c"; done
call DELETE /api/projects/sec/log-drains/priv
call DELETE /api/projects/sec/webhooks/priv

echo "==> 2. capped and expiring tokens"
call PUT /api/users/secadm "{\"role\":\"admin\",\"password\":\"$(head -c 18 /dev/urandom | base64 | tr -d '/+=')Aa1!\"}"
check "user secadm (admin)" "$CODE" 200
call POST /api/users/secadm/tokens '{"name":"capped","role":"deployer"}'
CAPPED=$(jq -r .token <<<"$BODY")
call GET /api/me '' "$CAPPED"
check "deployer-capped token works" "$CODE" 200
call POST /api/me/tokens '{"name":"minted"}' "$CAPPED"
check "deployer-capped token creates a token: 403" "$CODE" 403
call POST /api/me/tokens '{"name":"minted","role":"viewer"}' "$CAPPED"
check "deployer-capped token creates a viewer token: 403" "$CODE" 403
call POST /api/users/secadm/tokens '{"name":"limited","projects":["sec"]}'
LIMITED=$(jq -r .token <<<"$BODY")
call POST /api/me/tokens '{"name":"minted"}' "$LIMITED"
check "project-limited token creates a token: 403" "$CODE" 403
call POST /api/users/secadm/tokens '{"name":"expiring","expires_in":"1h"}'
EXPIRING=$(jq -r .token <<<"$BODY")
PARENT=$(date -d "$(jq -r .expires_at <<<"$BODY")" +%s)
call POST /api/me/tokens '{"name":"child"}' "$EXPIRING"
check "expiring token creates a token without expiry" "$CODE" 200
e=$(jq -r .expires_at <<<"$BODY")
check "  the child expires no later than the parent" "$([ "$e" != null ] && [ "$(date -d "$e" +%s)" -le "$PARENT" ] && echo yes || echo "no ($e)")" yes
call POST /api/me/tokens '{"name":"child30d","expires_in":"30d"}' "$EXPIRING"
check "expiring token creates a 30-day token: 422" "$CODE" 422
call POST /api/users/secadm/tokens '{"name":"child-admin-route"}' "$EXPIRING"
e=$(jq -r .expires_at <<<"$BODY")
check "  through /api/users/secadm/tokens: no later than the parent" "$([ "$CODE" = 200 ] && [ "$e" != null ] && [ "$(date -d "$e" +%s)" -le "$PARENT" ] && echo yes || echo "no ($CODE $e)")" yes

echo "==> 3. SQL console"
pgq() { call POST /api/addons/sec--prod--pg/query "$(jq -cn --arg s "$1" '{sql: $s}')"; }
myq() { call POST /api/addons/sec--prod--my/query "$(jq -cn --arg s "$1" '{sql: $s}')"; }
# Ready: the row back (a database still initializing may answer without it).
pg_up() { pgq "SELECT 1 AS one"; [ "$CODE" = 200 ] && [ "$(jq -c .rows <<<"$BODY")" = '[["1"]]' ]; }
my_up() { myq "SELECT 1 AS one"; [ "$CODE" = 200 ] && [ "$(jq -c .rows <<<"$BODY")" = '[["1"]]' ]; }
wait_for 600 "postgres answers the console" pg_up
check "postgres: SELECT works" "$(jq -c .rows <<<"$BODY")" '[["1"]]'
for s in '\! id' '\d' '  \! id' '\c postgres' '\copy (select 1) to /tmp/x' '\o /tmp/x' '\i /etc/passwd' $'\n\\! id'; do
  pgq "$s"
  check "postgres: $(printf %q "$s"): 422" "$CODE" 422
done
pgq 'SELECT 1; \! id'
check "postgres: SELECT 1; \\! id: not run" "$(hasnt "$BODY" "uid=")" yes
wait_for 600 "mariadb answers the console" my_up
check "mariadb: SELECT works" "$(jq -c .rows <<<"$BODY")" '[["1"]]'
for s in 'system id' 'SYSTEM id;' 'pager cat' 'tee /tmp/x' '\! id' '\P cat' '\T /tmp/x' $'SELECT 1;\nsystem id' $'SELECT 1;\n  pager cat'; do
  myq "$s"
  check "mariadb: $(printf %q "$s"): 422" "$CODE" 422
done
myq 'SELECT 1; system id'
check "mariadb: SELECT 1; system id: not run" "$(hasnt "$BODY" "uid=")" yes
# A dump writes its job's variable in flotila-system (the policy's
# flotila-dump-*, missing before #582).
call POST /api/addons/sec--prod--pg/dumps '{}'
check "postgres dump starts (control plane policy covers its variable)" "$CODE" 200

echo "==> 4. file copy (cp)"
web_alloc() { nomad job allocs -json sec--prod--web | jq -r '[.[] | select(.ClientStatus == "running")][0].ID // empty'; }
wait_for 300 "web running" test -n "$(web_alloc)"
WA=$(web_alloc)
nomad alloc exec -i=false -t=false -task app "$WA" sh -c 'rm -rf /tmp/up /tmp/x /tmp/abs-escape /etc/evil; mkdir -p /tmp/up'
python3 - "$TMP" <<'EOF'
import io, sys, tarfile
d = sys.argv[1]
def tar(name, entries):
    with tarfile.open(f"{d}/{name}.tar", "w", format=tarfile.GNU_FORMAT) as t:
        for kind, n, extra in entries:
            i = tarfile.TarInfo(n)
            if kind == "f":
                data = extra.encode()
                i.size = len(data)
                t.addfile(i, io.BytesIO(data))
            elif kind == "s":
                i.type, i.linkname = tarfile.SYMTYPE, extra
                t.addfile(i)
            elif kind == "h":
                i.type, i.linkname = tarfile.LNKTYPE, extra
                t.addfile(i)
tar("good", [("f", "hello.txt", "hello flotila\n")])
tar("dotdot", [("f", "../x", "escaped\n")])
tar("deepdotdot", [("f", "a/../../x", "escaped\n")])
tar("abs", [("f", "/tmp/abs-escape", "escaped\n")])
tar("symlink", [("s", "l", "/etc"), ("f", "l/evil", "escaped\n")])
tar("symlinkrel", [("s", "l2", "../../etc"), ("f", "l2/evil", "escaped\n")])
tar("hardlink", [("h", "h", "../../etc/passwd")])
EOF
up() { call PUT "/api/apps/sec--prod--web/files?path=/tmp/up" "@$TMP/$1.tar"; }
up good
check "upload of a plain file: 200" "$CODE" 200
check "  the file in the container" "$(nomad alloc exec -i=false -t=false -task app "$WA" cat /tmp/up/hello.txt)" "hello flotila"
for t in dotdot deepdotdot abs symlink symlinkrel hardlink; do
  up $t
  # Refused (422), or sanitized: then nothing may land outside /tmp/up.
  out=$(nomad alloc exec -i=false -t=false -task app "$WA" sh -c 'ls /tmp/x /tmp/abs-escape /etc/evil 2>/dev/null; readlink /tmp/up/h 2>/dev/null; [ /tmp/up/h -ef /etc/passwd ] && echo hardlinked; true')
  check "upload with $t entries: refused or sanitized ($CODE)" "$([ "$CODE" = 422 ] || [ "$CODE" = 200 ] && echo yes || echo "no ($CODE ${BODY:0:200})")" yes
  check "  nothing outside the target" "${out:-none}" none
done
up abs
[ "$CODE" != 200 ] || check "  an absolute name lands under the target" "$(nomad alloc exec -i=false -t=false -task app "$WA" cat /tmp/up/tmp/abs-escape 2>/dev/null || echo missing)" escaped
dl=$(docker exec bs1 sh -c "curl -fsS -H 'Authorization: Bearer $ROOT' 'http://$API/api/apps/sec--prod--web/files?path=/tmp/up/hello.txt' | tar -xOf -" || true)
check "download (GET …/files) of the file" "$dl" "hello flotila"

CLI=""
if command -v go >/dev/null && go build -o "$TMP/flotila" ../../cmd/flotila; then
  docker cp "$TMP/flotila" bs1:/usr/local/bin/flotila >/dev/null
  CLI=yes
  fl() { docker exec -i -e FLOTILA_URL="http://$API" -e FLOTILA_TOKEN="$ROOT" bs1 flotila "$@"; }
  fl cp sec/prod/web:/tmp/up/hello.txt /root/dl-hello.txt
  check "flotila cp download" "$(docker exec bs1 cat /root/dl-hello.txt)" "hello flotila"
  docker exec bs1 sh -c 'mkdir -p /root/cpup && echo from-cli >/root/cpup/c.txt'
  fl cp /root/cpup/c.txt sec/prod/web:/tmp/up/
  check "flotila cp upload" "$(nomad alloc exec -i=false -t=false -task app "$WA" cat /tmp/up/c.txt)" from-cli
else
  echo "  skip flotila cp: no Go to build the CLI"
fi

echo "==> 5. terminal recording"
call PUT /api/projects/sec '{"environments":["prod"],"terminal":{"require_recording":true}}'
check "project sec requires recording" "$CODE" 200
logs_up() { [ "$(nomad job allocs -namespace flotila-system -json flotila-logs 2>/dev/null | jq '[.[] | select(.ClientStatus == "running")] | length')" -ge 1 ]; }
exec_status() { docker exec bs1 curl -s -m 20 -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $ROOT" \
  -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
  "http://$API/api/apps/sec--prod--web/exec?alloc=$WA"; }
sessions() { call GET '/api/events?type=terminal_session&limit=50'; jq '[(.events // .)[] | select(.project == "sec")] | length' <<<"$BODY"; }
if logs_up; then
  echo "  central logs run: exec works and is recorded"
  [ -n "$CLI" ] || { echo "  FAIL no CLI for exec"; FAILED=1; }
  if [ -n "$CLI" ]; then
    before=$(sessions)
    out=$(echo 'id; exit' | fl exec -a sec/prod/web 2>&1 || true)
    check "exec runs" "$(has "$out" "uid=")" yes
    check "  the session is recorded" "$(has "$out" "this session is recorded")" yes
    more() { [ "$(sessions)" -gt "$before" ]; }
    wait_for 60 "terminal_session event" more
    check "terminal_session event" "$(more && echo yes || echo no)" yes
  fi
  echo "  central logs stopped: exec fails closed"
  nomad job stop -namespace flotila-system flotila-logs >/dev/null
  refused() { [ "$(exec_status)" = 412 ]; }
  wait_for 120 "exec refused" refused
  check "exec without central logs: 412" "$(exec_status)" 412
  nomad job start -namespace flotila-system flotila-logs >/dev/null 2>&1 || echo "  (flotila-logs not started again: nomad job start failed)"
else
  echo "  central logs not running: exec fails closed"
  check "exec without central logs: 412" "$(exec_status)" 412
fi

if [ "$FAILED" = 0 ]; then echo "==> ok"; else echo "==> FAILED"; exit 1; fi
