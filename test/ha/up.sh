#!/usr/bin/env bash
# 3-node HA test cluster: each node = Nomad server + client + its own dockerd.
# n1, n2 are edge nodes. Ports on the host:
#   n1 Nomad API 24646, n1 edge https 28443, n2 edge https 29443
set -euo pipefail
cd "$(dirname "$0")"
ROOT=../..
NET=flotila-ha

echo "==> building images"
docker build -q -t flotila:dev "$ROOT" >/dev/null
docker build -q -t flotila-caddy:dev "$ROOT/deploy/caddy" >/dev/null
docker build -q -t flotila-ha-node -f Dockerfile.node . >/dev/null

echo "==> preloading workload images"
mkdir -p .images
for img in flotila:dev flotila-caddy:dev traefik/whoami:v1.10 postgres:17-alpine mysql:8.4 redis:7.4-alpine restic/restic:0.17.3; do
  f=".images/$(echo "$img" | tr '/:' '__').tar"
  # Cache pulled images; always refresh the ones built above.
  case "$img" in flotila:dev|flotila-caddy:dev) rm -f "$f" ;; esac
  [ -f "$f" ] && continue
  docker image inspect "$img" >/dev/null 2>&1 || docker pull -q "$img" >/dev/null
  docker save -o "$f" "$img"
done

docker network inspect $NET >/dev/null 2>&1 || docker network create --subnet 10.77.0.0/24 $NET >/dev/null
# Shared restic repository for backup/restore tests (stands in for S3):
# install with RESTIC_REPOSITORY=rest:http://10.77.0.50:8000/flotila
docker rm -f flotila-restic >/dev/null 2>&1
# Registry for git builds (install with FLOTILA_REGISTRY=10.77.0.52:5000/flotila FLOTILA_REGISTRY_INSECURE=true):
docker rm -f flotila-registry >/dev/null 2>&1
docker run -d --name flotila-registry --network $NET --ip 10.77.0.52 registry:2 >/dev/null
docker run -d --name flotila-restic --network $NET --ip 10.77.0.50 -e DISABLE_AUTHENTICATION=1 restic/rest-server:0.13.0 >/dev/null

start() { # name ip ports... ; extra nomad args in $EXTRA
  local name=$1 ip=$2; shift 2
  local pubs=()
  for p in "$@"; do pubs+=(-p "127.0.0.1:$p"); done
  docker run -d --privileged --cgroupns=host --name "$name" --hostname "$name" \
    --network $NET --ip "$ip" "${pubs[@]}" \
    -e NODE_NAME="$name" -e NOMAD_EXTRA_ARGS="${EXTRA:-}" \
    -v "$PWD/.images:/images:ro" flotila-ha-node >/dev/null
}
EXTRA="-meta flotila_edge=true" start n1 10.77.0.11 24646:4646 28443:443
EXTRA="-meta flotila_edge=true" start n2 10.77.0.12 25646:4646 29443:443
EXTRA="" start n3 10.77.0.13 26646:4646

echo "==> waiting for leader"
export NOMAD_ADDR=http://127.0.0.1:24646
for i in $(seq 1 90); do
  curl -sf $NOMAD_ADDR/v1/status/leader 2>/dev/null | grep -q 4647 && break; sleep 2
done
echo "==> ACL bootstrap"
nomad acl bootstrap -json > .bootstrap.json
echo "management token in test/ha/.bootstrap.json"
export NOMAD_TOKEN=$(python3 -c 'import json;print(json.load(open(".bootstrap.json"))["SecretID"])')
for i in $(seq 1 60); do
  [ "$(nomad node status -t '{{range .}}{{if eq .Status "ready"}}x{{end}}{{end}}' 2>/dev/null)" = "xxx" ] && break; sleep 2
done
nomad server members
nomad node status
