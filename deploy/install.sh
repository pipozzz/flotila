#!/usr/bin/env sh
# One-time platform install. Run with a Nomad management token in NOMAD_TOKEN.
# Required env: FLOTILA_IMAGE, FLOTILA_TOKEN
# DNS-01 / wildcards: nomad var put nomad/jobs/flotila-edge ... (see jobs/edge.nomad.hcl)
# Optional: FLOTILA_DOMAIN (admin UI host), FLOTILA_REGISTRY (git builds),
#           EDGE_IMAGE (default: ghcr.io/pipozzz/flotila-caddy:<caddy/VERSION>,
#           the published build of deploy/caddy),
#           EDGE_STORAGE (override cert storage; default: local Consul agent),
#           ACME_EMAIL
# Optional (backups): RESTIC_REPOSITORY RESTIC_PASSWORD AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
set -eu
cd "$(dirname "$0")"

nomad namespace apply -description "flotila platform jobs" flotila-system

if nomad acl policy list >/dev/null 2>&1; then
  nomad acl policy apply -namespace default -job flotila \
    -description "flotila control plane" flotila-cp acl/flotila-cp.hcl
fi

nomad var put -force nomad/jobs/flotila FLOTILA_TOKEN="$FLOTILA_TOKEN" >/dev/null

if [ -n "${RESTIC_REPOSITORY:-}" ]; then
  nomad var put -force -namespace flotila-system nomad/jobs \
    RESTIC_REPOSITORY="$RESTIC_REPOSITORY" RESTIC_PASSWORD="$RESTIC_PASSWORD" \
    AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-}" AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-}" >/dev/null
  nomad var put -force -namespace flotila-system nomad/jobs/flotila-snapshot \
    NOMAD_ADDR="${NOMAD_ADDR:-http://127.0.0.1:4646}" NOMAD_TOKEN="${NOMAD_TOKEN:-}" >/dev/null
  nomad job run jobs/snapshot.nomad.hcl
fi

set --
[ -n "${EDGE_STORAGE:-}" ] && set -- "$@" STORAGE="$EDGE_STORAGE"
[ -n "${ACME_EMAIL:-}" ] && set -- "$@" ACME_EMAIL="$ACME_EMAIL"
# Merge into the edge variable: keep DNS tokens/zones already stored there.
if [ $# -gt 0 ]; then
  if cur=$(nomad var get -out json nomad/jobs/flotila-edge 2>/dev/null); then
    printf '%s' "$cur" | nomad var put -force -in json - "$@" >/dev/null
  else
    nomad var put nomad/jobs/flotila-edge "$@" >/dev/null
  fi
fi

# The edge image has its own version (caddy/VERSION), released when it changes.
EDGE_IMAGE=${EDGE_IMAGE:-ghcr.io/pipozzz/flotila-caddy:$(cat caddy/VERSION)}
nomad job run -detach -var "caddy_image=$EDGE_IMAGE" jobs/edge.nomad.hcl
nomad job run -detach -var "image=$FLOTILA_IMAGE" -var "domain=${FLOTILA_DOMAIN:-}" \
  -var "registry=${FLOTILA_REGISTRY:-}" -var "registry_insecure=${FLOTILA_REGISTRY_INSECURE:-false}" jobs/flotila.nomad.hcl
echo "flotila installed. Mark edge nodes with client meta flotila_edge=true."
echo "Metrics in the UI need \`telemetry { publish_allocation_metrics = true }\` on Nomad clients."
echo "Sign in with the API token (FLOTILA_TOKEN), then add users under Users."
