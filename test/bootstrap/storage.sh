#!/usr/bin/env bash
# deploy/storage-server.sh on a bare machine: everything the join command
# does until Postgres runs under Patroni. The cluster is a Consul server and
# canned answers for Nomad's API; no other test/bootstrap script is needed.
# Then a second server, a backup to S3, a change after it, and a restore to
# before the change.
#   BASE=ubuntu:24.04 test/bootstrap/storage.sh      KEEP=1 leaves it running
set -euo pipefail
cd "$(dirname "$0")"
NET=flotila-bss CONSUL=10.89.7.2 S3=10.89.7.5
D=$(mktemp -d "${TMPDIR:-/tmp}/flotila-bss.XXXXXX")
down() { docker rm -f -v bss-consul bss-tls bss-s3 bss1 bss2 >/dev/null 2>&1 || true; docker network rm $NET >/dev/null 2>&1 || true; }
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
ip() { echo 10.89.7.$((2 + $1)); }
for n in 1 2; do crt "server$n" "DNS:storage-$n,IP:$(ip $n)"; done
crt s3 "IP:$S3"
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
# S3 for the backups: Garage, with Caddy in front for https (pgBackRest speaks
# nothing else). Its keys have a shape of their own.
AK=GK$(openssl rand -hex 12) SK=$(openssl rand -hex 32)
cat >"$D/garage.toml" <<EOF
metadata_dir = "/tmp/meta"
data_dir = "/tmp/data"
db_engine = "sqlite"
replication_factor = 1
rpc_bind_addr = "[::]:3901"
rpc_public_addr = "127.0.0.1:3901"
rpc_secret = "$(openssl rand -hex 32)"
[s3_api]
s3_region = "us-east-1"
api_bind_addr = "[::]:3900"
EOF
cat >"$D/Caddyfile" <<EOF
{
	auto_https off
}
https://$S3 {
	tls /c/s3.pem /c/s3.key
	reverse_proxy 127.0.0.1:3900
}
EOF
chmod -R a+rX "$D"
docker run -d --name bss-s3 --network $NET --ip $S3 -v "$D/garage.toml:/etc/garage.toml:ro" dxflrs/garage:v2.6.0 >/dev/null
docker run -d --name bss-tls --network container:bss-s3 -v "$D:/c:ro" caddy:2.11 caddy run --config /c/Caddyfile >/dev/null
garage() { docker exec bss-s3 /garage "$@"; }
until garage status >/dev/null 2>&1; do sleep 1; done
garage layout assign -z a -c 1G "$(garage node id -q | cut -d@ -f1)" >/dev/null
garage layout apply --version 1 >/dev/null
garage bucket create meta >/dev/null
garage key import --yes -n backup "$AK" "$SK" >/dev/null
garage bucket allow --read --write --owner meta --key backup >/dev/null

pem() { awk '{ printf "%s\\n", $0 }' "$D/$1"; }
doc() { # N SETUP [more fields]
  docker exec -i "bss$1" sh -c 'cat >/root/doc.new && mv /root/doc.new /root/doc' <<EOF
{"Items":{"name":"storage-$1","address":"$(ip "$1")","cluster_servers":"$CONSUL","setup":"$2","password":"$T","repl_password":"$T","version":"","ca":"$(pem ca.pem)","cert":"$(pem "server$1.pem")","key":"$(pem "server$1.key")",
"backup_endpoint":"https://$S3","backup_region":"us-east-1","backup_bucket":"meta","backup_path":"shared","backup_access_key":"$AK","backup_secret_key":"$SK","backup_cipher":"$T"${3:-}}}
EOF
}
machine() { # N
  docker run -d --privileged --cgroupns=host --name "bss$1" --hostname "bss$1" --network $NET --ip "$(ip "$1")" --tmpfs /run --tmpfs /run/lock \
    -v "$(cd ../.. && pwd)/deploy:/deploy:ro" -v "$D:/c:ro" flotila-bs-node >/dev/null
  until docker exec "bss$1" systemctl is-system-running 2>/dev/null | grep -qE 'running|degraded'; do sleep 1; done
  docker exec "bss$1" sh -c 'cp /c/ca.pem /usr/local/share/ca-certificates/test.crt && update-ca-certificates >/dev/null'
  # Nomad's side: curl to it answers from files.
  docker exec -i "bss$1" sh -c 'cat >/usr/local/bin/curl; chmod +x /usr/local/bin/curl' <<'EOF'
#!/bin/sh
case "$*" in *:4646/*) ;; *) exec /usr/bin/curl "$@" ;; esac
all=$* out=/dev/stdout code='' body=''
while [ $# -gt 0 ]; do
	case $1 in
	-o) out=$2; shift ;;
	-w) code=200; shift ;;
	--data-binary) body=${2#@}; shift ;;
	esac
	shift
done
case "$all" in
*/v1/acl/login*) cat >/dev/null; echo '{"SecretID":"x"}' >$out ;;
*/v1/var/bootstrap/join-storage*) cat /root/bundle >$out ;;
*/v1/var/flotila/cluster/storage/servers/*) cat /root/doc >$out ;;
*/v1/var/flotila/cluster/storage/reports/*) cp "$body" /root/report; echo '{}' >$out ;;
*) exit 22 ;;
esac
printf %s "$code"
EOF
  docker exec -i "bss$1" sh -c 'cat >/root/bundle' <<EOF
{"Items":{"consul_key":"$KEY","consul_version":"$VERSION","consul_ca":"$(pem ca.pem)","nomad_ca":"$(pem ca.pem)","consul_agent_token":"$T","consul_token":"$T","nomad_token":"$T"}}
EOF
}
join() { docker exec "bss$1" sh /deploy/storage-server.sh --join $CONSUL --join-token a.b.c --pin "sha256//$(printf 'A%.0s' $(seq 43))=" --name "storage-$1"; }
as_pg() { docker exec -i "$1" setpriv --reuid postgres --regid postgres --init-groups "${@:2}"; }
q() { as_pg "$1" psql -qAt -d "${3:-shared}" -c "$2"; }
primary() { for n in 1 2; do [ "$(q bss$n 'select pg_is_in_recovery()' 2>/dev/null)" != f ] || echo "bss$n"; done; }
until_ok() { # SECONDS WHAT command...
  local end=$((SECONDS + $1)) what=$2
  shift 2
  until "$@"; do
    [ $SECONDS -lt $end ] || { echo "FAILED: $what"; docker exec bss1 journalctl -u flotila-patroni -u flotila-storage-agent -o cat -n 40; docker exec bss1 cat /root/report; exit 1; }
    sleep 2
  done
}
SETUP=0123abcd NEXT=4567cdef
machine 1
doc 1 $SETUP
echo "==> the command on a bare machine"
join 1
echo "==> and once more"
join 1
q bss1 'select datname from pg_database' | grep -qx shared
[ "$(docker exec bss1 stat -c %U:%a "$(sed -n 's/^DATA=//p' ../../deploy/storage-server.sh | head -1)")" = postgres:700 ]
echo "==> a second server"
machine 2
doc 2 $SETUP
join 2

echo "==> a backup, and a change after it"
backed() { docker exec "$(primary)" jq -e '.Items.backup != ""' /root/report >/dev/null 2>&1; }
until_ok 180 "no backup" backed
P=$(primary)
q "$P" "create role node_x login password 'x'; create table t (v text); insert into t values ('good')" 
sleep 2
AT=$(q "$P" "select to_char(now() at time zone 'utc', 'YYYY-MM-DD HH24:MI:SS')||'+00'")
sleep 2
q "$P" "update t set v = 'bad'"
q "$P" "select pg_switch_wal()" >/dev/null
sleep 5
echo "==> back to $AT"
for n in 1 2; do doc $n $NEXT ",\"restore_from\":\"$SETUP\",\"restore_time\":\"$AT\""; done
restored() { local p; p=$(primary); [ "$(wc -w <<<"$p")" = 1 ] && [ "$(q "$p" "select shobj_description(oid, 'pg_database') from pg_database where datname = 'shared'")" = "restored $NEXT" ]; }
until_ok 240 "not restored" restored
P=$(primary)
[ "$(q "$P" 'select v from t')" = good ]
[ "$(q "$P" "select rolcanlogin from pg_roles where rolname = 'node_x'")" = f ]
streams() { [ "$(q "$(primary)" "select count(*) from pg_stat_replication where state = 'streaming'")" = 1 ]; }
until_ok 180 "the second server does not follow" streams
until_ok 180 "the restored database has no backup" backed
as_pg "$P" pgbackrest --config=/etc/flotila/storage-server/pgbackrest.conf --stanza=shared check
echo "==> the other server takes over when asked (sharedfs.Primary.SwitchTo)"
OLD=${P#bss} TO=$((3 - ${P#bss}))
switchover() { docker exec "bss$OLD" /usr/bin/curl -s -m 60 --cacert /c/ca.pem "$@" -H 'Content-Type: application/json' \
  -d "{\"leader\":\"storage-$OLD\",\"candidate\":\"storage-$TO\"}" -w ' %{http_code}' "https://$(ip "$OLD"):8008/switchover"; }
synced() { docker exec "bss$OLD" /usr/bin/curl -s --cacert /c/ca.pem "https://$(ip "$OLD"):8008/cluster" | grep -q sync_standby; }
until_ok 60 "no synchronous standby" synced
[[ "$(switchover)" = *" 403" ]] # not without a certificate
A=$(switchover --cert /c/server1.pem --key /c/server1.key)
[[ "$A" = *" 200" ]] || { echo "FAILED: $A"; exit 1; }
[ "$(primary)" = "bss$TO" ] && [ "$(q "bss$TO" 'select v from t')" = good ]
until_ok 120 "the old primary does not follow" streams
echo "==> the standby updates its packages, the primary does not"
V=$(docker exec "bss$OLD" dpkg-query -W -f '${Version}' pgbackrest)
OLDER=$(docker exec "bss$OLD" apt-cache madison pgbackrest | awk '{ print $3 }' | grep -v -x -F "$V" | tail -1)
[ -z "$OLDER" ] || docker exec "bss$OLD" apt-get install -y -qq --allow-downgrades --allow-change-held-packages "pgbackrest=$OLDER" >/dev/null 2>&1
S=$(docker exec "bss$OLD" systemctl show -p ActiveEnterTimestampMonotonic flotila-patroni)
for n in 1 2; do doc $n $NEXT ",\"restore_from\":\"$SETUP\",\"restore_time\":\"$AT\",\"update_id\":\"20270101T000000Z\""; done
updated() { docker exec "bss$1" jq -e '.Items.updated == "20270101T000000Z" and .Items.update_error == "" and .Items.updates == "0"' /root/report >/dev/null; }
until_ok 600 "the standby is not updated" updated "$OLD"
until_ok 120 "the updated standby does not follow" streams
[ "$(docker exec "bss$OLD" dpkg-query -W -f '${Version}' pgbackrest)" = "$V" ]
[ "$S" != "$(docker exec "bss$OLD" systemctl show -p ActiveEnterTimestampMonotonic flotila-patroni)" ]
docker exec "bss$OLD" apt-mark showhold | tr '\n' ' ' | grep -qx 'consul patroni pgbackrest postgresql-17 '
if updated "$TO"; then echo "FAILED: the primary was updated"; exit 1; fi
[ "$(primary)" = "bss$TO" ] && [ "$(q "bss$OLD" 'select v from t')" = good ]
for n in 1 2; do
  docker exec bss$n sh -c 'ls -d /var/lib/flotila-storage/pg*-0123abcd-*' >/dev/null # the old data is there
  ! as_pg bss$n grep -q restore_command /var/lib/flotila-storage/pg17/postgresql.auto.conf || echo "note: bss$n has its restore_command in postgresql.auto.conf"
done
echo "ok"
