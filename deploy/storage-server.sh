#!/bin/sh
# flotila shared storage: one of the two database servers that keep the
# metadata of shared volumes (docs: Shared storage). Debian 12/13 or Ubuntu
# 22.04/24.04/26.04, amd64 or arm64, a machine of its own: it joins the
# cluster's Consul, never Nomad, so storage does not depend on what uses it.
#
#   curl -fsSL https://flotila.dev/storage-server.sh | sudo sh -s -- \
#     --join IP --join-token JWT --pin sha256//HASH --name storage-1
#
# flotila prints the command (POST /api/shared-storage/servers). It installs
# Postgres under Patroni, pgBackRest, a Consul client and itself as the
# service flotila-storage-agent, which keeps the settings in line with what
# flotila stores for this server, makes the backups and reports. Running the
# command again repairs a server; the data in /var/lib/flotila-storage stays.
set -eu

PG=17
ETC=/etc/flotila/storage-server
DOC=$ETC/doc.json # what flotila stores for this server and the cluster's bundle
DATA=/var/lib/flotila-storage
LIB=/usr/local/lib/flotila
SELF=$LIB/storage-server
STANZA=shared
REPO=${FLOTILA_REPO:-pipozzz/flotila}

die() { echo "storage-server: $*" >&2; exit 1; }
log() { echo "==> $*"; }
item() { jq -r --arg k "$1" '.[$k] // empty' "$DOC"; }

# put DST MODE OWNER < content: replaces DST if different; 0 if it changed
put() {
	cat >"$1.new"
	chmod "$2" "$1.new"
	chown "$3" "$1.new"
	if cmp -s "$1.new" "$1"; then
		rm -f "$1.new"
		return 1
	fi
	mv "$1.new" "$1"
}

# napi PATH [curl args]: the cluster's Nomad API. The certificate is checked
# against the cluster's CA for the name every Nomad server has.
napi() {
	p=$1
	shift
	for h in $(cat "$ETC/nomad-servers") $(item cluster_servers); do
		if curl -s --max-time 15 --cacert "$ETC/nomad-ca.pem" --connect-to "server.global.nomad:4646:$h:4646" \
			-H "X-Nomad-Token: $(item nomad_token)" -o "$ETC/answer" -w '%{http_code}' "$@" "https://server.global.nomad:4646$p" >"$ETC/code"; then
			case $(cat "$ETC/code") in 5*) continue ;; esac # no leader there
			return 0
		fi
	done
	return 1
}

# fetch: both variables of this server into doc.new: what flotila keeps for it
# and the cluster's bundle (bootstrap.sh; flotila cannot read that one).
fetch() {
	for v in "flotila/cluster/storage/servers/$1" bootstrap/join-storage; do
		napi "/v1/var/$v" && [ "$(cat "$ETC/code")" = 200 ] || return 1
		mv "$ETC/answer" "$ETC/answer.${v##*/}"
	done
	jq -S -s '.[0].Items * .[1].Items' "$ETC/answer.join-storage" "$ETC/answer.$1" >"$ETC/doc.new"
}

# Everything ends up in configuration files: only these characters.
valid_doc() { # FILE
	jq -e '
		def ip: test("^([0-9]{1,3}\\.){3}[0-9]{1,3}$");
		(.address | ip) and (.name | test("^storage-[0-9]{1,3}$")) and (.setup | test("^[0-9a-f]{8}$")) and
		(.cluster_servers | split(" ") | length > 0 and all(ip)) and
		([.password, .repl_password, .consul_agent_token, .consul_token, .nomad_token] | all(test("^[0-9a-f-]{36,64}$"))) and
		(.consul_key | test("^[A-Za-z0-9+/=]{20,64}$")) and (.consul_version | test("^[0-9]+\\.[0-9]+\\.[0-9]+$")) and
		((.version // "") | test("^([0-9]+\\.[0-9]+\\.[0-9]+)?$")) and
		([.ca, .cert, .key, .nomad_ca, .consul_ca] | all(startswith("-----BEGIN "))) and
		([.backup_endpoint, .backup_region, .backup_bucket, .backup_path, .backup_access_key, .backup_secret_key, .backup_cipher] |
			all((. // "") | test("^[A-Za-z0-9+/=._:-]{0,256}$"))) and
		((.update_id // "") | test("^[0-9TZ]{0,20}$")) and
		((.restore_from // "") | test("^([0-9a-f]{8})?$")) and
		((.restore_time // "") | test("^([0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}[+]00)?$"))' "$1" >/dev/null 2>&1
}

apt_updated=''
apt_install() {
	[ -n "$apt_updated" ] || { apt-get update -qq; apt_updated=1; }
	DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends -o Dpkg::Options::=--force-confold "$@" >/dev/null
}
repo() { # name key-url line
	install -d -m 0755 /etc/apt/keyrings
	[ -s "/etc/apt/keyrings/$1.asc" ] || curl -fsSL "$2" -o "/etc/apt/keyrings/$1.asc"
	! echo "$3" | put "/etc/apt/sources.list.d/$1.list" 0644 root:root || apt_updated=''
}

packages() {
	# shellcheck disable=SC1091
	codename=$(. /etc/os-release && echo "${VERSION_CODENAME:-}")
	arch=$(dpkg --print-architecture)
	want="consul postgresql-$PG patroni python3-consul pgbackrest"
	missing=''
	for p in $want; do dpkg -s "$p" >/dev/null 2>&1 || missing=1; done
	[ -n "$missing" ] || return 0
	log "installing Postgres $PG, Patroni, pgBackRest and Consul"
	repo hashicorp https://apt.releases.hashicorp.com/gpg \
		"deb [arch=$arch signed-by=/etc/apt/keyrings/hashicorp.asc] https://apt.releases.hashicorp.com $codename main"
	repo pgdg https://www.postgresql.org/media/keys/ACCC4CF8.asc \
		"deb [arch=$arch signed-by=/etc/apt/keyrings/pgdg.asc] https://apt.postgresql.org/pub/repos/apt $codename-pgdg main"
	# No cluster and no Patroni of the packages' own.
	mkdir -p /etc/postgresql-common/createcluster.d
	echo 'create_main_cluster = false' >/etc/postgresql-common/createcluster.d/flotila.conf
	systemctl mask -q patroni.service
	apt_install postgresql-common
	apt_install "consul=$(item consul_version)-1" "postgresql-$PG" patroni python3-consul pgbackrest
	# Upgrades restart the database: on purpose, one server at a time.
	apt-mark hold consul "postgresql-$PG" patroni pgbackrest >/dev/null
}

firewall() {
	iface=$(ip -o -4 addr show | awk -v a="$(item address)" '{ split($4, x, "/"); if (x[1] == a) { print $2; exit } }')
	[ -n "$iface" ] || die "no interface has the address $(item address)"
	ssh=$({
		echo 22
		ss -Hltnp 2>/dev/null | awk '/"sshd"/ { sub(/.*:/, "", $4); print $4 }'
	} | sort -un | tr '\n' ' ')
	put $LIB/storage-firewall 0755 root:root <<EOF || true
#!/bin/sh
# Written by storage-server.sh: SSH, and the cluster's private network.
set -e
ipt() { iptables -w "\$@"; }
ipt -N FLOTILA-NEW 2>/dev/null || ipt -F FLOTILA-NEW
ipt -A FLOTILA-NEW -i lo -j ACCEPT
ipt -A FLOTILA-NEW -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
ipt -A FLOTILA-NEW -p icmp -j ACCEPT
for p in $ssh; do ipt -A FLOTILA-NEW -p tcp --dport \$p -j ACCEPT; done
for n in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 100.64.0.0/10; do
	ipt -A FLOTILA-NEW -i $iface -d $(item address) -s \$n -j ACCEPT
done
ipt -A FLOTILA-NEW -j DROP
ipt -I INPUT 1 -j FLOTILA-NEW
while ipt -C INPUT -j FLOTILA-IN 2>/dev/null; do ipt -D INPUT -j FLOTILA-IN; done
ipt -F FLOTILA-IN 2>/dev/null || true
ipt -X FLOTILA-IN 2>/dev/null || true
ipt -E FLOTILA-NEW FLOTILA-IN
EOF
	put /etc/systemd/system/flotila-storage-firewall.service 0644 root:root <<EOF && systemctl daemon-reload || true
[Unit]
Description=flotila storage server: firewall
After=network-online.target
Wants=network-online.target
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=$LIB/storage-firewall
[Install]
WantedBy=multi-user.target
EOF
	systemctl enable -q flotila-storage-firewall
	$LIB/storage-firewall || die "the firewall failed: $LIB/storage-firewall"
}

consul_config() {
	install -d -m 0755 /etc/consul.d/tls
	item consul_ca | put /etc/consul.d/tls/ca.pem 0644 root:root || true
	put /etc/consul.d/consul.hcl 0640 root:consul <<EOF || return 0
# Written by flotila's storage-server.sh.
datacenter     = "dc1"
node_name      = "$(item name)"
data_dir       = "/opt/consul"
bind_addr      = "$(item address)"
advertise_addr = "$(item address)"
client_addr    = "127.0.0.1"
encrypt        = "$(item consul_key)"
retry_join     = [$(item cluster_servers | tr ' ' '\n' | sed 's/.*/"&"/' | paste -sd, -)]
acl {
  enabled        = true
  default_policy = "deny"
  tokens { agent = "$(item consul_agent_token)" }
}
tls {
  defaults {
    ca_file         = "/etc/consul.d/tls/ca.pem"
    verify_outgoing = true
  }
  internal_rpc { verify_server_hostname = true }
}
auto_encrypt { tls = true }
EOF
	systemctl enable -q consul
	# Patroni goes on without Consul for a while (failsafe mode), but not for
	# another setting of the servers' list alone.
	systemctl is-active -q consul && [ -z "${1:-}" ] || systemctl restart consul
}

backup_on() { [ -n "$(item backup_bucket)" ]; }

backup_config() {
	pw=$ETC/pgbackrest.conf
	if ! backup_on; then
		rm -f "$pw"
		return 0
	fi
	put "$pw" 0640 root:postgres <<EOF || true
[global]
repo1-type=s3
repo1-path=/$(item backup_path)/$(item setup)
repo1-s3-endpoint=$(item backup_endpoint)
repo1-s3-region=$(item backup_region)
repo1-s3-bucket=$(item backup_bucket)
repo1-s3-key=$(item backup_access_key)
repo1-s3-key-secret=$(item backup_secret_key)
repo1-s3-uri-style=path
repo1-cipher-type=aes-256-cbc
repo1-cipher-pass=$(item backup_cipher)
repo1-retention-full=4
start-fast=y
compress-type=zst
# With the bucket gone the log must not fill the disk: beyond this much it is
# dropped, and the next backup starts over.
archive-push-queue-max=4GiB
log-level-console=warn
log-level-file=off
[$STANZA]
pg1-path=$DATA/pg$PG
pg1-socket-path=/var/run/postgresql
EOF
}

patroni_config() {
	mem=$(awk '/^MemTotal:/ { print int($2 / 1024) }' /proc/meminfo)
	buffers=$((mem / 4))
	[ $buffers -ge 128 ] || buffers=128
	tls="sslmode: verify-full, sslrootcert: $ETC/ca.pem"
	restore=''
	[ -z "$(item restore_from)" ] ||
		restore="
  method: flotila
  flotila: {command: $LIB/storage-restore, no_params: true, keep_existing_recovery_conf: true}"
	put /etc/flotila/storage-server/patroni.yml 0640 root:postgres <<EOF || return 0
# Written by flotila's storage-server.sh. bootstrap: only for a new database.
scope: shared-$(item setup)
namespace: flotila/storage
name: $(item name)
restapi:
  listen: "$(item address):8008"
  connect_address: "$(item address):8008"
  certfile: $ETC/server.pem
  keyfile: $ETC/server.key
  cafile: $ETC/ca.pem
  verify_client: optional
ctl: {certfile: $ETC/server.pem, keyfile: $ETC/server.key, cacert: $ETC/ca.pem}
consul: {host: "127.0.0.1:8500", token: "$(item consul_token)", register_service: false}
bootstrap:$restore
  dcs:
    ttl: 20
    loop_wait: 5
    retry_timeout: 5
    maximum_lag_on_failover: 1048576
    synchronous_mode: true
    failsafe_mode: true
    postgresql:
      use_pg_rewind: true
      parameters:
        max_connections: 500
        wal_log_hints: "on"
        max_slot_wal_keep_size: 8GB
  initdb: [{encoding: UTF8}, {locale: C.UTF-8}, data-checksums]
  post_init: $LIB/storage-init
postgresql:
  listen: "$(item address):5432"
  connect_address: "$(item address):5432"
  use_unix_socket: true
  use_unix_socket_repl: true
  data_dir: $DATA/pg$PG
  bin_dir: /usr/lib/postgresql/$PG/bin
  pgpass: $DATA/.pgpass
  parameters:
    ssl: "on"
    ssl_cert_file: $ETC/server.pem
    ssl_key_file: $ETC/server.key
    ssl_ca_file: $ETC/ca.pem
    ssl_min_protocol_version: TLSv1.2
    shared_buffers: ${buffers}MB
    unix_socket_directories: /var/run/postgresql
    archive_mode: "on"
    archive_timeout: 60
    archive_command: "$LIB/storage-pgbackrest push %p"
  basebackup: [{checkpoint: fast}]
  pg_hba:
    - local all postgres peer
    - local replication postgres peer
    - local replication repl scram-sha-256
    - hostssl replication repl 0.0.0.0/0 scram-sha-256
    - hostssl all all 0.0.0.0/0 scram-sha-256
  recovery_conf: {restore_command: "$LIB/storage-pgbackrest get %f %p"}
  authentication:
    superuser: {username: postgres, password: "$(item password)", $tls}
    replication: {username: repl, password: "$(item repl_password)", $tls}
    rewind: {username: postgres, password: "$(item password)", $tls}
EOF
	# Never a restart: that would move the primary. A reload takes the rest.
	! systemctl is-active -q flotila-patroni || systemctl reload flotila-patroni
}

scripts() {
	put $LIB/storage-pgbackrest 0755 root:root <<EOF || true
#!/bin/sh
# Postgres' log to the backup repository and back (storage-server.sh).
# pgBackRest insists on its name in archive_command.
conf=$ETC/pgbackrest.conf
case \$1 in
push) [ -f \$conf ] || exit 0; exec pgbackrest --config=\$conf --stanza=$STANZA archive-push "\$2" ;;
get) [ -f \$conf ] || exit 1; exec pgbackrest --config=\$conf --stanza=$STANZA archive-get "\$2" "\$3" ;;
esac
EOF
	sed "s|@DATA@|$DATA|" <<'EOF' | put $LIB/storage-init 0755 root:root || true
#!/bin/sh
# Once, for a new database (Patroni's post_init) or one restored from a backup.
# There nodes still have mounts of a later state: nobody but the control plane
# may sign in until it has ended them (sharedfs/restored.go knows the comment).
if [ -z "$(psql -qAtd postgres -c "select 1 from pg_database where datname = 'shared'")" ]; then
	exec psql -v ON_ERROR_STOP=1 -d postgres -c 'create database shared'
fi
exec psql -v ON_ERROR_STOP=1 -v setup="'restored $(cat @DATA@/setup)'" -d postgres <<'SQL'
select format('alter role %I nologin', rolname) from pg_roles where not rolsuper and not rolreplication and rolcanlogin \gexec
comment on database shared is :setup;
SQL
EOF
	put $LIB/storage-restore 0755 root:root <<EOF || true
#!/bin/sh
# The metadata database from the backups of the setup before (Patroni's
# bootstrap method, on one of the servers).
set -- --config=$ETC/pgbackrest.conf --stanza=$STANZA --repo1-path=/$(item backup_path)/$(item restore_from)
time='$(item restore_time)'
[ -z "\$time" ] || set -- "\$@" --type=time "--target=\$time" --target-action=promote
mkdir -p -m 0700 $DATA/pg$PG
exec pgbackrest "\$@" restore
EOF
	put $LIB/storage-backup 0755 root:root <<EOF || true
#!/bin/sh
# A backup of the metadata database, on the primary (storage-server.sh).
b="pgbackrest --config=$ETC/pgbackrest.conf --stanza=$STANZA"
\$b stanza-create && \$b --type="\$(cat $DATA/backup-type)" backup
EOF
	put /etc/systemd/system/flotila-storage-backup.service 0644 root:root <<EOF && systemctl daemon-reload || true
[Unit]
Description=flotila shared storage: a backup of the metadata database
[Service]
Type=oneshot
User=postgres
Nice=10
ExecStart=$LIB/storage-backup
EOF
	put /etc/systemd/system/flotila-storage-update.service 0644 root:root <<EOF && systemctl daemon-reload || true
[Unit]
Description=flotila shared storage: update the packages of this server
[Service]
Type=oneshot
ExecStart=/bin/sh $SELF upgrade
TimeoutStartSec=infinity
EOF
	put /etc/systemd/system/flotila-patroni.service 0644 root:root <<EOF && systemctl daemon-reload || true
[Unit]
Description=flotila shared storage: Postgres under Patroni
After=network-online.target consul.service
Wants=network-online.target consul.service
[Service]
User=postgres
Group=postgres
RuntimeDirectory=postgresql
RuntimeDirectoryMode=2775
RuntimeDirectoryPreserve=yes
ExecStart=/usr/bin/patroni $ETC/patroni.yml
ExecReload=/bin/kill -HUP \$MAINPID
KillMode=process
TimeoutStopSec=120
Restart=always
RestartSec=3
OOMScoreAdjust=-900
LimitNOFILE=65536
[Install]
WantedBy=multi-user.target
EOF
	put /etc/systemd/system/flotila-storage-agent.service 0644 root:root <<EOF && systemctl daemon-reload || true
[Unit]
Description=flotila shared storage: settings, backups and reports of this server
After=network-online.target
Wants=network-online.target
[Service]
Environment=FLOTILA_REPO=$REPO
EnvironmentFile=-$ETC/agent.env
ExecStart=/bin/sh $SELF agent
Restart=always
RestartSec=10
KillMode=process
[Install]
WantedBy=multi-user.target
EOF
}

apply() {
	valid_doc "$DOC" || die "$DOC is not valid"
	packages
	firewall
	install -d -o postgres -g postgres -m 0700 $DATA
	certs=''
	for f in ca:ca.pem cert:server.pem; do ! item "${f%%:*}" | put "$ETC/${f##*:}" 0644 root:root || certs=1; done
	! item key | put $ETC/server.key 0600 postgres:postgres || certs=1
	item nomad_ca | put $ETC/nomad-ca.pem 0644 root:root || true
	consul_config "${1:-}"
	backup_config
	scripts
	patroni_config
	systemctl enable -q flotila-patroni flotila-storage-agent
	if ! systemctl is-active -q flotila-patroni; then
		systemctl start flotila-patroni
	elif [ -n "$certs" ]; then
		systemctl reload flotila-patroni
		setpriv --reuid postgres --regid postgres --init-groups psql -qAtc 'select pg_reload_conf()' >/dev/null
	fi
}

# Data of an earlier setup, or from before a restore: put aside, not deleted.
new_setup() {
	was=$(cat $DATA/setup 2>/dev/null) || was=''
	if [ -d $DATA/pg$PG ] && [ "$was" != "$(item setup)" ]; then
		systemctl disable -q --now flotila-patroni
		aside=$DATA/pg$PG-${was:-before}-$(date +%s)
		mv $DATA/pg$PG "$aside"
		log "the database of an earlier setup is in $aside now; delete it when nobody needs it"
	fi
	mkdir -p $DATA # apply gives it to postgres, a user the packages make
	item setup >$DATA/setup
	chmod 0644 $DATA/setup
}

# --- agent -----------------------------------------------------------------
role() {
	curl -s --max-time 3 --cacert $ETC/ca.pem "https://$(item address):8008/patroni" | jq -r '"\(.role // "unknown") \(.state // "unknown")"' 2>/dev/null
}
pkg() { dpkg-query -W -f '${Version}' "$1" 2>/dev/null | sed 's/-[^-]*$//'; }

# The primary backs up: every day what changed, once a week everything.
BACKUP_AT=0 BACKUP_NOTE='' BACKUP_LAST=''
backups() {
	if ! backup_on; then
		BACKUP_LAST='' BACKUP_NOTE=''
		return
	fi
	info=$(setpriv --reuid postgres --regid postgres --init-groups pgbackrest --config=$ETC/pgbackrest.conf --stanza=$STANZA --output=json info 2>&1) || {
		BACKUP_NOTE=$(printf '%s' "$info" | tail -n 1 | cut -c1-300)
		return
	}
	BACKUP_LAST=$(printf '%s' "$info" | jq -r '[.[0].backup[]?.timestamp.stop] | max // empty')
	full=$(printf '%s' "$info" | jq -r '[.[0].backup[]? | select(.type == "full") | .timestamp.stop] | max // 0')
	BACKUP_NOTE=''
	[ "$ROLE" = primary ] || return 0
	case $(systemctl is-active flotila-storage-backup) in active | activating) return 0 ;; esac
	! systemctl is-failed -q flotila-storage-backup ||
		BACKUP_NOTE=$(journalctl -u flotila-storage-backup -o cat -n 20 2>/dev/null | grep -E 'ERROR|WARN' | tail -n 1 | cut -c1-300)
	now=$(date +%s)
	[ $((now - ${BACKUP_LAST:-0})) -ge 86400 ] || [ "$(item backup_id)" != "$(cat $ETC/backup-id 2>/dev/null)" ] || return 0
	[ $((now - BACKUP_AT)) -ge 900 ] || return 0 # after a failure not at once
	BACKUP_AT=$now
	type='diff'
	[ $((now - full)) -lt 604800 ] || type=full
	item backup_id >$ETC/backup-id
	echo $type | put $DATA/backup-type 0644 root:root || true
	systemctl start --no-block flotila-storage-backup
}

# A newer kernel or library waits for a restart of the machine.
needs_reboot() {
	[ ! -e /run/reboot-required ] || return 0
	r=$(uname -r)
	k=$(printf '%s\n' /boot/vmlinuz-*"-${r##*-}" | grep -v '[*]' | sort -V | tail -n 1)
	[ -n "$k" ] && [ "$k" != "/boot/vmlinuz-$r" ]
}

# What could be updated, the held packages too. Consul follows the cluster's.
UPDATES='' UPDATES_SECURITY='' LOOKED=0 LOOKED_AFTER=''
look() {
	[ $(($(date +%s) - LOOKED)) -ge 21600 ] || [ "$LOOKED_AFTER" != "$UPDATED" ] || return 0
	LOOKED=$(date +%s) LOOKED_AFTER=$UPDATED
	timeout 120 apt-get -qq update >/dev/null 2>&1 || true
	if l=$(apt-get -s --ignore-hold --with-new-pkgs upgrade 2>/dev/null); then
		l=$(printf '%s\n' "$l" | grep '^Inst ' | grep -v '^Inst consul ') || l=''
		UPDATES=$(printf '%s' "$l" | grep -c .) || true
		UPDATES_SECURITY=$(printf '%s' "$l" | grep -ci -- '-security') || true
	fi
}

# flotila asks for an update with a new update_id, one server at a time and
# never the primary. A failed one is not tried again until it asks again.
UPDATED='' UPDATE_TRIED='' UPDATE_NOTE=''
updates() {
	id=$(item update_id) UPDATE_NOTE=''
	UPDATE_TRIED=$(cat $ETC/update-tried 2>/dev/null) || UPDATE_TRIED=''
	case $(systemctl is-active flotila-storage-update) in active | activating) return 0 ;; esac
	UPDATED=$(cat $ETC/update-id 2>/dev/null) || UPDATED=''
	look
	[ -n "$id" ] && [ "$id" != "$UPDATED" ] || return 0
	if [ "$id" = "$UPDATE_TRIED" ]; then
		UPDATE_NOTE=$(journalctl -u flotila-storage-update -o cat -n 30 2>/dev/null | grep -E '^(E:|storage-server:|dpkg: error)' | tail -n 1 | cut -c1-300)
		UPDATE_NOTE=${UPDATE_NOTE:-it did not finish: journalctl -u flotila-storage-update}
		return 0
	fi
	[ "$ROLE" = replica ] || return 0
	UPDATE_TRIED=$id
	echo "$id" >$ETC/update-tried
	systemctl start --no-block flotila-storage-update
}

# upgrade runs as flotila-storage-update.service: every package, then a restart
# of the database, or of the machine when it waits for one.
upgrade() {
	id=$(item update_id)
	standby() { case $(role) in 'replica '*) ;; *) die "this server is not a standby" ;; esac }
	standby
	held="postgresql-$PG patroni pgbackrest"
	export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
	# shellcheck disable=SC2064,SC2086
	trap "apt-mark hold consul $held >/dev/null" EXIT
	dpkg --configure -a
	apt-get -qq -o DPkg::Lock::Timeout=600 update
	# shellcheck disable=SC2086
	apt-mark unhold $held >/dev/null
	apt-get -y -qq -o DPkg::Lock::Timeout=600 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold --with-new-pkgs upgrade
	c=$(item consul_version)
	if dpkg --compare-versions "$(pkg consul)" lt "$c"; then
		apt-get -y -qq -o DPkg::Lock::Timeout=600 -o Dpkg::Options::=--force-confold --allow-change-held-packages install "consul=$c-1"
		systemctl restart consul
	fi
	standby # a failover may have come between
	if needs_reboot; then
		log "updated; restarting the machine"
		echo "$id" >$ETC/update-id
		systemctl reboot
		sleep 600 # the agent does not say updated before the machine is back
	fi
	systemctl restart flotila-patroni
	echo "$id" >$ETC/update-id
	log "updated"
}

# CPU use since the last report, in percent. (printf: mawk writes numbers over
# 2^31 as 3.2e+09, and the counters pass that after some months.)
CPU_BUSY=0 CPU_ALL=0
load() {
	c=$(awk '/^cpu /{ printf "%.0f %.0f", $2+$3+$4+$7+$8+$9, $2+$3+$4+$5+$6+$7+$8+$9 }' /proc/stat)
	CPU=$(((${c% *} - CPU_BUSY) * 100 / (${c#* } - CPU_ALL + 1)))
	CPU_BUSY=${c% *} CPU_ALL=${c#* }
}

report() {
	load
	jq -n --arg state "$1" --arg message "$2" --arg role "$ROLE" --arg postgres "$(pkg postgresql-$PG)" --arg patroni "$(pkg patroni)" \
		--arg consul "$(pkg consul)" --arg version "$(cat $ETC/version 2>/dev/null)" --arg backup "$BACKUP_LAST" --arg backup_error "$BACKUP_NOTE" \
		--arg updates "$UPDATES" --arg updates_security "$UPDATES_SECURITY" --arg reboot "$(! needs_reboot || echo true)" \
		--arg updated "$UPDATED" --arg update_tried "$UPDATE_TRIED" --arg update_error "$UPDATE_NOTE" \
		--arg disk_free "$(df --output=avail -B1 $DATA | tail -n 1 | tr -d ' ')" --arg disk_size "$(df --output=size -B1 $DATA | tail -n 1 | tr -d ' ')" \
		--arg cpu "$CPU" --arg memory_free "$(awk '/^MemAvailable/ { printf "%.0f", $2 * 1024 }' /proc/meminfo)" --arg memory_size "$(awk '/^MemTotal/ { printf "%.0f", $2 * 1024 }' /proc/meminfo)" \
		--arg time "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '{Items: $ARGS.named}' >$ETC/report.json
	napi "/v1/var/flotila/cluster/storage/reports/$(item name)" -X PUT --data-binary @$ETC/report.json || true
}

# Another release's script. Only a version comes from flotila, never code.
update() {
	v=$(item version)
	[ -n "$v" ] && [ "$v" != "$(cat $ETC/version 2>/dev/null)" ] || return 0
	url=https://flotila.dev/v$v/storage-server.sh
	[ "$REPO" = pipozzz/flotila ] || url=https://raw.githubusercontent.com/$REPO/v$v/deploy/storage-server.sh
	if curl -fsSL "${FLOTILA_STORAGE_SCRIPT:-$url}" -o $SELF.new && sh -n $SELF.new && grep -q '^agent() {' $SELF.new; then
		mv $SELF.new $SELF
		echo "$v" >$ETC/version
		log "now the script of v$v"
		sh $SELF apply
		exec sh $SELF agent
	fi
	rm -f $SELF.new
	NOTE="cannot download $url"
}

agent() {
	umask 077
	ROLE='' SENT=0 WAS='' BAD=''
	while :; do
		NOTE=''
		if fetch "$(item name)"; then
			if [ "$(jq -r '.removed // empty' $ETC/doc.new)" = true ]; then
				# The data stays; adding the server again starts it.
				! systemctl is-active -q flotila-patroni || { log "removed from shared storage"; systemctl disable -q --now flotila-patroni; }
				: >$ETC/removed
				ROLE=''
				report removed ''
				sleep 60
				continue
			elif ! valid_doc $ETC/doc.new; then
				NOTE='the settings flotila stored are not valid: kept the ones before'
			elif ! cmp -s $ETC/doc.new $DOC || [ -n "$BAD" ]; then
				# Consul restarts only for what it needs.
				c1=$(jq -c '[.consul_key, .consul_ca, .consul_agent_token, .address]' $DOC) c2=$(jq -c '[.consul_key, .consul_ca, .consul_agent_token, .address]' $ETC/doc.new)
				mv $ETC/doc.new $DOC
				log "new settings"
				r=''
				[ "$c1" = "$c2" ] || r=1
				BAD=''
				[ "$(cat $DATA/setup 2>/dev/null)" = "$(item setup)" ] || BACKUP_AT=0 BACKUP_LAST='' # another database: at once
				(new_setup && apply $r) || BAD=1
			fi
		fi
		# (404: no reason to stop, a restored cluster may not know it yet)
		n=$(curl -sf --max-time 5 http://127.0.0.1:8500/v1/catalog/service/nomad 2>/dev/null | jq -r '[.[].ServiceAddress | select(test("^[0-9.]+$"))] | unique | join(" ")' 2>/dev/null) || n=''
		[ -z "$n" ] || echo "$n" >$ETC/nomad-servers
		update
		[ -z "$BAD" ] || NOTE='applying the settings failed: journalctl -u flotila-storage-agent'
		s=$(role) || s=''
		ROLE=${s%% *}
		# What stops a restore, for the page: nobody looks into the journal.
		case $s in
		*' running' | *' streaming') ;;
		*) [ -n "$NOTE" ] || [ -z "$(item restore_from)" ] || NOTE=$(journalctl -u flotila-patroni -o cat --since -90s 2>/dev/null |
			grep -E 'ERROR: \[|FATAL: ' | grep -v 'starting up\|not yet accepting' | tail -n 1 | cut -c1-300) ;;
		esac
		backups
		updates
		is="$s $BACKUP_LAST $BACKUP_NOTE $NOTE $UPDATES $UPDATED $UPDATE_TRIED $UPDATE_NOTE"
		now=$(date +%s)
		if [ "$is" != "$WAS" ] || [ $((now - SENT)) -ge 60 ]; then
			WAS=$is SENT=$now
			if [ -n "$NOTE" ]; then report error "$NOTE"; else report "${s#* }" ''; fi
		fi
		sleep 10
	done
}

# --- join --------------------------------------------------------------------
join() {
	JOIN='' TOKEN='' PIN='' NAME=''
	while [ $# -gt 0 ]; do
		[ $# -ge 2 ] || die "$1 needs a value"
		case $1 in
		--join) JOIN=$2 ;;
		--join-token) TOKEN=$2 ;;
		--pin) PIN=$2 ;;
		--name) NAME=$2 ;;
		*) die "unknown flag: $1" ;;
		esac
		shift 2
	done
	is() { printf '%s\n' "$2" | grep -Eqx "$3" || die "invalid or missing $1 (flotila prints the whole command)"; }
	is --join "$JOIN" '([0-9]{1,3}\.){3}[0-9]{1,3}'
	is --join-token "$TOKEN" '[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+'
	is --pin "$PIN" 'sha256//[A-Za-z0-9+/]{43}='
	is --name "$NAME" 'storage-[0-9]{1,3}'
	[ "$(id -u)" = 0 ] || die "run as root (sudo)"
	# shellcheck disable=SC1091
	case $(. /etc/os-release && echo "$ID") in debian | ubuntu) ;; *) die "Debian or Ubuntu only" ;; esac
	! dpkg -s nomad >/dev/null 2>&1 || die "this is a node of the cluster: shared storage's database needs a machine of its own"
	missing=''
	for p in ca-certificates curl jq iproute2 iptables; do dpkg -s "$p" >/dev/null 2>&1 || missing="$missing $p"; done
	# shellcheck disable=SC2086
	[ -z "$missing" ] || apt_install $missing
	log "fetching the settings from $JOIN"
	j() { curl -sf --max-time 15 -k --pinnedpubkey "$PIN" "$@"; }
	t=$(jq -n --arg t "$TOKEN" '{AuthMethodName: "flotila-join", LoginToken: $t}' |
		j "https://$JOIN:4646/v1/acl/login" -X PUT --data-binary @- | jq -r '.SecretID // empty') || t=''
	[ -n "$t" ] || die "https://$JOIN:4646 did not accept the join token: expired (add the server again), or not reachable from here"
	umask 077
	mkdir -p $ETC $LIB
	chmod 0755 /etc/flotila $ETC $LIB # Postgres reads its files there
	v() { j "https://$JOIN:4646/v1/var/$1" -H "X-Nomad-Token: $t" >"$ETC/answer" && [ -s "$ETC/answer" ] || die "$2"; }
	v bootstrap/join-storage "the cluster has no bundle for storage servers: run bootstrap.sh again on its first node"
	mv $ETC/answer $ETC/answer.bundle
	v "flotila/cluster/storage/servers/$NAME" "flotila has no settings for $NAME"
	jq -S -s '.[0].Items * .[1].Items' $ETC/answer.bundle $ETC/answer >$ETC/doc.new
	valid_doc $ETC/doc.new || die "the settings of $NAME are not valid (removed meanwhile?)"
	a=$(jq -r .address $ETC/doc.new)
	ip -o -4 addr show | grep -q " $a/" || die "this machine does not have the address $a it was added with"
	old=$(jq -r '.name // empty' $DOC 2>/dev/null) || old=''
	[ -z "$old" ] || [ "$old" = "$NAME" ] || [ -f $ETC/removed ] || die "this machine is $old already: remove $old from shared storage first"
	rm -f /etc/flotila/storage-server/removed
	mv $ETC/doc.new $DOC
	echo "$JOIN" >$ETC/nomad-servers
	item version >$ETC/version
	item update_id >$ETC/update-id # its packages are new
	# Itself: piped into sh there is no file to copy.
	if [ -f "$0" ] && grep -q '^agent() {' "$0"; then
		cp "$0" $SELF
	else
		v=$(item version)
		curl -fsSL "${FLOTILA_STORAGE_SCRIPT:-https://flotila.dev/${v:+v$v/}storage-server.sh}" -o $SELF || die "cannot download the script"
	fi
	umask 022
	new_setup
	apply 1
	systemctl restart flotila-storage-agent
	log "waiting for the database"
	i=0
	until [ "$(role)" != "" ] && case $(role) in *running | *streaming) true ;; *) false ;; esac do
		i=$((i + 2))
		[ $i -lt 180 ] || die "the database does not start: journalctl -u flotila-patroni"
		sleep 2
	done
	log "$NAME is $(role)"
}

case ${1:-} in
agent) agent ;;
apply) apply ;;
upgrade) upgrade ;;
-h | --help | '') sed -n '2,17s/^# \{0,1\}//p' "$0" 2>/dev/null || true ;;
*) join "$@" ;;
esac
