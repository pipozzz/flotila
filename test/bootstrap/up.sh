#!/usr/bin/env bash
# Bare "VPS" containers for testing deploy/bootstrap.sh: privileged Debian
# with systemd and nothing else. bootstrap.sh installs Docker, Nomad, Consul
# and flotila inside them, exactly as on a real server.
#   test/bootstrap/up.sh            bs1 (first node) + bs2, bs3 (join as servers) + bs4 (client)
#   NODES=1 test/bootstrap/up.sh    only bs1
# (bs*, not n*: test/ha uses n1..n3.)
#   BASE=ubuntu:24.04 test/bootstrap/up.sh
#   RESTORE=latest RESTIC_REPOSITORY=... RESTIC_PASSWORD=... test/bootstrap/up.sh
#   RELEASE=0.23.0 test/bootstrap/up.sh   that release's bootstrap.sh and images
#                                   (from flotila.dev and GHCR; upgrade-release.sh)
#                                   first node restores the latest Nomad snapshot (dr.sh)
# No release needed: the checkout is mounted at /root/flotila (--src), and
# flotila and flotila-caddy are built from it and pushed to a local registry
# (10.88.0.50:5000), which each node sees as 127.0.0.1:5000 (Docker allows
# plain HTTP there).
set -euo pipefail
cd "$(dirname "$0")"
ROOT=../..
NET=flotila-bs
NODES=${NODES:-4}
TAG=0.0.0-test
REG=127.0.0.1:5000/pipozzz

echo "==> building images"
docker build -q --build-arg VERSION=v$TAG -t flotila:bs "$ROOT" >/dev/null
docker build -q -t flotila-caddy:bs "$ROOT/deploy/caddy" >/dev/null
docker build -q --build-arg BASE="${BASE:-debian:bookworm}" -t flotila-bs-node -f Dockerfile.node . >/dev/null

docker network inspect $NET >/dev/null 2>&1 || docker network create --subnet 10.88.0.0/24 $NET >/dev/null
docker rm -f flotila-bs-registry >/dev/null 2>&1 || true
docker run -d --name flotila-bs-registry --network $NET --ip 10.88.0.50 -p 127.0.0.1:35000:5000 registry:2 >/dev/null
for i in $(seq 30); do curl -sf http://127.0.0.1:35000/v2/ >/dev/null && break; sleep 1; done
for img in flotila flotila-caddy; do
  docker tag $img:bs 127.0.0.1:35000/pipozzz/$img:$TAG
  docker push -q 127.0.0.1:35000/pipozzz/$img:$TAG >/dev/null
done

start() { # name ip
  docker rm -f -v "$1" >/dev/null 2>&1 || true
  docker run -d --privileged --cgroupns=host --name "$1" --hostname "$1" \
    --network $NET --ip "$2" --tmpfs /run --tmpfs /run/lock \
    -v /var/lib/docker -v /var/lib/containerd \
    -v "$(cd "$ROOT" && pwd):/root/flotila:ro" flotila-bs-node >/dev/null
}
run() { # node args...
  local n=$1; shift
  echo "==> $n: bootstrap.sh $*"
  # Backups: RESTIC_REPOSITORY/RESTIC_PASSWORD from the caller (dr.sh).
  local bk=()
  [ "$n" != bs1 ] || [ -z "${RESTIC_REPOSITORY:-}" ] || bk=(-e RESTIC_REPOSITORY -e RESTIC_PASSWORD)
  # Older Nomad/Consul to upgrade from (upgrade.sh): NOMAD_VERSION/CONSUL_VERSION.
  [ -z "${NOMAD_VERSION:-}" ] || bk+=(-e NOMAD_VERSION)
  [ -z "${CONSUL_VERSION:-}" ] || bk+=(-e CONSUL_VERSION)
  # A host with little free disk: LOGS_MAX_DISK_MB=1000 up.sh (preflight).
  [ -z "${LOGS_MAX_DISK_MB:-}" ] || bk+=(-e LOGS_MAX_DISK_MB)
  if [ -n "${RELEASE:-}" ]; then
    docker exec "$n" sh -c "[ -s /root/bs-release.sh ] || curl -fsSL https://flotila.dev/v$RELEASE/bootstrap.sh -o /root/bs-release.sh"
    docker exec ${bk[@]+"${bk[@]}"} "$n" sh /root/bs-release.sh "$@"
    return
  fi
  docker exec ${bk[@]+"${bk[@]}"} "$n" sh /root/flotila/deploy/bootstrap.sh --src /root/flotila --image $REG/flotila:$TAG --edge-image $REG/flotila-caddy:$TAG "$@"
}
# The checkout's images, or nothing extra for a release (it pins its own).
img=(--image "$REG/flotila:$TAG")
[ -z "${RELEASE:-}" ] || img=()

start bs1 10.88.0.11
sleep 3
# BS1_ARGS: more flags for the first node (fresh.sh: --admin-allow private).
# shellcheck disable=SC2086
run bs1 --domain admin.bs.localhost --email ops@example.com --acme-staging --cpu-total-compute 4000 ${RESTORE:+--restore "$RESTORE"} ${RELEASE:+--version "$RELEASE"} ${BS1_ARGS:-}
script=/root/flotila/deploy/bootstrap.sh
[ -z "${RELEASE:-}" ] || script=/root/bs-release.sh
out=$(docker exec bs1 sh $script --join-command)
jtok=$(printf '%s\n' "$out" | sed -n 's/.*--join-token \([0-9a-f-]*\).*/\1/p')
pin=$(printf '%s\n' "$out" | sed -n "s/.*--pin '\([^']*\)'.*/\1/p")
join=(--join 10.88.0.11 --join-token "$jtok" --pin "$pin")
for ((i = 2; i <= NODES; i++)); do # not seq: BSD seq 2 1 counts down
  start "bs$i" "10.88.0.1$i"
  sleep 3
  role=--server
  [ "$i" -ge 4 ] && role=--client
  run "bs$i" "${join[@]}" "$role" ${img[@]+"${img[@]}"} --cpu-total-compute 4000
done

echo
nomad_on() { # node args...: Nomad CLI on a node (HTTPS, management token)
  local n=$1; shift
  docker exec "$n" sh -c '. /etc/profile.d/flotila-nomad.sh; NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token) nomad "$@"' nomad "$@"
}
nomad_on bs1 server members
nomad_on bs1 node status
echo "shell on a node: docker exec -it bs1 bash -l (NOMAD_TOKEN in /etc/flotila/nomad-management.token)"
