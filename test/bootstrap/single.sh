#!/usr/bin/env bash
# Single-node bootstrap (one VPS with only a public IPv4): a bare node on a
# network with a public-looking subnet (198.51.100.0/24, TEST-NET-2: not
# RFC 1918), so bootstrap.sh finds no private address and runs it as a
# single node on the dummy interface flotila0 (10.250.0.1).
#   test/bootstrap/single.sh
# Checks: preflight alone (--preflight) passes and installs nothing; a busy
# port 80 and a too large logs store fail the preflight with their fix; the
# install picks single-node mode by itself; nothing but 80/443 (and the
# edge's TCP range) listens beyond the host; the edge answers https; the
# summary prints the health checks and what is still to set up; a re-run
# changes nothing; --join-command explains why it cannot; a restart brings
# flotila0 and flotila back; attached to a private network and re-run with
# --private-ip, the node leaves single-node mode and prints a join command.
# Needs the host's dummy kernel module (ip link add type dummy). On a host
# with little free disk: LOGS_MAX_DISK_MB=1000 test/bootstrap/single.sh.
set -euo pipefail
cd "$(dirname "$0")"
ROOT=../..
NET=flotila-bs PUB=flotila-bs-pub
TAG=0.0.0-test
REG=127.0.0.1:5000/pipozzz
N=bs1 IP=198.51.100.11 PRIVIP=10.88.0.21

echo "==> building images"
docker build -q --build-arg VERSION=v$TAG -t flotila:bs "$ROOT" >/dev/null
docker build -q -t flotila-caddy:bs "$ROOT/deploy/caddy" >/dev/null
docker build -q --build-arg BASE="${BASE:-debian:bookworm}" -t flotila-bs-node -f Dockerfile.node . >/dev/null

# The local registry sits on both networks; the node reaches it through its
# socat unit (127.0.0.1:5000), pointed at the registry's public-side address.
docker network inspect $NET >/dev/null 2>&1 || docker network create --subnet 10.88.0.0/24 $NET >/dev/null
docker network inspect $PUB >/dev/null 2>&1 || docker network create --subnet 198.51.100.0/24 $PUB >/dev/null
docker rm -f flotila-bs-registry >/dev/null 2>&1 || true
docker run -d --name flotila-bs-registry --network $NET --ip 10.88.0.50 -p 127.0.0.1:35000:5000 registry:2 >/dev/null
docker network connect --ip 198.51.100.50 $PUB flotila-bs-registry
for _ in $(seq 30); do curl -sf http://127.0.0.1:35000/v2/ >/dev/null && break; sleep 1; done
for img in flotila flotila-caddy; do
  docker tag $img:bs 127.0.0.1:35000/pipozzz/$img:$TAG
  docker push -q 127.0.0.1:35000/pipozzz/$img:$TAG >/dev/null
done

docker rm -f -v $N >/dev/null 2>&1 || true
docker run -d --privileged --cgroupns=host --name $N --hostname $N \
  --network $PUB --ip $IP --tmpfs /run --tmpfs /run/lock \
  -v /var/lib/docker -v /var/lib/containerd \
  -v "$(cd "$ROOT" && pwd):/root/flotila:ro" flotila-bs-node >/dev/null
sleep 3
docker exec $N sh -c 'sed -i s/10.88.0.50/198.51.100.50/ /etc/systemd/system/regfwd.service && systemctl daemon-reload && systemctl restart regfwd'

fail=0
check() { # name got want
  if [ "$2" = "$3" ]; then echo "  ok    $1: $2"; else echo "  FAIL  $1: $2 (want $3)"; fail=1; fi
}
bs() { # bootstrap.sh on the node with the local images; output in $OUT, exit code in $RC
  RC=0
  OUT=$(docker exec ${LOGS_MAX_DISK_MB:+-e LOGS_MAX_DISK_MB=$LOGS_MAX_DISK_MB} "$@" $N sh /root/flotila/deploy/bootstrap.sh --src /root/flotila \
    --image $REG/flotila:$TAG --edge-image $REG/flotila-caddy:$TAG ${ARGS[@]+"${ARGS[@]}"} 2>&1) || RC=$?
}
first=(--domain admin.bs.localhost --email ops@example.com --acme-staging --cpu-total-compute 4000)
has() { printf '%s\n' "$OUT" | grep -qF -- "$1" && echo yes || echo no; }
until_ok() { # seconds description cmd...
  local t=$1 d=$2; shift 2
  for _ in $(seq $((t / 5))); do "$@" >/dev/null 2>&1 && return 0; sleep 5; done
  echo "timeout: $d" >&2; return 1
}

echo "==> preflight alone"
ARGS=("${first[@]}" --preflight); bs
printf '%s\n' "$OUT" | sed -n '/preflight/,$p'
check "--preflight exit code" $RC 0
check "single-node detected" "$(has 'single node (Nomad and Consul on 10.250.0.1')" yes
check "DNS of the domain only warns" "$(has 'warn  DNS: admin.bs.localhost')" yes
check "nothing installed" "$(docker exec $N sh -c 'command -v nomad || command -v dockerd || echo none')" none
check "no state written" "$(docker exec $N sh -c 'test -f /etc/flotila/node.env && echo yes || echo no')" no

echo "==> preflight failures"
docker exec -d $N socat TCP-LISTEN:80,fork,reuseaddr EXEC:/bin/true
sleep 1
ARGS=("${first[@]}" --preflight); bs
check "busy port 80 fails" "$RC:$(has 'FAIL  ports 80/443 are in use')" 1:yes
check "names the process" "$(has '(socat)')" yes
docker exec $N pkill socat || true
ARGS=("${first[@]}" --preflight); bs -e LOGS_MAX_DISK_MB=9999999
check "huge logs store fails on disk" "$RC:$(has 'FAIL  disk:')" 1:yes
check "with the fix" "$(has 'LOGS_MAX_DISK_MB=2000')" yes

echo "==> install (no --private-ip, no --single-node)"
start=$(date +%s)
ARGS=("${first[@]}"); bs
printf '%s\n' "$OUT" | grep -E '^(==>|bootstrap:|warning)' || true
echo "  bootstrap.sh: $(($(date +%s) - start)) s, exit $RC"
check "install exit code" $RC 0
printf '%s\n' "$OUT" | sed -n '/^flotila is installed/,$p'
check "mode in node.env" "$(docker exec $N sh -c '. /etc/flotila/node.env; echo "$SINGLE $PRIV $IFACE"')" "1 10.250.0.1 flotila0"
check "flotila0" "$(docker exec $N ip -o -4 addr show dev flotila0 | awk '{print $4}')" 10.250.0.1/32
check "reserved block" "$(docker exec $N grep -c 'reserved {' /etc/nomad.d/nomad.hcl)" 1
check "summary: URL" "$(has 'Open      https://admin.bs.localhost')" yes
check "summary: sign in" "$(has 'sudo cat /etc/flotila/flotila-token')" yes
check "summary: health" "$(has 'Health (flotila doctor):')" yes
check "summary: raft expected" "$(has '(expected with one server)')" yes
check "summary: backups missing" "$(has '!!  NO BACKUPS  !!')" yes
check "summary: alerts missing" "$(has '- Alerts')" yes
check "no join command printed" "$(has '--join-token')" no

echo "==> listeners beyond the host"
# Everything not on loopback or 10.250.0.1 must be the edge (80, 443,
# 10000-10999) or sshd (absent here).
open=$(docker exec $N ss -Hltun | awk '{ a = $5; p = a; sub(/.*:/, "", p); h = a; sub(/:[^:]*$/, "", h)
  if (h ~ /^(127\.|\[::1\]|10\.250\.0\.1$)/) next
  if (p == 80 || p == 443 || (p >= 10000 && p <= 10999)) next
  print a }' | sort -u | tr '\n' ' ')
check "other public listeners" "${open:-none}" none
check "Nomad on the dummy address" "$(docker exec $N ss -Hltn 'sport = :4646' | awk '{print $4}' | sort | tr '\n' ' ')" "10.250.0.1:4646 127.0.0.1:4646 "

echo "==> edge"
edge() { [ "$(docker exec $N curl -sk -o /dev/null -w '%{http_code}' --resolve admin.bs.localhost:443:$IP https://admin.bs.localhost/healthz)" = 200 ]; }
until_ok 300 "edge https" edge && check "edge https /healthz" 200 200 || check "edge https /healthz" timeout 200

echo "==> re-run without flags"
ARGS=(); bs
check "re-run exit code" $RC 0
check "agents not restarted" "$(has '(re)starting')" no

echo "==> --join-command"
RC=0; OUT=$(docker exec $N sh /root/flotila/deploy/bootstrap.sh --join-command 2>&1) || RC=$?
check "refused with the way out" "$RC:$(has '--private-ip')" 1:yes

echo "==> restart of the server"
docker restart $N >/dev/null
flotila_up() { docker exec $N sh -c 'curl -sf "http://127.0.0.1:8500/v1/health/service/flotila?passing" | jq -e "length > 0"'; }
dummy() { [ "$(docker exec $N ip -o -4 addr show dev flotila0 | awk '{print $4}')" = 10.250.0.1/32 ]; }
until_ok 120 "flotila0 after the restart" dummy || true
until_ok 300 "flotila after the restart" flotila_up || true
check "flotila0 after the restart" "$(docker exec $N ip -o -4 addr show dev flotila0 | awk '{print $4}')" 10.250.0.1/32
check "loopback registry after reloads" "$(docker exec $N docker info --format '{{json .RegistryConfig.InsecureRegistryCIDRs}}' | grep -c '127.0.0.0/8')" 1
check "flotila after the restart" "$(flotila_up >/dev/null 2>&1 && echo up || echo down)" up

echo "==> growing: a private network, --private-ip"
docker network connect --ip $PRIVIP $NET $N
ARGS=(--private-ip "$PRIVIP"); bs
check "re-run with --private-ip" $RC 0
check "mode in node.env" "$(docker exec $N sh -c '. /etc/flotila/node.env; echo "${SINGLE:-multi} $PRIV"')" "multi $PRIVIP"
leader() { # the Nomad server advertises the private address and has a leader
  docker exec $N sh -c 'curl -sf --cacert /etc/nomad.d/tls/ca.pem -H "X-Nomad-Token: $(cat /etc/flotila/nomad-management.token)" https://127.0.0.1:4646/v1/status/leader' |
    grep -q "\"$PRIVIP:4647\""
}
until_ok 120 "Nomad server on $PRIVIP" leader && check "Nomad server moved" yes yes || check "Nomad server moved" no yes
until_ok 300 "flotila on the private network" flotila_up && check "flotila healthy" yes yes || check "flotila healthy" no yes
RC=0; OUT=$(docker exec $N sh /root/flotila/deploy/bootstrap.sh --join-command 2>&1) || RC=$?
check "join command" "$RC:$(has "--join $PRIVIP")" 0:yes

exit $fail
