#!/bin/sh
set -e
# Clean up after a hard kill (simulated node crash).
rm -f /var/run/docker.pid /var/run/docker/containerd/containerd.pid
# The image selects legacy iptables; kernels without its tables (newer
# ones) need the nftables backend instead.
iptables-legacy -t nat -L >/dev/null 2>&1 || update-alternatives --set iptables /usr/sbin/iptables-nft >/dev/null
dockerd --insecure-registry 10.77.0.52:5000 >/var/log/dockerd.log 2>&1 &
consul agent -config-dir /etc/consul.d -node "$NODE_NAME" >/var/log/consul.log 2>&1 &
for i in $(seq 1 60); do docker info >/dev/null 2>&1 && break; sleep 1; done
# Preloaded images (docker save tarballs) shared read-only from the host.
for f in /images/*.tar; do [ -f "$f" ] && docker load -q -i "$f" >/dev/null; done
exec nomad agent -config /etc/nomad.d -node "$NODE_NAME" $NOMAD_EXTRA_ARGS
