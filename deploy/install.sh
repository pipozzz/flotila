#!/usr/bin/env sh
# One-time platform install. Run with a Nomad management token in NOMAD_TOKEN.
# Required env: FLOTILA_IMAGE, FLOTILA_TOKEN (the root token: 32+ random characters;
#   the control plane refuses to start without one)
# DNS-01 / wildcards: nomad var put nomad/jobs/flotila-edge ... (see jobs/edge.nomad.hcl)
# Optional: FLOTILA_DOMAIN (admin UI host), FLOTILA_REGISTRY (git builds: your own registry),
#           REGISTRY_ADDRESS (IP:PORT, a private address of a node: flotila
#           installs its build registry there once it runs; bootstrap.sh sets
#           the first node's, port 5000; Docker on every node must list it in
#           insecure-registries),
#           EDGE_IMAGE (default: ghcr.io/pipozzz/flotila-caddy:<caddy/VERSION>,
#           the published build of deploy/caddy),
#           EDGE_STORAGE (override cert storage; default: local Consul agent),
#           EDGE_CONSUL_TOKEN (Consul ACLs: the edge's token for its certificates),
#           ACME_EMAIL, ACME_CA (e.g. Let's Encrypt staging; set and empty: the default CA)
# Optional (backups): RESTIC_REPOSITORY RESTIC_PASSWORD AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
#   AWS_DEFAULT_REGION; or SNAPSHOTS=1 when the repository is set in flotila already
#           SNAPSHOT_NOMAD_ADDR: how the snapshot job reaches Nomad (default NOMAD_ADDR;
#           unix:///secrets/api.sock = its task API socket, e.g. with a TLS-only API).
#           The snapshot job runs in the namespace flotila-ops (out of the control
#           plane's reach) with its workload identity: no management token is
#           stored (Nomad 2.0+). A snapshot job of an older install in
#           flotila-system, with its token variable, is moved there.
#           SNAPSHOT_RECIPIENT: an age public key (age1...): every snapshot is
#           encrypted to it before restic stores it (the backup repository's
#           password, which flotila holds, then does not open it). Default: the
#           installed job's recipient (bootstrap.sh makes a key pair); none:
#           snapshots are stored unencrypted (flotila's health checks warn).
# App autoscaling (Nomad Autoscaler + Prometheus, jobs/autoscaler.nomad.hcl):
#           on by default; APP_AUTOSCALING=false leaves it out. With NOMAD_CACERT
#           set, Prometheus scrapes the Nomad clients over HTTPS with that CA.
# Central logs (VictoriaLogs + a Vector collector on every node, jobs/logs.nomad.hcl
#           and jobs/log-collector.nomad.hcl): on by default; CENTRAL_LOGS=false
#           leaves them out. LOGS_RETENTION (default 7d), LOGS_MAX_DISK_MB (8000).
# Tracing (VictoriaTraces + an OpenTelemetry Collector on every node,
#           jobs/traces.nomad.hcl and jobs/trace-collector.nomad.hcl): off by
#           default; TRACING=true installs them (or the Components page later).
#           TRACES_RETENTION (default 7d), TRACES_MAX_DISK_MB (4000).
# Continuous profiling (Pyroscope, jobs/profiles.nomad.hcl): off by default;
#           PROFILING=true installs it (or the Components page later).
#           PROFILES_RETENTION (default 7d), PROFILES_MAX_DISK_MB (4000).
set -eu
cd "$(dirname "$0")"

nomad namespace apply -description "flotila platform jobs" flotila-system
# Jobs the control plane may see but not change (the Raft snapshot job).
nomad namespace apply -description "flotila operator jobs (the control plane cannot change them)" flotila-ops

acl=''
if nomad acl policy list >/dev/null 2>&1; then
  acl=1
  nomad acl policy apply -namespace default -job flotila \
    -description "flotila control plane" flotila-cp acl/flotila-cp.hcl
fi

# The root token: never empty (the control plane would not start), never in
# a command line (ps) but through a 0600 file; other items of the variable
# (metrics token, trusted proxies) are kept on a second run.
case ${FLOTILA_TOKEN:-} in
'' | *[[:space:]]*) echo "install.sh: FLOTILA_TOKEN must be set, without whitespace (32+ random characters)" >&2; exit 1 ;;
esac
tokfile=$(mktemp)
trap 'rm -f "$tokfile"' EXIT
printf '%s' "$FLOTILA_TOKEN" >"$tokfile"
if cur=$(nomad var get -out json nomad/jobs/flotila 2>/dev/null); then
  printf '%s' "$cur" | nomad var put -force -in json - FLOTILA_TOKEN=@"$tokfile" >/dev/null
else
  nomad var put nomad/jobs/flotila FLOTILA_TOKEN=@"$tokfile" >/dev/null
fi
rm -f "$tokfile"

if [ -n "${RESTIC_REPOSITORY:-}" ]; then
  set --
  [ -z "${AWS_DEFAULT_REGION:-}" ] || set -- AWS_DEFAULT_REGION="$AWS_DEFAULT_REGION"
  nomad var put -force -namespace flotila-system nomad/jobs \
    RESTIC_REPOSITORY="$RESTIC_REPOSITORY" RESTIC_PASSWORD="$RESTIC_PASSWORD" \
    AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-}" AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-}" "$@" >/dev/null
fi
# SNAPSHOTS=1: the repository is in the cluster already (set in flotila's
# UI): install the snapshot job without writing it.
install_snapshots() {
  # Its workload identity may save snapshots (Nomad 2.0+). Older Nomad
  # needs a management token for that: kept in flotila-ops, which the
  # control plane cannot read.
  if [ -n "$acl" ]; then
    # restic reads the repository's settings in flotila-system.
    nomad acl policy apply -namespace flotila-ops -job flotila-snapshot -group snapshot -task restic \
      -description "flotila Raft snapshots: the backup repository" flotila-snapshot-repo acl/flotila-snapshot-repo.hcl
    if out=$(nomad acl policy apply -namespace flotila-ops -job flotila-snapshot -group snapshot -task save \
      -description "flotila Raft snapshots: save" flotila-snapshot acl/flotila-snapshot.hcl 2>&1); then
      nomad var purge -namespace flotila-ops nomad/jobs/flotila-snapshot >/dev/null 2>&1 || true
    else
      case $out in
      *snapshot-save*) ;;
      *) printf '%s\n' "$out" >&2; exit 1 ;;
      esac
      echo "install.sh: Nomad before 2.0 saves snapshots only with a management token: the snapshot job keeps one in flotila-ops (upgrade Nomad to drop it)" >&2
      tokfile=$(mktemp)
      printf '%s' "${NOMAD_TOKEN:-}" >"$tokfile"
      nomad var put -force -namespace flotila-ops nomad/jobs/flotila-snapshot NOMAD_TOKEN=@"$tokfile" >/dev/null
      rm -f "$tokfile"
    fi
  fi
  # The recipient: given, else the installed job's (a re-run keeps it).
  rcpt=${SNAPSHOT_RECIPIENT:-}
  [ -n "$rcpt" ] || rcpt=$(nomad job inspect -namespace flotila-ops -t '{{ index .Meta "flotila.recipient" }}' flotila-snapshot 2>/dev/null) || rcpt=''
  case $rcpt in
  '' | '<no value>') rcpt='' ;;
  age1*) printf '%s\n' "$rcpt" | grep -Eqx 'age1[02-9ac-hj-np-z]{58}' || { echo "install.sh: SNAPSHOT_RECIPIENT is not an age public key: $rcpt" >&2; exit 1; } ;;
  *) echo "install.sh: SNAPSHOT_RECIPIENT is not an age public key (age1...): $rcpt" >&2; exit 1 ;;
  esac
  [ -n "$rcpt" ] || echo "install.sh: Raft snapshots are stored unencrypted (they hold Nomad's ACL tokens): set SNAPSHOT_RECIPIENT, or run bootstrap.sh, which makes a key pair" >&2
  nomad job run -detach -var "nomad_addr=${SNAPSHOT_NOMAD_ADDR:-${NOMAD_ADDR:-http://127.0.0.1:4646}}" \
    -var "recipient=$rcpt" -var "flotila_image=$FLOTILA_IMAGE" jobs/snapshot.nomad.hcl >/dev/null
}
# Releases before 0.28 ran the snapshot job in flotila-system with a
# management token in its variable there, in the control plane's reach:
# moved to flotila-ops, the old job and its token removed.
legacy_snapshots=''
# (job names match by prefix: compare, flotila-snapshots-* are other jobs)
if [ "$(nomad job inspect -namespace flotila-system -t '{{.ID}}' flotila-snapshot 2>/dev/null)" = flotila-snapshot ] ||
  nomad var get -namespace flotila-system nomad/jobs/flotila-snapshot >/dev/null 2>&1; then
  legacy_snapshots=1
fi
if [ -n "${RESTIC_REPOSITORY:-}" ] || [ "${SNAPSHOTS:-}" = 1 ] || [ -n "$legacy_snapshots" ]; then
  install_snapshots
fi
if [ -n "$legacy_snapshots" ]; then
  # Stopped first, then purged (like flotila's purgeJob).
  if [ "$(nomad job inspect -namespace flotila-system -t '{{.ID}}' flotila-snapshot 2>/dev/null)" = flotila-snapshot ]; then
    nomad job stop -namespace flotila-system flotila-snapshot >/dev/null 2>&1 || true
    nomad job stop -purge -namespace flotila-system flotila-snapshot >/dev/null 2>&1 || true
  fi
  nomad var purge -namespace flotila-system nomad/jobs/flotila-snapshot >/dev/null 2>&1 || true
  echo "install.sh: moved the Raft snapshot job to flotila-ops; it no longer keeps a management token in flotila-system" >&2
fi

set --
[ -n "${EDGE_STORAGE:-}" ] && set -- "$@" STORAGE="$EDGE_STORAGE"
[ -n "${ACME_EMAIL:-}" ] && set -- "$@" ACME_EMAIL="$ACME_EMAIL"
[ -n "${ACME_CA:-}" ] && set -- "$@" ACME_CA="$ACME_CA"
[ -n "${EDGE_CONSUL_TOKEN:-}" ] && set -- "$@" CONSUL_HTTP_TOKEN="$EDGE_CONSUL_TOKEN"
# Merge into the edge variable: keep DNS tokens/zones already stored there.
# ACME_CA set but empty: back to the default CA.
drop=''
[ -n "${ACME_CA+x}" ] && [ -z "$ACME_CA" ] && drop=1
if [ $# -gt 0 ] || [ -n "$drop" ]; then
  if cur=$(nomad var get -out json nomad/jobs/flotila-edge 2>/dev/null); then
    # needs jq only to drop a key
    [ -z "$drop" ] || cur=$(printf '%s' "$cur" | jq 'del(.Items.ACME_CA)')
    printf '%s' "$cur" | nomad var put -force -in json - "$@" >/dev/null
  elif [ $# -gt 0 ]; then
    nomad var put nomad/jobs/flotila-edge "$@" >/dev/null
  fi
fi

# The build registry: flotila generates its logins and installs the job
# (jobs/registry.nomad.hcl) once it runs. A record that exists keeps its
# logins; a moved address is installed again.
if [ -n "${REGISTRY_ADDRESS:-}" ] && [ -z "${FLOTILA_REGISTRY:-}" ]; then
  if cur=$(nomad var get -out json flotila/registry/managed 2>/dev/null); then
    rec=$(printf '%s' "$cur" | jq -r '.Items.registry')
    have=$(printf '%s' "$rec" | jq -r '.address // empty')
    if [ -n "$have" ] && [ "$have" != "$REGISTRY_ADDRESS" ]; then
      # The logins through stdin, not in the arguments (ps).
      printf '%s' "$rec" | jq -c --arg a "$REGISTRY_ADDRESS" '.address = $a | .install = true' |
        jq -R '{Path: "flotila/registry/managed", Items: {registry: .}}' |
        nomad var put -force -in json - >/dev/null
    fi
  else
    nomad var put flotila/registry/managed registry="{\"address\":\"$REGISTRY_ADDRESS\",\"install\":true}" >/dev/null
  fi
fi

# run_kept KEY FILE [-var NAME=VALUE...]: runs a platform job with the
# settings saved for it in the UI (Components, the Edge page's country
# database) on top: an upgrade would otherwise put the defaults back. Images
# follow the release.
run_kept() {
  key=$1 file=$2
  shift 2
  if st=$(nomad var get -out json "flotila/components/$key" 2>/dev/null); then
    st=$(printf '%s' "$st" | jq -r '.Items.settings // "{}"')
    geo=$(printf '%s' "$st" | jq -r '.values.geo_db_url // empty')
    if [ -n "$geo" ] && ! curl -fsL -r 0-0 --max-time 60 "$geo" >/dev/null 2>&1; then
      # The edge downloads it when it starts: without the file no site runs.
      echo "install.sh: the country database $geo cannot be downloaded; the edge runs without it (Edge page, Country database)" >&2
      st=$(printf '%s' "$st" | jq -c 'del(.values.geo_db_url, .values.geo_db_sha256)')
    fi
    for k in $(printf '%s' "$st" | jq -r '(.defaults // {}) as $d | .values // {} | to_entries[]
        | select((.key | test("image$") | not) and .value != "" and .value != $d[.key]) | .key'); do
      grep -q "^variable \"$k\"" "$file" || continue
      set -- "$@" -var "$k=$(printf '%s' "$st" | jq -r --arg k "$k" '.values[$k]')"
    done
  fi
  nomad job run -detach "$@" "$file"
}

if [ "${APP_AUTOSCALING:-true}" != false ]; then
  [ -z "$acl" ] || nomad acl policy apply -namespace flotila-system -job flotila-autoscaler \
    -description "flotila app autoscaling" flotila-autoscaler acl/flotila-autoscaler.hcl
  if [ -n "${NOMAD_CACERT:-}" ]; then
    nomad var put -force -namespace flotila-system nomad/jobs/flotila-autoscaler \
      NOMAD_CA="$(cat "$NOMAD_CACERT")" >/dev/null
  fi
  run_kept autoscaler jobs/autoscaler.nomad.hcl >/dev/null
fi

if [ "${CENTRAL_LOGS:-true}" != false ]; then
  run_kept logs jobs/logs.nomad.hcl -var "retention=${LOGS_RETENTION:-7d}" -var "max_disk_mb=${LOGS_MAX_DISK_MB:-8000}" >/dev/null
  nomad job run -detach jobs/log-collector.nomad.hcl >/dev/null
fi

if [ "${TRACING:-false}" = true ]; then
  run_kept traces jobs/traces.nomad.hcl -var "retention=${TRACES_RETENTION:-7d}" -var "max_disk_mb=${TRACES_MAX_DISK_MB:-4000}" >/dev/null
  nomad job run -detach jobs/trace-collector.nomad.hcl >/dev/null
fi

if [ "${PROFILING:-false}" = true ]; then
  run_kept profiles jobs/profiles.nomad.hcl -var "retention=${PROFILES_RETENTION:-7d}" -var "max_disk_mb=${PROFILES_MAX_DISK_MB:-4000}" >/dev/null
fi

# The edge image has its own version (caddy/VERSION), released when it changes.
EDGE_IMAGE=${EDGE_IMAGE:-ghcr.io/pipozzz/flotila-caddy:$(cat caddy/VERSION)}
run_kept edge jobs/edge.nomad.hcl -var "caddy_image=$EDGE_IMAGE"
nomad job run -detach -var "image=$FLOTILA_IMAGE" -var "domain=${FLOTILA_DOMAIN:-}" \
  -var "registry=${FLOTILA_REGISTRY:-}" -var "registry_insecure=${FLOTILA_REGISTRY_INSECURE:-false}" jobs/flotila.nomad.hcl
# A database can only run where its data is: let Nomad move apps out of its
# way. Set once, so turning it off by hand lasts.
if ! nomad var get flotila/preemption >/dev/null 2>&1; then
  if nomad operator scheduler set-config -preempt-service-scheduler=true >/dev/null; then
    nomad var put flotila/preemption set=true >/dev/null
  else
    echo "install.sh: could not turn on preemption for service jobs; databases may wait for room (docs: /guide/placement#databases-come-first)" >&2
  fi
fi
echo "flotila installed. Mark edge nodes with client meta flotila_edge=true."
echo "Metrics in the UI, app autoscaling and alerts need \`telemetry { publish_allocation_metrics = true, publish_node_metrics = true, prometheus_metrics = true }\` on Nomad agents."
echo "Sign in with the API token (FLOTILA_TOKEN), then add users under Users."
