#!/usr/bin/env bash
# deploy/storage-server.sh on a bare machine: everything the join command
# does until Postgres runs under Patroni. The cluster is a Consul server and
# canned answers for Nomad's API; no other test/bootstrap script is needed.
#   BASE=ubuntu:24.04 test/bootstrap/storage.sh      KEEP=1 leaves it running
set -euo pipefail
cd "$(dirname "$0")"
NET=flotila-bss CONSUL=10.89.7.2 SRV=10.89.7.3
D=$(mktemp -d "${TMPDIR:-/tmp}/flotila-bss.XXXXXX")
down() { docker rm -f -v bss-consul bss1 >/dev/null 2>&1 || true; docker network rm $NET >/dev/null 2>&1 || true; }
trap '[ -n "${KEEP:-}" ] || down; rm -rf "$D"' EXIT
down
docker build -q --build-arg BASE="${BASE:-debian:bookworm}" -t flotila-bs-node -f Dockerfile.node . >/dev/null
docker network create --subnet 10.89.7.0/24 $NET >/dev/null

crt() { # NAME SAN
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$1" -keyout "$D/$1.key" -out "$D/$1.csr" 2>/dev/null
  openssl x509 -req -in "$D/$1.csr" -CA "$D/ca.pem" -CAkey "$D/ca.key" -CAcreateserial -days 30 -extfile <(echo "subjectAltName=$2") -out "$D/$1.pem" 2>/dev/null
}
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 30 -subj /CN=test -keyout "$D/ca.key" -out "$D/ca.pem" 2>/dev/null
crt consul "DNS:server.dc1.consul,DNS:localhost,IP:127.0.0.1"
crt server "DNS:storage-1,IP:$SRV"
T=11111111-2222-3333-4444-555555555555 KEY=$(openssl rand -base64 32)
VERSION=$(sed -n 's/^CONSUL_VERSION=.*:-\(.*\)}$/\1/p' ../../deploy/bootstrap.sh)
cat >"$D/consul.hcl" <<EOF
datacenter = "dc1"
server = true
bootstrap_expect = 1
bind_addr = "$CONSUL"
data_dir = "/tmp/consul"
encrypt = "$KEY"
connect { enabled = true }
acl {
  enabled = true
  default_policy = "deny"
  tokens { initial_management = "$T" }
}
tls {
  defaults {
    ca_file = "/c/ca.pem"
    cert_file = "/c/consul.pem"
    key_file = "/c/consul.key"
    verify_outgoing = true
  }
  internal_rpc { verify_incoming = true, verify_server_hostname = true }
}
auto_encrypt { allow_tls = true }
EOF
chmod -R a+rX "$D"
docker run -d --name bss-consul --network $NET --ip $CONSUL -v "$D:/c:ro" --entrypoint consul "hashicorp/consul:$VERSION" agent -config-file /c/consul.hcl >/dev/null
docker run -d --privileged --cgroupns=host --name bss1 --hostname bss1 --network $NET --ip $SRV --tmpfs /run --tmpfs /run/lock \
  -v "$(cd ../.. && pwd)/deploy:/deploy:ro" -v "$D:/c:ro" flotila-bs-node >/dev/null

# Nomad's side: curl to it answers from files.
docker exec -i bss1 sh -c 'cat >/usr/local/bin/curl; chmod +x /usr/local/bin/curl' <<EOF
#!/bin/sh
case "\$*" in
*:4646/v1/acl/login*) cat >/dev/null; echo '{"SecretID":"x"}' ;;
*:4646/v1/var/bootstrap/join-storage*) cat /root/bundle ;;
*:4646/v1/var/flotila/cluster/storage/servers/storage-1*) cat /root/doc ;;
*:4646/*) exit 22 ;;
*) exec /usr/bin/curl "\$@" ;;
esac
EOF
pem() { awk '{ printf "%s\\n", $0 }' "$D/$1"; }
docker exec -i bss1 sh -c 'cat >/root/bundle' <<EOF
{"Items":{"consul_key":"$KEY","consul_version":"$VERSION","consul_ca":"$(pem ca.pem)","nomad_ca":"$(pem ca.pem)","consul_agent_token":"$T","consul_token":"$T","nomad_token":"$T"}}
EOF
docker exec -i bss1 sh -c 'cat >/root/doc' <<EOF
{"Items":{"name":"storage-1","address":"$SRV","cluster_servers":"$CONSUL","setup":"0123abcd","password":"$T","repl_password":"$T","version":"","ca":"$(pem ca.pem)","cert":"$(pem server.pem)","key":"$(pem server.key)"}}
EOF
join() { docker exec bss1 sh /deploy/storage-server.sh --join $CONSUL --join-token a.b.c --pin "sha256//$(printf 'A%.0s' $(seq 43))=" --name storage-1; }
echo "==> the command on a bare machine"
join
echo "==> and once more"
join
docker exec bss1 sh -c 'setpriv --reuid postgres --regid postgres --init-groups psql -qAtc "select datname from pg_database"' | grep -qx shared
[ "$(docker exec bss1 stat -c %U:%a "$(sed -n 's/^DATA=//p' ../../deploy/storage-server.sh | head -1)")" = postgres:700 ]
echo "ok"
