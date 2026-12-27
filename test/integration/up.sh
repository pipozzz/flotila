#!/usr/bin/env bash
# Start a throwaway single-node Consul + Nomad (dev mode, docker driver) on
# ports that do not clash with a real cluster: Nomad 34646, Consul 18500.
# State lives in test/integration/.run; down.sh removes it.
# SUDO=sudo runs Nomad as root (Linux CI: host volumes with a uid need chown).
set -euo pipefail
cd "$(dirname "$0")"
RUN=$PWD/.run
mkdir -p "$RUN"

if ! curl -sf http://127.0.0.1:18500/v1/status/leader >/dev/null 2>&1; then
  consul agent -dev -bind 127.0.0.1 -client 127.0.0.1 -node it \
    -http-port 18500 -dns-port 18600 -grpc-port 18502 -server-port 18300 \
    -serf-lan-port 18301 -serf-wan-port 18302 -hcl 'ports { grpc_tls = 18503 }' >"$RUN/consul.log" 2>&1 &
  echo $! >"$RUN/consul.pid"
fi
for i in $(seq 30); do
  curl -sf http://127.0.0.1:18500/v1/status/leader 2>/dev/null | grep -q : && break
  sleep 1
done

IFACE_LINE=
[ -z "${FLOTILA_IT_IFACE:-}" ] || IFACE_LINE="network_interface = \"$FLOTILA_IT_IFACE\""
# The flotila-alias host volume plugin, as bootstrap.sh installs it: volume
# backups, restores and volume usage claim aliases instead of binding host
# paths (render/volumealias.go).
mkdir -p "$RUN/hvplugins"
sed -n "/^cat >\"\$tmp\" <<'PLUGIN'$/,/^PLUGIN$/p" "$(dirname "$0")/../../deploy/bootstrap.sh" | sed '1d;$d' >"$RUN/hvplugins/flotila-alias"
chmod 0755 "$RUN/hvplugins/flotila-alias"
grep -q DHV_OPERATION "$RUN/hvplugins/flotila-alias" || { echo "up.sh: no flotila-alias plugin in bootstrap.sh" >&2; exit 1; }
cat >"$RUN/nomad.hcl" <<HCL
data_dir  = "$RUN/nomad"
bind_addr = "127.0.0.1"
ports {
  http = 34646
  rpc  = 34647
  serf = 34648
}
consul {
  address = "127.0.0.1:18500"
}
client {
  host_volumes_dir = "$RUN/volumes"
  host_volume_plugin_dir = "$RUN/hvplugins"
  # Allocations get 127.0.0.1, which one container cannot reach in another;
  # FLOTILA_IT_IFACE=docker0 gives them the bridge's address instead (the
  # Postgres replicas and the restic drills need that).
  $IFACE_LINE
  # macOS reports almost no CPU to Nomad; pin it so jobs fit anywhere.
  cpu_total_compute = 8000
  # No cloud metadata lookups: on CI runners the AWS one can time out,
  # and Nomad then refuses to start.
  options {
    "fingerprint.denylist" = "env_aws,env_gce,env_azure,env_digitalocean"
  }
}
plugin "docker" {
  config {
    volumes { enabled = true }
    # The host's Docker may run another Nomad's containers (a dev cluster):
    # never remove containers this agent did not start.
    gc {
      dangling_containers { enabled = false }
    }
    extra_labels = ["job_name", "task_group_name", "task_name", "namespace", "node_name"]
  }
}
telemetry {
  publish_allocation_metrics = true
  publish_node_metrics       = true
  prometheus_metrics         = true
}
HCL
# Docker Desktop (macOS) sees new folders under a fresh bind-mount parent only
# after a delay, and the first database container then fails ("bind source
# path does not exist"). Mounting the parent once up front avoids that.
mkdir -p "$RUN/volumes"
if [ "$(uname)" = Darwin ]; then
  docker run --rm -v "$RUN/volumes:/v" alpine:3 true >/dev/null 2>&1 || true
fi
if ! curl -sf http://127.0.0.1:34646/v1/status/leader >/dev/null 2>&1; then
  # Nomad's ports are in Linux's ephemeral range: keep outgoing connections
  # off them, or one that got the port first stops Nomad from starting.
  reserved=/proc/sys/net/ipv4/ip_local_reserved_ports
  if [ -n "${SUDO:-}" ] && [ -r "$reserved" ]; then
    old=$(cat "$reserved")
    $SUDO sysctl -qw "net.ipv4.ip_local_reserved_ports=${old:+$old,}34646-34648" ||
      echo "up.sh: could not reserve ports 34646-34648" >&2
  fi
  ${SUDO:-} nomad agent -dev -config "$RUN/nomad.hcl" >"$RUN/nomad.log" 2>&1 &
fi

for i in $(seq 60); do
  # Ready = the node is up and has fingerprinted Consul (services need it).
  node=$(curl -sf http://127.0.0.1:34646/v1/nodes 2>/dev/null | python3 -c 'import json,sys; n=json.load(sys.stdin); print(n[0]["ID"] if n and n[0]["Status"]=="ready" else "")' 2>/dev/null || true)
  if [ -n "$node" ] && curl -sf "http://127.0.0.1:34646/v1/node/$node" | grep -q '"consul.version"'; then
    echo "nomad ready: http://127.0.0.1:34646"
    exit 0
  fi
  sleep 1
done
echo "nomad did not become ready; see $RUN/nomad.log" >&2
exit 1
