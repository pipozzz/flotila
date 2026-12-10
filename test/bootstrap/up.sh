#!/usr/bin/env bash
# Bare "VPS" containers for testing deploy/bootstrap.sh: privileged Debian
# with systemd and nothing else. bootstrap.sh installs Docker, Nomad, Consul
# and flotila inside them, exactly as on a real server.
#   test/bootstrap/up.sh            n1 (first node) + n2, n3 (join as servers) + n4 (client)
#   NODES=1 test/bootstrap/up.sh    only n1
#   BASE=ubuntu:24.04 test/bootstrap/up.sh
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
  docker exec "$n" sh /root/flotila/deploy/bootstrap.sh --src /root/flotila --image $REG/flotila:$TAG --edge-image $REG/flotila-caddy:$TAG "$@"
}

start n1 10.88.0.11
sleep 3
run n1 --domain admin.bs.localhost --email ops@example.com --cpu-total-compute 4000
out=$(docker exec n1 sh /root/flotila/deploy/bootstrap.sh --join-command)
keys=$(printf '%s\n' "$out" | sed -n "s/.*--keys '\([^']*\)'.*/\1/p")
intro=$(printf '%s\n' "$out" | sed -n "s/.*--intro-token '\([^']*\)'.*/\1/p")
join=(--join 10.88.0.11 --keys "$keys" --intro-token "$intro")
for i in $(seq 2 "$NODES"); do
  start "n$i" "10.88.0.1$i"
  sleep 3
  role=--server
  [ "$i" -ge 4 ] && role=--client
  run "n$i" "${join[@]}" "$role" --image $REG/flotila:$TAG --cpu-total-compute 4000
done

tok=$(docker exec n1 cat /etc/flotila/nomad-management.token)
echo
docker exec -e NOMAD_TOKEN="$tok" n1 nomad server members
docker exec -e NOMAD_TOKEN="$tok" n1 nomad node status
echo "shell on a node: docker exec -it n1 bash (NOMAD_TOKEN in /etc/flotila/nomad-management.token)"
