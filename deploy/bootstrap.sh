#!/bin/sh
# flotila bootstrap: a bare Debian 12/13 or Ubuntu 22.04/24.04/26.04 server (amd64,
# arm64) -> Docker + Nomad + Consul (+ flotila on the first node).
#
#   curl -fsSL https://flotila.dev/bootstrap.sh | sudo sh
#
# asks for what it needs (everything can be skipped). With any flag it asks
# nothing:
#
#   curl -fsSL https://flotila.dev/bootstrap.sh \
#     | sudo sh -s -- --domain admin.example.com --email ops@example.com
#
# The first run prints the command that adds the next node. Run it again with
# the same (or no) flags at any time: it only changes what differs. State and
# secrets: /etc/flotila (root only).
#
# One server with only a public address (a cheap VPS): it is detected (or
# --single-node) and Nomad, Consul and task ports use a private dummy
# interface (flotila0, 10.250.0.1) that nothing outside the host reaches.
# A preflight checks memory, disk, ports, DNS, outbound access and the clock
# before anything is installed (--preflight: only that).
#
# Security: Nomad and Consul listen on the private address only, with gossip
# encryption, Nomad ACLs, and mTLS between all agents (Nomad RPC + HTTPS API,
# Consul RPC; CAs in /etc/flotila/tls on the first node). A host firewall
# (iptables) lets in SSH, 80/443 on edge nodes and the private network only.
set -eu

REPO=${FLOTILA_REPO:-pipozzz/flotila}
# Versions the cluster runs: a node joining later gets the same ones (the
# join command fetches the script of the first node's release). Upgrades are
# deliberate, one server at a time (the packages are held).
# CI tests these versions (ci.yml reads the two lines below); the snapshot
# job's image (jobs/snapshot.nomad.hcl) follows the Nomad minor version.
NOMAD_VERSION=${NOMAD_VERSION:-2.1.1}
CONSUL_VERSION=${CONSUL_VERSION:-2.1.1}
ETC=/etc/flotila
STATE=$ETC/node.env
TLSD=$ETC/tls
NOMAD_DATA=/opt/nomad/data
ACME_STAGING_CA=https://acme-staging-v02.api.letsencrypt.org/directory

usage() {
	cat <<'EOF'
Usage: bootstrap.sh [flags]
Without flags, on a new server and a terminal, it asks for the domain, the
contact address and the backups.

First node (Nomad + Consul server, flotila, edge):
  --domain HOST          admin UI host, routed by the edge (TLS via Let's Encrypt).
                         A new cluster without one gets a temporary name made
                         from its public address, flotila.<address>.sslip.io,
                         and the apps domain apps.<address>.sslip.io; "off":
                         no public name, the UI only through an SSH tunnel
  --single-node          one server without a private network: Nomad, Consul
                         and task ports on a dummy interface (10.250.0.1);
                         the default when the host has no private address
  --email ADDR           ACME contact
  --apps-domain DOMAIN   e.g. apps.example.com: web apps without a domain get
                         <name>-<env>-<project>.DOMAIN (point the DNS record
                         *.DOMAIN at the edge); "off" removes it. Kept until
                         changed (here or on the Edge page)
  --acme-staging         Let's Encrypt staging CA (tests: no rate limits,
                         untrusted certificates); --acme-production undoes it
  --version VER          flotila release (image tag), default: latest release
  --no-registry          leave out the build registry (git builds); default:
                         installed on this node's private address, port 5000
                         (--registry turns it back on; an installed one stays
                         until removed on the Components page)
Next nodes (the first run prints this command):
  --join IP              private IP of a server
  --join-token TOKEN     Nomad ACL token that reads the join bundle (24 h), or
                         a join JWT from flotila (Add node, cluster autoscaling)
  --pin sha256//HASH     public key of the servers' HTTPS certificate
  --server | --client    role (default: server while there are fewer than 3)
  --node-pool NAME       Nomad node pool of this client (default: default;
                         the join command must be made for it, see below)
  --intro-token JWT      with --join-token: this introduction token instead of
                         the bundle's (cluster autoscaling mints one per node)
  (--keys NOMAD:CONSUL --intro-token JWT: clusters bootstrapped without TLS)
Any node:
  --private-ip IP        address for Nomad, Consul and task ports (default:
                         the only private / VPN address on this host)
  --allow-public         allow --private-ip to be a public address (unsafe;
                         needs --trusted, or --no-firewall and your own)
  --trusted CIDR,...     with a public --private-ip: the cluster's addresses
  --no-firewall | --firewall   host firewall (iptables); default: on
  --no-edge | --edge     run the edge (Caddy on public 80/443) here; default: yes
  --public-ip IP         this edge node's public IPv4 for edge DNS (default:
                         the source address of the default route, if public)
  --cpu-total-compute N  CPU MHz, when Nomad cannot detect it
  --host-binds | --no-host-binds  let Docker tasks bind-mount host paths
                         (default: no; kept for later runs). Only the old
                         app backup kind "volume" (a host path) needs it:
                         flotila's own jobs reach volumes and the Docker
                         socket through Nomad host volumes
  --registry-address IP:PORT  the build registry's private address Docker
                         pulls from over plain HTTP (default: the first
                         node's; joining nodes get it with the join bundle)
  --preflight            only check this server (memory, disk, ports 80/443,
                         DNS of --domain, outbound HTTPS, clock) and exit
  --skip-preflight       continue when a preflight check fails (a fresh node
                         is checked before anything is installed)
Disaster recovery (a new first node, same flags as the lost cluster's):
  --restore FILE|latest  load a Nomad snapshot (the hourly backup) into the
                         new cluster: every app, database record, secret and
                         setting; "latest" fetches it from RESTIC_REPOSITORY
  --snapshot-key FILE    the snapshot key (age identity) the first run wrote:
                         decrypts an encrypted snapshot (older, unencrypted
                         ones restore without it)
On a server:
  --join-command         print a join command with a fresh token and exit
                         (with --node-pool NAME: for a client of that pool)
Hardening (first node; docs: Hardening):
  --rotate-token         a new root token (FLOTILA_TOKEN): into flotila's job
                         variable and /etc/flotila/flotila-token, the old one
                         stops working once the replicas restart; then exit
  --admin-allow LIST     only these clients reach the admin UI and API at
                         --domain: CIDR,... (e.g. 203.0.113.7,10.0.0.0/8),
                         "private" (private networks only: VPN, SSH tunnel)
                         or "off" (everyone again: the way back after a
                         lockout); hooks, pings, badges and status pages
                         stay open. Kept until changed (here or in the UI)
Backups (first node): the restic repository every database and volume backup
and the hourly Nomad Raft snapshots (all of flotila's state) go to. Without
one nothing is backed up; it can also be set later in the UI (System page).
  --backup-repo REPO     s3:https://HOST/BUCKET/PATH (AWS, B2, R2, MinIO) or
                         rest:https://HOST/PATH (restic REST server)
  --backup-password-file FILE   the repository's password (an existing
                         repository's); default: a new one is generated
  --backup-access-key ID        S3 access key ID
  --backup-secret-key-file FILE S3 secret key
  --backup-region REGION        S3 region (e.g. eu-central-1)
  The same as RESTIC_REPOSITORY RESTIC_PASSWORD AWS_ACCESS_KEY_ID
  AWS_SECRET_ACCESS_KEY AWS_DEFAULT_REGION in the environment (sudo env ...
  sh -s --). Kept in /etc/flotila/backup.env (copy it off the cluster: a
  restore needs it); a repository changed in the UI wins on later runs.
  Raft snapshots are encrypted to a key pair made on the first run with
  backups (the private key is written once to /etc/flotila/snapshot-key-*.txt:
  move it off the cluster, a restore needs it); later runs keep it.
  --snapshot-recipient KEY      encrypt to your own age public key (age1...)
                         instead; "new" makes a new pair (rotation: older
                         snapshots still need the older key)
Smaller servers (first node; kept for later runs): CENTRAL_LOGS=false and
  APP_AUTOSCALING=false leave out the logs store (640 MB of memory) and the
  autoscaler with its Prometheus (448 MB); LOGS_MAX_DISK_MB (default 8000)
  sizes the logs store's disk; --no-registry the build registry (384 MB).
Development:
  --image REF --edge-image REF   images instead of ghcr.io/pipozzz/...:<version>
  --src DIR                      repo checkout instead of the release tarball
  NOMAD_VERSION, CONSUL_VERSION  other package versions (first install only)
EOF
}

# Piped from curl (sh -s), the shell reads this script as it runs: leaving before
# its end closes the pipe and curl prints "(23) Failure writing output". Read the
# rest first; the exit status stays.
case ${0##*/} in
sh | dash | bash) [ -t 0 ] || trap 'cat >/dev/null || :' EXIT ;;
esac

die() { echo "bootstrap: $*" >&2; exit 1; }
log() { echo "==> $*"; }
warn() { echo "warning: $*" >&2; }

# no_backups_box: the summary's warning for a cluster without a backup repository.
no_backups_box() {
	cat <<'BOX'
+----------------------------------------------------------------------+
|                          !!  NO BACKUPS  !!                          |
|                                                                      |
|  No backup repository is set: databases and volumes are NOT backed   |
|  up, and losing this server loses flotila's own state.               |
|                                                                      |
|  Set one in the UI (System > Backup repository), or run this again   |
|  with --backup-repo s3:https://HOST/BUCKET/flotila                   |
|    --backup-access-key ID --backup-secret-key-file FILE              |
|  Use storage at another provider than these servers.                 |
+----------------------------------------------------------------------+
BOX
}

# snapshot_key_box FILE: the summary's message for a new snapshot key.
snapshot_key_box() {
	cat <<BOX
+----------------------------------------------------------------------+
|                 !!  SAVE THE SNAPSHOT KEY NOW  !!                    |
|                                                                      |
|  Raft snapshots (all of flotila's state) are encrypted to a new key. |
|  Without its private half no snapshot can be restored. It is shown   |
|  once here and written to (root only):                               |
BOX
	printf '|    %-66s|\n' "$1"
	cat <<'BOX'
|  Copy it to a password manager or another safe place OUTSIDE this   |
|  cluster, then delete the file on this node. A restore takes it:     |
|  bootstrap.sh --restore latest --snapshot-key FILE                   |
+----------------------------------------------------------------------+
BOX
	sed 's/^/    /' "$1"
}

# value VAR FLAG ARG: checks that ARG exists and is not another flag
value() {
	case ${3:-} in "" | --*) die "$2 needs a value" ;; esac
	eval "$1=\$3"
}

O_DOMAIN='' O_EMAIL='' O_VERSION='' O_PRIV='' O_JOIN='' O_ROLE='' O_KEYS='' O_INTRO='' O_IMAGE='' O_EDGE_IMAGE='' O_SRC='' O_CPU=''
O_NOEDGE='' O_BINDS='' O_PUBLIC='' O_PUBLIC_IP='' O_RESTORE='' JOIN_CMD_ONLY='' O_JTOKEN='' O_PIN='' O_TRUSTED='' O_FIREWALL='' O_STAGING='' O_POOL=''
O_SINGLE='' O_SKIP_PRE='' PREFLIGHT_ONLY='' O_REG='' O_REG_ADDR='' ROTATE_ONLY='' O_ADMIN_ALLOW='' O_APPS_DOMAIN=''
O_BREPO='' O_BPWFILE='' O_BKEY='' O_BSECRETFILE='' O_BREGION=''
O_SNAPKEY='' O_SNAPRCPT=''
NARGS=$#
while [ $# -gt 0 ]; do
	a=$1
	shift
	case $a in --*=*) set -- "${a#*=}" "$@"; a=${a%%=*} ;; esac
	case $a in
	--domain) value O_DOMAIN "$a" "$@"; shift ;;
	--email) value O_EMAIL "$a" "$@"; shift ;;
	--version) value O_VERSION "$a" "$@"; shift ;;
	--private-ip) value O_PRIV "$a" "$@"; shift ;;
	--join) value O_JOIN "$a" "$@"; shift ;;
	--keys) value O_KEYS "$a" "$@"; shift ;;
	--intro-token) value O_INTRO "$a" "$@"; shift ;;
	--join-token) value O_JTOKEN "$a" "$@"; shift ;;
	--pin) value O_PIN "$a" "$@"; shift ;;
	--node-pool) value O_POOL "$a" "$@"; shift ;;
	--trusted) value O_TRUSTED "$a" "$@"; shift ;;
	--firewall) O_FIREWALL=true ;;
	--no-firewall) O_FIREWALL=false ;;
	--acme-staging) O_STAGING=true ;;
	--acme-production) O_STAGING=false ;;
	--image) value O_IMAGE "$a" "$@"; shift ;;
	--edge-image) value O_EDGE_IMAGE "$a" "$@"; shift ;;
	--src) value O_SRC "$a" "$@"; shift ;;
	--cpu-total-compute) value O_CPU "$a" "$@"; shift ;;
	--server) O_ROLE=server ;;
	--client) O_ROLE=client ;;
	--no-edge) O_NOEDGE=1 ;;
	--edge) O_NOEDGE=0 ;;
	--host-binds) O_BINDS=true ;;
	--no-host-binds) O_BINDS=false ;;
	--allow-public) O_PUBLIC=1 ;;
	--public-ip) value O_PUBLIC_IP "$a" "$@"; shift ;;
	--join-command) JOIN_CMD_ONLY=1 ;;
	--rotate-token) ROTATE_ONLY=1 ;;
	--admin-allow) value O_ADMIN_ALLOW "$a" "$@"; shift ;;
	--apps-domain) value O_APPS_DOMAIN "$a" "$@"; shift ;;
	--single-node) O_SINGLE=1 ;;
	--registry) O_REG=true ;;
	--no-registry) O_REG=false ;;
	--registry-address) value O_REG_ADDR "$a" "$@"; shift ;;
	--preflight) PREFLIGHT_ONLY=1 ;;
	--skip-preflight) O_SKIP_PRE=1 ;;
	--restore) value O_RESTORE "$a" "$@"; shift ;;
	--backup-repo) value O_BREPO "$a" "$@"; shift ;;
	--backup-password-file) value O_BPWFILE "$a" "$@"; shift ;;
	--backup-access-key) value O_BKEY "$a" "$@"; shift ;;
	--backup-secret-key-file) value O_BSECRETFILE "$a" "$@"; shift ;;
	--backup-region) value O_BREGION "$a" "$@"; shift ;;
	--snapshot-key) value O_SNAPKEY "$a" "$@"; shift ;;
	--snapshot-recipient) value O_SNAPRCPT "$a" "$@"; shift ;;
	-h | --help) usage; exit 0 ;;
	*) usage >&2; die "unknown flag: $a" ;;
	esac
done

# Everything below ends up in HCL, systemd or shell files: allow only safe
# characters.
check() { # name value extended-regex
	[ -z "$2" ] || printf '%s\n' "$2" | grep -Eqx "$3" || die "invalid $1: $2"
}
IPV4='([0-9]{1,3}\.){3}[0-9]{1,3}'
check --domain "$O_DOMAIN" '[A-Za-z0-9.-]+'
check --email "$O_EMAIL" '[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+'
check --version "$O_VERSION" 'v?[A-Za-z0-9._-]+'
check --private-ip "$O_PRIV" "$IPV4"
check --join "$O_JOIN" "$IPV4"
check --public-ip "$O_PUBLIC_IP" "$IPV4"
check --registry-address "$O_REG_ADDR" "$IPV4:[0-9]{1,5}"
check --keys "$O_KEYS" '[A-Za-z0-9+/_=-]+:[A-Za-z0-9+/_=-]+'
check --intro-token "$O_INTRO" '[A-Za-z0-9._-]+'
check --join-token "$O_JTOKEN" '[0-9a-f-]{36}|[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+'
check --pin "$O_PIN" 'sha256//[A-Za-z0-9+/]{43}='
check --trusted "$O_TRUSTED" "$IPV4/[0-9]{1,2}(,$IPV4/[0-9]{1,2})*"
check --image "$O_IMAGE" '[A-Za-z0-9._:/@-]+'
check --edge-image "$O_EDGE_IMAGE" '[A-Za-z0-9._:/@-]+'
check --src "$O_SRC" '/[A-Za-z0-9._/-]*'
check --cpu-total-compute "$O_CPU" '[0-9]+'
check --node-pool "$O_POOL" '[A-Za-z0-9_-]{1,128}'
check --restore "$O_RESTORE" '/[A-Za-z0-9._/-]+|latest'
check --snapshot-key "$O_SNAPKEY" '/[A-Za-z0-9._/-]+'
# age X25519 public keys: bech32 (no 1, b, i, o after the prefix).
AGE_RECIPIENT='age1[02-9ac-hj-np-z]{58}'
check --snapshot-recipient "$O_SNAPRCPT" "$AGE_RECIPIENT|new"
# --admin-allow: off, private, or up to 20 real IPv4/IPv6 addresses or CIDR
# ranges (a malformed one would break the edge's Caddyfile; /0 is everyone).
valid_admin_allow() {
	case $1 in
	off | private) return 0 ;;
	*[!0-9A-Fa-f:./,]* | '') return 1 ;;
	esac
	printf '%s\n' "$1" | tr ',' '\n' | awk -F/ '
	function v4(a,   n, p, i) {
		n = split(a, p, ".")
		if (n != 4) return 0
		for (i = 1; i <= 4; i++) if (p[i] !~ /^(0|[1-9][0-9]?[0-9]?)$/ || p[i] + 0 > 255) return 0
		return 1
	}
	function v6(a,   n, g, i, dbl, last, groups) {
		if (a !~ /:/ || a ~ /:::/) return 0
		dbl = gsub(/::/, ":z:", a)
		if (dbl > 1) return 0
		n = split(a, g, ":")
		groups = 0
		for (i = 1; i <= n; i++) {
			if (g[i] == "" || g[i] == "z") continue
			if (i == n && g[i] ~ /\./) { if (!v4(g[i])) return 0; groups += 2; continue }
			if (g[i] !~ /^[0-9A-Fa-f]+$/ || length(g[i]) > 4) return 0
			groups++
		}
		return dbl ? groups < 8 : groups == 8
	}
	NF < 1 || NF > 2 { bad = 1; next }
	{
		if (v4($1)) max = 32
		else if (v6($1)) max = 128
		else { bad = 1; next }
		if (NF == 2 && ($2 !~ /^[0-9]+$/ || length($2) > 3 || $2 + 0 > max || $2 + 0 == 0)) bad = 1
	}
	END { exit (bad || NR == 0 || NR > 20) }'
}
O_APPS_DOMAIN=$(printf '%s' "$O_APPS_DOMAIN" | tr '[:upper:]' '[:lower:]')
O_APPS_DOMAIN=${O_APPS_DOMAIN#\*.}
[ -z "$O_APPS_DOMAIN" ] || [ "$O_APPS_DOMAIN" = off ] ||
	printf '%s' "$O_APPS_DOMAIN" | grep -Eq '^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,63}$' ||
	die "invalid --apps-domain: a domain such as apps.example.com, or off: $O_APPS_DOMAIN"
[ -z "$O_ADMIN_ALLOW" ] || valid_admin_allow "$O_ADMIN_ALLOW" ||
	die "invalid --admin-allow: off, private, or up to 20 IPv4/IPv6 addresses and CIDR ranges separated by commas: $O_ADMIN_ALLOW"
# Platform settings from the environment (first node), kept in node.env.
E_LOGS=${CENTRAL_LOGS:-} E_AUTOSCALING=${APP_AUTOSCALING:-} E_LOGS_DISK=${LOGS_MAX_DISK_MB:-}
check CENTRAL_LOGS "$E_LOGS" 'true|false'
check APP_AUTOSCALING "$E_AUTOSCALING" 'true|false'
check LOGS_MAX_DISK_MB "$E_LOGS_DISK" '[1-9][0-9]{2,6}'
# Read by the preflight's disk estimate (and install.sh).
check TRACES_MAX_DISK_MB "${TRACES_MAX_DISK_MB:-}" '[1-9][0-9]{2,6}'
check PROFILES_MAX_DISK_MB "${PROFILES_MAX_DISK_MB:-}" '[1-9][0-9]{2,6}'
check --backup-repo "$O_BREPO" '(s3:(https?:)?(//)?[A-Za-z0-9._:@-]+/[A-Za-z0-9]|rest:)[A-Za-z0-9._~:/?#@!&*+,;=%-]{2,500}'
check --backup-password-file "$O_BPWFILE" '/[A-Za-z0-9._/-]+'
check --backup-access-key "$O_BKEY" '[A-Za-z0-9+/=._-]{1,256}'
check --backup-secret-key-file "$O_BSECRETFILE" '/[A-Za-z0-9._/-]+'
check --backup-region "$O_BREGION" '[a-z0-9-]{1,64}'

[ "$(id -u)" = 0 ] || die "run as root (sudo sh -s -- ...)"

# --- state -------------------------------------------------------------------
# node.env: KEY='value' lines; flags override, everything else is kept.
MODE='' ROLE='' PRIV='' IFACE='' JOIN='' SERVERS='' EDGE='' NOMAD_KEY='' CONSUL_KEY='' DOMAIN='' EMAIL='' VERSION='' IMAGE='' EDGE_IMAGE='' SRC='' CPU=''
TLS='' FIREWALL='' TRUSTED='' ACME_STAGING='' PUBLIC='' CACL='' CONSUL_AGENT_TOKEN='' NODE_POOL='' PUBLIC_IP=''
SINGLE='' RESERVED_CPU='' RESERVED_MEM='' P_LOGS='' P_AUTOSCALING='' P_LOGS_DISK='' P_REGISTRY='' REGISTRY_ADDR='' HOST_BINDS=''
FRESH=1
if [ -f "$STATE" ]; then
	FRESH=''
	# shellcheck disable=SC1090
	. "$STATE"
fi
[ -z "$E_LOGS" ] || P_LOGS=$E_LOGS
[ -z "$E_AUTOSCALING" ] || P_AUTOSCALING=$E_AUTOSCALING
[ -z "$E_LOGS_DISK" ] || P_LOGS_DISK=$E_LOGS_DISK
[ -z "$O_REG" ] || P_REGISTRY=$O_REG
# What Docker trusts now (a moved address replaces it).
OLD_REGISTRY_ADDR=$REGISTRY_ADDR

save_state() {
	umask 077
	mkdir -p "$ETC"
	{
		for k in MODE ROLE PRIV IFACE JOIN SERVERS EDGE NOMAD_KEY CONSUL_KEY DOMAIN EMAIL VERSION IMAGE EDGE_IMAGE SRC CPU TLS FIREWALL TRUSTED ACME_STAGING PUBLIC CACL CONSUL_AGENT_TOKEN NODE_POOL PUBLIC_IP \
			SINGLE RESERVED_CPU RESERVED_MEM P_LOGS P_AUTOSCALING P_LOGS_DISK P_REGISTRY REGISTRY_ADDR HOST_BINDS; do
			eval "v=\${$k}"
			# shellcheck disable=SC2154
			printf "%s='%s'\n" "$k" "$v"
		done
	} >"$STATE.tmp"
	mv "$STATE.tmp" "$STATE"
	umask 022
}

# --- helpers -----------------------------------------------------------------
# wait_for SECONDS DESCRIPTION CMD...: until CMD succeeds (no DESCRIPTION: quiet)
wait_for() {
	t=$1 d=$2
	shift 2
	i=0
	until "$@" >/dev/null 2>&1; do
		i=$((i + 2))
		[ $i -le "$t" ] || { [ -z "$d" ] || warn "timed out waiting for $d"; return 1; }
		sleep 2
	done
}

is_private() { # RFC 1918 or CGNAT (100.64.0.0/10: Tailscale and others)
	o1=${1%%.*} r=${1#*.}
	o2=${r%%.*}
	case $o1 in
	10) return 0 ;;
	172) [ "$o2" -ge 16 ] && [ "$o2" -le 31 ] ;;
	192) [ "$o2" = 168 ] ;;
	100) [ "$o2" -ge 64 ] && [ "$o2" -le 127 ] ;;
	*) return 1 ;;
	esac
}

is_vpn() { # WireGuard and similar overlay interfaces
	case $1 in wg* | tailscale* | nebula* | zt*) return 0 ;; esac
	ip -d link show dev "$1" 2>/dev/null | grep -qw wireguard
}

# "iface addr" per global IPv4 address, without container/VM bridges
addresses() {
	ip -o -4 addr show scope global | while read -r _ ifc _ cidr _; do
		ifc=${ifc%%@*}
		case $ifc in docker* | br-* | veth* | cni* | nomad | virbr* | flannel* | cali* | vxlan* | lxc* | lxd*) continue ;; esac
		echo "$ifc ${cidr%/*}"
	done
}

# One server without a private network: Nomad, Consul and task ports on a
# dummy interface (single_net below). Not routed anywhere, so only this host
# (and its containers) reach it; the firewall stays closed as on a cluster.
SINGLE_IFACE=flotila0 SINGLE_IP=10.250.0.1

detect_ip() {
	if [ -n "$O_PRIV" ]; then
		PRIV=$O_PRIV
		# Leaving single-node mode: a private network to grow the cluster on.
		[ "$PRIV" = "$SINGLE_IP" ] || SINGLE=''
	elif [ -n "$O_SINGLE" ]; then
		SINGLE=1
	elif [ -z "$PRIV" ]; then
		# A private address on an interface that also has a public one is
		# not a private network (DigitalOcean's anchor IP, Linode's private
		# IP on eth0): the firewall trusts the whole interface. Neither is a
		# dummy left by an earlier, interrupted single-node run.
		pubif=$(addresses | while read -r ifc a; do is_private "$a" || echo "$ifc"; done | sort -u | tr '\n' ' ')
		c=$(addresses | while read -r ifc a; do
			[ "$ifc" != "$SINGLE_IFACE" ] || continue
			case " $pubif " in *" $ifc "*) is_vpn "$ifc" || continue ;; esac
			if is_private "$a" || is_vpn "$ifc"; then echo "$a ($ifc)"; fi
		done)
		case $(printf '%s' "$c" | grep -c .) in
		1) PRIV=${c%% *} ;;
		0)
			if [ "$MODE" = init ] && [ -n "$FRESH" ]; then
				SINGLE=1
				log "no private address on this host: single-node mode (--single-node)"
			else
				die "no private address found (RFC 1918, 100.64/10 or VPN). Nomad and Consul
must not listen on a public address: set up a private network or WireGuard, or
pass --private-ip (with --allow-public if it is public, firewall it yourself)."
			fi
			;;
		*) die "several private addresses, pick one with --private-ip (or --single-node):
$c" ;;
		esac
	fi
	if [ "$SINGLE" = 1 ]; then
		PRIV=$SINGLE_IP IFACE=$SINGLE_IFACE
		return
	fi
	IFACE=$(addresses | while read -r ifc a; do [ "$a" = "$PRIV" ] && echo "$ifc" && break; done)
	[ -n "$IFACE" ] || die "$PRIV is not an address of this host"
	[ -z "$O_PUBLIC" ] || PUBLIC=1
	if ! is_private "$PRIV" && ! is_vpn "$IFACE" && [ -z "$PUBLIC" ]; then
		die "$PRIV is public: Nomad and Consul would be reachable from the internet.
Use a private address, or --allow-public if a firewall protects it."
	fi
	n=$(ip -o -4 addr show dev "$IFACE" scope global | grep -c .)
	[ "$n" -le 1 ] || warn "$IFACE has $n IPv4 addresses; Nomad may publish task ports on any of them. A dedicated private interface is safer."
}

# single_net: the dummy interface, now and at every boot (before Docker,
# Consul and Nomad start).
single_net() {
	tmp=$(mktemp)
	cat >"$tmp" <<EOF
[Unit]
Description=flotila single-node network ($SINGLE_IFACE, $SINGLE_IP)
DefaultDependencies=no
After=local-fs.target
Before=network-online.target docker.service consul.service nomad.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'ip link show $SINGLE_IFACE >/dev/null 2>&1 || ip link add $SINGLE_IFACE type dummy; ip addr replace $SINGLE_IP/32 dev $SINGLE_IFACE; ip link set $SINGLE_IFACE up'

[Install]
WantedBy=multi-user.target
EOF
	install_file "$tmp" /etc/systemd/system/flotila-net.service 0644 && systemctl daemon-reload
	systemctl enable -q flotila-net
	systemctl start flotila-net ||
		die "cannot create the dummy interface $SINGLE_IFACE (no dummy kernel module? OpenVZ/LXC containers lack it):
use a KVM server, or a private network with --private-ip"
	ip -o -4 addr show dev "$SINGLE_IFACE" | grep -q " $SINGLE_IP/" ||
		die "$SINGLE_IFACE has no $SINGLE_IP: journalctl -u flotila-net"
}

# install_file SRC DST MODE [OWNER]: replaces DST if different; returns 0 if changed
install_file() {
	if [ -f "$2" ] && cmp -s "$1" "$2"; then
		rm -f "$1"
		return 1
	fi
	install -m "$3" "$1" "$2"
	[ -z "${4:-}" ] || chown "$4" "$2"
	rm -f "$1"
}

hcl_list() { # a b c -> "a", "b", "c"
	out=
	for x in "$@"; do out="$out${out:+, }\"$x\""; done
	printf '%s' "$out"
}

# The local Nomad API: HTTPS with the cluster CA (TLS), plain HTTP on
# clusters bootstrapped before TLS. NOMAD_ADDR/NOMAD_CACERT for the CLI.
nomad_env() {
	if [ "$TLS" = 1 ]; then
		NOMAD_ADDR=https://127.0.0.1:4646 NOMAD_CACERT=/etc/nomad.d/tls/ca.pem
	else
		NOMAD_ADDR=http://127.0.0.1:4646 NOMAD_CACERT=
	fi
	NOMAD_CLI_SHOW_HINTS=0
	export NOMAD_ADDR NOMAD_CACERT NOMAD_CLI_SHOW_HINTS
	[ -n "$NOMAD_CACERT" ] || unset NOMAD_CACERT
}
ncurl() { # path [curl args]: the local Nomad API
	p=$1
	shift
	if [ "$TLS" = 1 ]; then
		curl -sf --cacert /etc/nomad.d/tls/ca.pem "https://127.0.0.1:4646$p" "$@"
	else
		curl -sf "http://127.0.0.1:4646$p" "$@"
	fi
}
nomad_up() { ncurl /v1/status/leader | grep -q ':'; }
consul_up() { curl -sf http://127.0.0.1:8500/v1/status/leader | grep -q ':'; }

token() { cat "$ETC/nomad-management.token"; }

# sha256 of the public key of a certificate, as curl --pinnedpubkey wants it
pubkey_pin() {
	echo "sha256//$(openssl x509 -in "$1" -noout -pubkey | openssl pkey -pubin -outform der |
		openssl dgst -sha256 -binary | base64)"
}

# --- join command (on a server) ----------------------------------------------
# TLS clusters: what a new node needs (gossip keys, agent certificates, a
# client introduction token) is stored in the Nomad variable bootstrap/join;
# the command carries a 24 h ACL token that can read only that variable, and
# the pin of the servers' HTTPS key, so the bundle travels over verified TLS.
JOIN_POLICY='namespace "default" {
  variables {
    path "bootstrap/join" {
      capabilities = ["read"]
    }
    path "bootstrap/join-client" {
      capabilities = ["read"]
    }
    path "bootstrap/join-intro" {
      capabilities = ["read"]
    }
  }
}'
# Clients (--client) read bootstrap/join-client: no server certificates. flotila
# (cluster autoscaling, Add node) joins clients with a JWT it signs per node or
# command (autoscale_join below); the JWT logs in as a token that can read only
# that bundle (no introduction token: flotila makes one per node). Join
# commands also read the 24 h introduction token in bootstrap/join-intro.
CLIENT_JOIN_POLICY='namespace "default" {
  variables {
    path "bootstrap/join-client" {
      capabilities = ["read"]
    }
  }
}'
# The node agent (flotila-agent, below) reads the operation flotila asks of
# its node and reports back; one token for all agents, in the join bundles.
AGENT_POLICY='namespace "default" {
  variables {
    path "flotila/cluster/ops/*" {
      capabilities = ["read"]
    }
    path "flotila/cluster/agents/*" {
      capabilities = ["read", "write"]
    }
    path "flotila/cluster/netiso/rules" {
      capabilities = ["read"]
    }
    path "flotila/cluster/scheduler" {
      capabilities = ["read"]
    }
    path "flotila/cluster/netiso/nodes/*" {
      capabilities = ["read", "write"]
    }
    path "flotila/cluster/storage/nodes/*" {
      capabilities = ["read"]
    }
    path "flotila/cluster/storage/reports/*" {
      capabilities = ["read", "write"]
    }
  }
}'
# The database servers of shared storage (storage-server.sh) are not nodes.
# Their bundle has no certificates of Nomad; flotila itself cannot read it.
# STORAGE_POLICY: to join, and then the token of those servers for good.
STORAGE_POLICY='namespace "default" {
  variables {
    path "bootstrap/join-storage" {
      capabilities = ["read"]
    }
    path "flotila/cluster/storage/servers/*" {
      capabilities = ["read"]
    }
    path "flotila/cluster/storage/reports/*" {
      capabilities = ["read", "write"]
    }
  }
}'
agent_token_ensure() { # needs NOMAD_TOKEN (management); sets AGENT_TOKEN
	f=$(mktemp)
	printf '%s\n' "$AGENT_POLICY" >"$f"
	nomad acl policy apply -description "flotila node agents: upgrades, network isolation, shared storage" flotila-agent "$f" >/dev/null
	rm -f "$f"
	AGENT_TOKEN=$(cat "$ETC/nomad-agent.token" 2>/dev/null || true)
	if [ -z "$AGENT_TOKEN" ] || ! ncurl /v1/acl/token/self -H "X-Nomad-Token: $AGENT_TOKEN" >/dev/null; then
		AGENT_TOKEN=$(nomad acl token create -name "flotila node agents" -policy flotila-agent -json | jq -r .SecretID) ||
			die "could not create the node agent token"
		(umask 077; printf '%s\n' "$AGENT_TOKEN" >"$ETC/nomad-agent.token")
	fi
}

# Where the next node fetches this script: the same release as this node.
# https://flotila.dev serves main at /bootstrap.sh and each release at
# /v<version>/bootstrap.sh (docs/.vitepress/config.mts); a fork (FLOTILA_REPO)
# uses its own GitHub repo.
script_url() {
	ref=main
	case $VERSION in "" | custom) ;; *) ref=v$VERSION ;; esac
	if [ "$REPO" != pipozzz/flotila ]; then
		echo "https://raw.githubusercontent.com/$REPO/$ref/deploy/bootstrap.sh"
	elif [ "$ref" = main ]; then
		echo "https://flotila.dev/bootstrap.sh"
	else
		echo "https://flotila.dev/$ref/bootstrap.sh"
	fi
}

print_join() {
	nomad_env
	NOMAD_TOKEN=$(token)
	export NOMAD_TOKEN
	intro=$(nomad node intro create -ttl 24h -t '{{.JWT}}') ||
		die "could not create an introduction token"
	# Introduction tokens are bound to a node pool.
	pintro=$intro poolflags=''
	if [ -n "$O_POOL" ]; then
		pintro=$(nomad node intro create -ttl 24h -node-pool "$O_POOL" -t '{{.JWT}}') ||
			die "could not create an introduction token"
		poolflags=" --client --node-pool $O_POOL"
	fi
	url=$(script_url)
	if [ "$TLS" != 1 ]; then
		cat <<EOF
curl -fsSL $url | sudo sh -s -- \\
  --join $PRIV --keys '$NOMAD_KEY:$CONSUL_KEY' \\
  --intro-token '$intro'${REGISTRY_ADDR:+ --registry-address $REGISTRY_ADDR}
EOF
		return
	fi
	agent_token_ensure
	jq -n --arg nomad_key "$NOMAD_KEY" --arg consul_key "$CONSUL_KEY" --arg intro_token "$intro" \
		--arg consul_agent_token "$CONSUL_AGENT_TOKEN" --arg agent_token "$AGENT_TOKEN" --arg registry "$REGISTRY_ADDR" \
		--rawfile nomad_ca "$TLSD/nomad-ca.pem" \
		--rawfile nomad_server_cert "$TLSD/nomad-server.pem" --rawfile nomad_server_key "$TLSD/nomad-server-key.pem" \
		--rawfile nomad_client_cert "$TLSD/nomad-client.pem" --rawfile nomad_client_key "$TLSD/nomad-client-key.pem" \
		--rawfile consul_ca "$TLSD/consul-ca.pem" \
		--rawfile consul_server_cert "$TLSD/consul-server.pem" --rawfile consul_server_key "$TLSD/consul-server-key.pem" \
		'{Items: $ARGS.named}' | ncurl /v1/var/bootstrap/join -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
		die "could not store the join bundle"
	put_client_bundle
	jq -n --arg intro_token "$pintro" '{Items: $ARGS.named}' |
		ncurl /v1/var/bootstrap/join-intro -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
		die "could not store the introduction token"
	f=$(mktemp)
	printf '%s\n' "$JOIN_POLICY" >"$f"
	nomad acl policy apply -description "bootstrap.sh: read the join bundle" flotila-join "$f" >/dev/null
	rm -f "$f"
	jt=$(nomad acl token create -name "bootstrap join" -policy flotila-join -ttl 24h -json | jq -r .SecretID) ||
		die "could not create a join token"
	cat <<EOF
curl -fsSL $url | sudo sh -s -- \\
  --join $PRIV --join-token $jt \\
  --pin '$(pubkey_pin "$TLSD/nomad-server.pem")'$poolflags
EOF
}

put_client_bundle() {
	[ -n "${AGENT_TOKEN:-}" ] || agent_token_ensure
	jq -n --arg nomad_key "$NOMAD_KEY" --arg consul_key "$CONSUL_KEY" \
		--arg consul_agent_token "$CONSUL_AGENT_TOKEN" --arg agent_token "$AGENT_TOKEN" --arg registry "$REGISTRY_ADDR" \
		--rawfile nomad_ca "$TLSD/nomad-ca.pem" \
		--rawfile nomad_client_cert "$TLSD/nomad-client.pem" --rawfile nomad_client_key "$TLSD/nomad-client-key.pem" \
		--rawfile consul_ca "$TLSD/consul-ca.pem" \
		'{Items: $ARGS.named}' | ncurl /v1/var/bootstrap/join-client -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
		die "could not store the client join bundle"
}

# storage_join: what flotila needs to add a database server of shared storage:
# the bundle, and a binding rule that lets only the join JWTs flotila signs for
# such servers (subject shared-storage:<name>) read it.
storage_join() {
	f=$(mktemp)
	printf '%s\n' "$STORAGE_POLICY" >"$f"
	nomad acl policy apply -description "flotila shared storage: database servers" flotila-storage-server "$f" >/dev/null
	rm -f "$f"
	st=$(cat "$ETC/nomad-storage.token" 2>/dev/null || true)
	if [ -z "$st" ] || ! ncurl /v1/acl/token/self -H "X-Nomad-Token: $st" >/dev/null; then
		st=$(nomad acl token create -name "flotila storage servers" -policy flotila-storage-server -json | jq -r .SecretID) ||
			die "could not create the storage servers' token"
		(umask 077; printf '%s\n' "$st" >"$ETC/nomad-storage.token")
	fi
	jq -n --arg consul_key "$CONSUL_KEY" --arg consul_agent_token "$CONSUL_AGENT_TOKEN" \
		--arg consul_token "$(cat "$ETC/consul-storage.token")" --arg nomad_token "$st" \
		--arg consul_version "$(dpkg-query -W -f '${Version}' consul | sed 's/-[0-9]*$//')" \
		--rawfile nomad_ca "$TLSD/nomad-ca.pem" --rawfile consul_ca "$TLSD/consul-ca.pem" \
		'{Items: $ARGS.named}' | ncurl /v1/var/bootstrap/join-storage -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
		die "could not store the storage servers' bundle"
	if [ "$(printf '%s' "$1" | jq '[.[] | select(.AuthMethod == "flotila-join" and .BindName == "flotila-storage-server")] | length')" = 0 ]; then
		jq -n '{AuthMethod: "flotila-join", BindType: "policy", BindName: "flotila-storage-server",
			Selector: "value.node matches \"^shared-storage:\"",
			Description: "flotila join JWTs of shared storage servers"}' |
			ncurl /v1/acl/binding-rule -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
			die "could not create the storage servers' binding rule"
	fi
}

# What flotila's cluster autoscaling and Add node need to join a client: the
# pin, the script ref, and (#572) an ECDSA P-256 key flotila signs short-lived join
# JWTs with. The Nomad JWT auth method flotila-join trusts its public half; its
# binding rule gives a login the policy flotila-join-client (read the client
# bundle) for at most 10 minutes. The key is kept across re-runs. The
# long-lived token older runs stored ("flotila cluster autoscaling") is
# revoked. A release older than join JWTs (--version) keeps that token.
JOIN_JWT_SINCE=0.28.0
join_jwt_release() { # this release's control plane and bootstrap.sh sign/accept join JWTs
	case $VERSION in "" | custom) return 0 ;; esac
	[ "$(printf '%s\n%s\n' "$JOIN_JWT_SINCE" "${VERSION%%-*}" | sort -V | head -n1)" = "$JOIN_JWT_SINCE" ]
}
autoscale_join() {
	nomad_env
	NOMAD_TOKEN=$(token)
	export NOMAD_TOKEN
	put_client_bundle
	f=$(mktemp)
	printf '%s\n' "$CLIENT_JOIN_POLICY" >"$f"
	nomad acl policy apply -description "bootstrap.sh: read the client join bundle" flotila-join-client "$f" >/dev/null
	rm -f "$f"
	cur=$(ncurl /v1/var/flotila/cluster/join -H "X-Nomad-Token: $NOMAD_TOKEN") || cur='{}'
	jt=$(printf '%s' "$cur" | jq -r '.Items.join_token // empty')
	url=$(script_url)
	pin=$(pubkey_pin "$TLSD/nomad-server.pem")
	if ! join_jwt_release; then
		if [ -z "$jt" ] || ! ncurl /v1/acl/token/self -H "X-Nomad-Token: $jt" >/dev/null; then
			jt=$(nomad acl token create -name "flotila cluster autoscaling" -policy flotila-join-client -json | jq -r .SecretID) ||
				die "could not create the autoscaling join token"
		fi
		jq -n --arg join_token "$jt" --arg pin "$pin" --arg script "$url" \
			'{Items: $ARGS.named}' | ncurl /v1/var/flotila/cluster/join -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
			die "could not store the autoscaling join settings"
		return
	fi
	# --- join JWT (#572) ---
	key=$(printf '%s' "$cur" | jq -r '.Items.jwt_key // empty')
	# P-256: Nomad's JWT auth method reads RSA and ECDSA keys only.
	if [ -z "$key" ] || ! printf '%s\n' "$key" | openssl pkey -noout -text 2>/dev/null | grep -q prime256v1; then
		key=$(openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256) || die "could not create the join key"
	fi
	pub=$(printf '%s\n' "$key" | openssl pkey -pubout) || die "could not read the join key"
	m=$(jq -n --arg pub "$pub" '{Name: "flotila-join", Type: "JWT", TokenLocality: "local",
		MaxTokenTTL: "10m", TokenNameFormat: "flotila-join-${value.node}",
		Config: {JWTValidationPubKeys: [$pub], SigningAlgs: ["ES256"],
			BoundIssuer: ["flotila"], BoundAudiences: ["flotila-join"], ClaimMappings: {sub: "node"}}}')
	if ncurl /v1/acl/auth-method/flotila-join -H "X-Nomad-Token: $NOMAD_TOKEN" >/dev/null; then
		printf '%s' "$m" | ncurl /v1/acl/auth-method/flotila-join -X POST -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null
	else
		printf '%s' "$m" | ncurl /v1/acl/auth-method -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null
	fi || die "could not set up the join auth method"
	rules=$(ncurl /v1/acl/binding-rules -H "X-Nomad-Token: $NOMAD_TOKEN") || die "could not list the binding rules"
	if [ "$(printf '%s' "$rules" | jq '[.[] | select(.AuthMethod == "flotila-join" and .BindName == "flotila-join-client")] | length')" = 0 ]; then
		jq -n '{AuthMethod: "flotila-join", BindType: "policy", BindName: "flotila-join-client",
			Description: "flotila join JWTs: read the client join bundle"}' |
			ncurl /v1/acl/binding-rule -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
			die "could not create the join binding rule"
	fi
	storage=''
	if [ "$CACL" = 1 ]; then
		storage_join "$rules"
		storage=${url%bootstrap.sh}storage-server.sh
	fi
	jq -n --arg jwt_key "$key" --arg pin "$pin" --arg script "$url" --arg storage_script "$storage" \
		'{Items: $ARGS.named}' | ncurl /v1/var/flotila/cluster/join -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
		die "could not store the autoscaling join settings"
	# The long-lived token of older runs: revoked once the key is stored
	# (every token of that name, so a repeat or a lost reference is fine).
	old=$(ncurl /v1/acl/tokens -H "X-Nomad-Token: $NOMAD_TOKEN" |
		jq -r '.[] | select(.Name == "flotila cluster autoscaling") | .AccessorID') || old=''
	for a in $old; do
		if nomad acl token delete "$a" >/dev/null; then
			log "revoked the long-lived autoscaling join token"
		else
			warn "could not revoke the long-lived autoscaling join token $a (run bootstrap.sh again)"
		fi
	done
	# --- end join JWT ---
}

# Single-node mode: other machines cannot reach Nomad on the dummy address.
single_grow() {
	cat <<EOF
this server runs alone (single-node mode, Nomad and Consul on $SINGLE_IP).
To add nodes: give it a private network (the provider's private network or
WireGuard), run bootstrap.sh again with --private-ip <its address there>
(Nomad and Consul move to it), then --join-command.
EOF
}

if [ -n "$JOIN_CMD_ONLY" ]; then
	[ "$ROLE" = server ] && [ -f "$ETC/nomad-management.token" ] ||
		die "--join-command runs on the first node (needs $ETC/nomad-management.token)"
	[ "$SINGLE" != 1 ] || die "$(single_grow)"
	print_join
	exit 0
fi

# --- hardening (first node) ---------------------------------------------------
# fapi_with TOKEN-FILE PATH: flotila's API with a root token (the token
# through curl's config on stdin, not in its arguments). A root token
# restricted to break-glass use needs a reason: these calls give one (they
# show up as root_token_used).
cp_addr() {
	a=$(curl -sf 'http://127.0.0.1:8500/v1/health/service/flotila?passing' | jq -r '.[0].Service | "\(.Address):\(.Port)"' 2>/dev/null) || a=''
	case $a in *:[0-9]*) printf '%s' "$a" ;; *) return 1 ;; esac
}
fapi_with() { # TOKEN-FILE PATH [curl args]
	a=$(cp_addr) || return 1
	f=$1 u=$2
	shift 2
	printf 'header = "Authorization: Bearer %s"\nheader = "X-Flotila-Break-Glass: bootstrap.sh on %s"\n' "$(cat "$f")" "$(hostname)" |
		curl -sf --max-time 60 -K - "$@" "http://$a$u"
}

# rotate_token: a new root token. The job's variable first (its template
# restarts the replicas with it), then the node file; other items of the
# variable (metrics token, trusted proxies) are kept.
rotate_token() {
	[ "$MODE" = init ] && [ -f "$ETC/nomad-management.token" ] && [ -s "$ETC/flotila-token" ] ||
		die "--rotate-token runs on the first node (needs $ETC/nomad-management.token and $ETC/flotila-token)"
	nomad_env
	NOMAD_TOKEN=$(token)
	export NOMAD_TOKEN
	cur=$(nomad var get -out json nomad/jobs/flotila) || die "cannot read the variable nomad/jobs/flotila"
	(umask 077; head -c 32 /dev/urandom | base64 | tr -d '\n=+/' >"$ETC/flotila-token.new")
	[ -s "$ETC/flotila-token.new" ] || die "could not generate a token"
	# The token through the environment, never in a command line (ps). No
	# -force: the spec's ModifyIndex makes it check-and-set, so a change in
	# between fails instead of being overwritten.
	if ! printf '%s' "$cur" | NEW_TOKEN=$(cat "$ETC/flotila-token.new") jq '.Items.FLOTILA_TOKEN = env.NEW_TOKEN' |
		nomad var put -in json nomad/jobs/flotila - >/dev/null; then
		rm -f "$ETC/flotila-token.new"
		die "could not write the new token to nomad/jobs/flotila (the old one stays)"
	fi
	mv "$ETC/flotila-token.new" "$ETC/flotila-token"
	log "new root token stored; waiting for flotila to restart with it"
	if wait_for 300 "flotila to accept the new token" fapi_with "$ETC/flotila-token" /api/me; then
		log "flotila accepts the new token; the old one no longer works"
	else
		warn "flotila does not accept the new token yet: nomad job status flotila (the variable holds it; replicas restart to read it)"
	fi
	echo "Root token: sudo cat $ETC/flotila-token (update the CLI logins and CI secrets that used the old one)."
}

# set_admin_allow VALUE: the edge variable's ADMIN_ALLOW ("" removes it),
# other items kept, check-and-set (the control plane writes the variable
# too). The edge re-renders its routes within seconds.
set_admin_allow() {
	if cur=$(nomad var get -out json nomad/jobs/flotila-edge 2>/dev/null); then
		next=$(printf '%s' "$cur" | V=$1 jq 'if env.V == "" then del(.Items.ADMIN_ALLOW) else .Items.ADMIN_ALLOW = env.V end') ||
			die "could not read the edge variable"
		if [ "$(printf '%s' "$next" | jq '.Items | length')" = 0 ]; then
			nomad var purge -check-index "$(printf '%s' "$cur" | jq -r .ModifyIndex)" nomad/jobs/flotila-edge >/dev/null ||
				die "could not update the edge variable (changed meanwhile? run this again)"
		else
			printf '%s' "$next" | nomad var put -in json nomad/jobs/flotila-edge - >/dev/null ||
				die "could not update the edge variable (changed meanwhile? run this again)"
		fi
	elif [ -n "$1" ]; then
		nomad var put nomad/jobs/flotila-edge ADMIN_ALLOW="$1" >/dev/null || die "could not write the edge variable"
	fi
}

admin_allow_value() { # the flag's value as the edge reads it
	case $1 in
	off) printf '' ;;
	private) printf 'private_ranges' ;;
	*) printf '%s' "$1" | tr ',' ' ' ;;
	esac
}

if [ -n "$ROTATE_ONLY" ]; then
	rotate_token
	exit 0
fi

# --- a new cluster without flags: ask -------------------------------------------
# public_ip: the source address of the default route, when it is public.
public_ip() {
	a=$(ip -o -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
	[ -z "$a" ] || is_private "$a" || printf '%s' "$a"
}

# temp_name ADDRESS: <address>.sslip.io, a public DNS service that answers any
# name under it with that address: a cluster works before it has a domain.
temp_name() { printf '%s.sslip.io' "$(printf '%s' "$1" | tr . -)"; }

# ask VAR QUESTION REGEX EXAMPLE: one line from the terminal (fd 3) into VAR,
# asked again until it matches; Enter leaves VAR empty.
ask() {
	while :; do
		printf '%s ' "$2" >&4
		ans=''
		IFS= read -r ans <&3 || :
		ans=$(printf '%s' "$ans" | tr -d '[:space:][:cntrl:]')
		[ -n "$ans" ] || break
		! printf '%s\n' "$ans" | grep -Eqx "$3" || break
		printf '  not valid, e.g. %s (Enter skips)\n' "$4" >&4
	done
	eval "$1=\$ans"
}

# ask_secret VAR QUESTION: the same without showing what is typed.
ask_secret() {
	trap 'stty echo <&3 2>/dev/null; exit 130' INT TERM
	stty -echo <&3 2>/dev/null || :
	ask "$1" "$2" '.+' 'the key as your provider shows it'
	stty echo <&3 2>/dev/null || :
	trap - INT TERM
	echo >&4
}

# questions PUBLIC_IP: sets O_DOMAIN, O_EMAIL, O_APPS_DOMAIN and the backup
# settings. Every answer can be skipped and set later.
questions() {
	tmp=''
	[ -z "$1" ] || tmp=flotila.$(temp_name "$1")
	{
		echo
		echo "flotila: a new cluster on this server. Enter skips a question;"
		echo "everything can be changed later."
		echo
		echo "Domain of the admin UI, e.g. admin.example.com${1:+ (DNS: an A record to $1)}"
		if [ -n "$tmp" ]; then
			echo "  Without one: $tmp, to try flotila out"
		else
			echo "  Without one: no public name, the UI only through an SSH tunnel"
		fi
	} >&4
	ask O_DOMAIN "  Domain:" '([A-Za-z0-9-]+\.)+[A-Za-z]{2,63}' admin.example.com
	if [ -n "$O_DOMAIN" ]; then
		{
			echo
			echo "A domain for apps, e.g. apps.example.com: each app gets a name under it"
			echo "  (DNS: an A record *.apps.example.com${1:+ to $1})"
		} >&4
		ask O_APPS_DOMAIN "  Apps domain:" '(\*\.)?([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z]{2,63}' apps.example.com
		O_APPS_DOMAIN=$(printf '%s' "${O_APPS_DOMAIN#\*.}" | tr '[:upper:]' '[:lower:]')
	fi
	{
		echo
		echo "E-mail for notices about certificates (Let's Encrypt)"
	} >&4
	ask O_EMAIL "  E-mail:" '[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+' you@example.com
	[ -z "${RESTIC_REPOSITORY:-}" ] || return 0
	{
		echo
		echo "An S3 bucket for backups, best at another provider than this server"
	} >&4
	ask O_BREPO "  Bucket (https://HOST/BUCKET):" '(s3:)?https?://[A-Za-z0-9.:-]+/[A-Za-z0-9][A-Za-z0-9._/-]*' https://s3.eu-central-1.amazonaws.com/my-bucket
	[ -n "$O_BREPO" ] || return 0
	O_BREPO=s3:${O_BREPO#s3:}
	ask O_BKEY "  Access key ID:" '[A-Za-z0-9+/=._-]{1,256}' AKIA...
	AWS_SECRET_ACCESS_KEY=''
	[ -z "$O_BKEY" ] || ask_secret AWS_SECRET_ACCESS_KEY "  Secret key (not shown):"
	if [ -z "$AWS_SECRET_ACCESS_KEY" ]; then
		echo "  No key: backups stay off, set them on the System page." >&4
		O_BREPO='' O_BKEY=''
	fi
}

if [ "$NARGS" = 0 ] && [ -n "$FRESH" ] && [ -t 1 ] && (: <>/dev/tty) 2>/dev/null; then
	exec 3</dev/tty 4>/dev/tty
	questions "$(public_ip)"
	exec 3<&- 4>&-
	echo
fi
# --domain off: no public name.
NO_DOMAIN=''
[ "$O_DOMAIN" != off ] || NO_DOMAIN=1 O_DOMAIN='' DOMAIN=''

# --- mode --------------------------------------------------------------------
if [ -n "$O_JOIN" ]; then
	[ "$MODE" != init ] || die "this node is the first node of its cluster, it cannot --join another"
	MODE="join"
	JOIN=$O_JOIN
	if [ -n "$O_JTOKEN" ]; then
		[ -n "$O_PIN" ] || die "--join-token needs --pin (printed by the first node)"
		[ -z "$O_KEYS" ] || die "--join-token replaces --keys"
		TLS=1
	elif [ -z "$NOMAD_KEY" ]; then
		[ -n "$O_KEYS" ] || die "--join needs --join-token and --pin (printed by the first node)"
		[ -n "$O_INTRO" ] || die "--join needs --intro-token (printed by the first node)"
	fi
elif [ -z "$MODE" ]; then
	MODE=init
fi
[ "$MODE" = join ] || [ -z "$O_ROLE$O_POOL" ] || die "--server/--client/--node-pool go with --join"
if [ -n "$O_SINGLE" ]; then
	[ "$MODE" = init ] || die "--single-node is for the first (and only) node, not with --join"
	[ -z "$O_PRIV" ] || die "--single-node and --private-ip exclude each other"
	[ -n "$FRESH" ] || [ "$SINGLE" = 1 ] ||
		die "--single-node: this node already runs a cluster on $PRIV (Nomad and Consul cannot move to a dummy address)"
fi
[ -z "$O_POOL" ] || [ "$O_ROLE" = client ] || [ "$ROLE" = client ] || die "--node-pool needs --client"
[ -z "$O_POOL" ] || NODE_POOL=$O_POOL
[ "$MODE" = join ] || [ -z "$O_JTOKEN$O_PIN" ] || die "--join-token and --pin go with --join"
[ "$MODE" = init ] || [ -z "$O_RESTORE" ] || die "--restore runs on the first node of a new cluster"
[ -n "$O_RESTORE" ] || [ -z "$O_SNAPKEY" ] || die "--snapshot-key goes with --restore"
[ -z "$O_SNAPKEY" ] || [ -r "$O_SNAPKEY" ] || die "--snapshot-key: cannot read $O_SNAPKEY"
[ "$MODE" = init ] || [ -z "$O_SNAPRCPT" ] || die "--snapshot-recipient goes on the first node"
[ "$MODE" = init ] || [ -z "$O_REG" ] || die "--registry and --no-registry go on the first node"
[ "$MODE" = init ] || [ -z "$O_BREPO$O_BPWFILE$O_BKEY$O_BSECRETFILE$O_BREGION" ] || die "--backup-* flags go on the first node"
[ "$MODE" = init ] || [ -z "$O_ADMIN_ALLOW" ] || die "--admin-allow goes on the first node"
[ "$MODE" = init ] || [ -z "$O_APPS_DOMAIN" ] || die "--apps-domain goes on the first node"
[ -n "$O_DOMAIN$DOMAIN" ] || [ -z "$O_ADMIN_ALLOW" ] || [ "$O_ADMIN_ALLOW" = off ] ||
	warn "--admin-allow without --domain: the admin UI is not on the edge anyway (SSH tunnel only)"
# The backup flags fill the environment the rest reads (RESTIC_*, AWS_*).
firstline() { [ -r "$2" ] || die "$1: cannot read $2"; head -n 1 "$2" | tr -d '\r\n'; }
[ -z "$O_BREPO" ] || RESTIC_REPOSITORY=$O_BREPO
[ -z "$O_BPWFILE" ] || RESTIC_PASSWORD=$(firstline --backup-password-file "$O_BPWFILE")
[ -z "$O_BKEY" ] || AWS_ACCESS_KEY_ID=$O_BKEY
[ -z "$O_BSECRETFILE" ] || AWS_SECRET_ACCESS_KEY=$(firstline --backup-secret-key-file "$O_BSECRETFILE")
[ -z "$O_BREGION" ] || AWS_DEFAULT_REGION=$O_BREGION
[ -z "$O_BPWFILE" ] || [ "${#RESTIC_PASSWORD}" -ge 8 ] || die "--backup-password-file: at least 8 characters on its first line"
[ -z "$O_BSECRETFILE" ] || [ -n "$AWS_SECRET_ACCESS_KEY" ] || die "--backup-secret-key-file: the file is empty"
[ -z "$O_BKEY" ] || [ -n "${AWS_SECRET_ACCESS_KEY:-}" ] || die "--backup-access-key needs --backup-secret-key-file"
# Given on this run (flags or environment): written to the cluster below.
BACKUP_GIVEN=''
[ -z "${RESTIC_REPOSITORY:-}" ] || BACKUP_GIVEN=1
[ -z "$O_RESTORE" ] || [ "$O_RESTORE" = latest ] || [ -s "$O_RESTORE" ] || die "--restore: no such file: $O_RESTORE"
# A new cluster gets TLS; one bootstrapped by an older bootstrap.sh keeps
# running without it (turning it on needs every node at once).
if [ "$MODE" = init ] && [ -n "$FRESH" ]; then TLS=1 CACL=1; fi
if [ -n "$O_KEYS" ]; then
	NOMAD_KEY=${O_KEYS%%:*}
	CONSUL_KEY=${O_KEYS#*:}
fi
case $O_NOEDGE in 1) EDGE=false ;; 0) EDGE=true ;; *) [ -n "$EDGE" ] || EDGE=true ;; esac
[ -z "$O_BINDS" ] || HOST_BINDS=$O_BINDS
[ -n "$HOST_BINDS" ] || HOST_BINDS=false
[ -z "$O_DOMAIN" ] || DOMAIN=$O_DOMAIN
[ -z "$O_EMAIL" ] || EMAIL=$O_EMAIL
[ -z "$O_CPU" ] || CPU=$O_CPU
[ -z "$O_FIREWALL" ] || FIREWALL=$O_FIREWALL
[ -n "$FIREWALL" ] || FIREWALL=true
[ -z "$O_TRUSTED" ] || TRUSTED=$(printf '%s' "$O_TRUSTED" | tr ',' ' ')
[ -z "$O_STAGING" ] || ACME_STAGING=$O_STAGING
if [ "$MODE" = join ] && { [ -n "$O_DOMAIN" ] || [ -n "$O_EMAIL" ] || [ -n "$O_VERSION" ] || [ -n "$O_STAGING" ]; }; then
	die "--domain, --email, --acme-* and --version are for the first node"
fi

# --- OS ----------------------------------------------------------------------
[ -r /etc/os-release ] || die "no /etc/os-release"
# A subshell: os-release sets VERSION, which is ours.
# shellcheck disable=SC1091
DIST=$(. /etc/os-release && echo "$ID")
# shellcheck disable=SC1091
CODENAME=$(. /etc/os-release && echo "${VERSION_CODENAME:-}")
case "$DIST:$CODENAME" in
debian:bookworm | debian:trixie | ubuntu:jammy | ubuntu:noble | ubuntu:resolute) ;;
debian:* | ubuntu:*) warn "untested release $DIST ${CODENAME:-?}, continuing" ;;
*) die "unsupported OS: $DIST (Debian 12/13 or Ubuntu 22.04/24.04/26.04)" ;;
esac
ARCH=$(dpkg --print-architecture)
case $ARCH in amd64 | arm64) ;; *) die "unsupported architecture: $ARCH" ;; esac

detect_ip
# Edge DNS lists edge nodes by this address: --public-ip, else the source
# address of the default route when it is public (NAT: pass --public-ip).
[ -z "$O_PUBLIC_IP" ] || PUBLIC_IP=$O_PUBLIC_IP
[ -n "$PUBLIC_IP" ] || PUBLIC_IP=$(public_ip)
# A new cluster without a domain: a temporary name of its public address.
if [ "$MODE" = init ] && [ -n "$FRESH" ] && [ -z "$DOMAIN$NO_DOMAIN$O_RESTORE" ] && [ "$EDGE" = true ] && [ -n "$PUBLIC_IP" ]; then
	DOMAIN=flotila.$(temp_name "$PUBLIC_IP")
	[ -n "$O_APPS_DOMAIN" ] || O_APPS_DOMAIN=apps.$(temp_name "$PUBLIC_IP")
	log "no --domain: the temporary name $DOMAIN (--domain off: no public name)"
fi
if [ "$SINGLE" = 1 ]; then
	log "single node: Nomad and Consul on $PRIV ($IFACE, reachable from this host only)${PUBLIC_IP:+, public address $PUBLIC_IP}"
else
	log "private address $PRIV ($IFACE), mode $MODE"
fi

# --- packages ----------------------------------------------------------------
export DEBIAN_FRONTEND=noninteractive
apt_updated=
apt_install() {
	[ -n "$apt_updated" ] || { apt-get update -qq; apt_updated=1; }
	apt-get install -y -qq --no-install-recommends "$@" >/dev/null
}
missing=
for p in ca-certificates curl jq iproute2 openssl iptables; do dpkg -s "$p" >/dev/null 2>&1 || missing="$missing $p"; done
# shellcheck disable=SC2086
[ -z "$missing" ] || { log "installing$missing"; apt_install $missing; }

# --- preflight ---------------------------------------------------------------
# Before Docker, Nomad and Consul are installed (a fresh node, or --preflight):
# what would make the install fail or the platform not fit. A failed check
# stops here with its fix (--skip-preflight: a warning); warnings only print.
#
# Memory and CPU the platform jobs reserve (resources blocks in deploy/jobs):
# control plane 2 x 128 MB / 200 MHz (flotila.nomad.hcl), edge 384 + 32 MB /
# 350 MHz on edge nodes (edge.nomad.hcl, caddy + probe), autoscaler with
# Prometheus 384 + 64 MB / 300 MHz, central logs 512 MB / 300 MHz plus the
# collector 128 MB / 100 MHz on every node, the hourly Raft snapshot
# 320 MB / 300 MHz while it runs (with backups), tracing 512 + 128 MB,
# profiling 768 MB (opt-in), the build registry 384 MB / 300 MHz (zot,
# registry.nomad.hcl; --no-registry leaves it out). Disk: the logs store's
# sticky ephemeral disk (LOGS_MAX_DISK_MB + 500), the metrics history
# (1500), the build registry's images (2000), plus about 3 GB of packages
# and images.
logs_on() { [ "${P_LOGS:-true}" != false ]; }
registry_on() { [ "${P_REGISTRY:-true}" != false ]; }
autoscaling_on() { [ "${P_AUTOSCALING:-true}" != false ]; }
backups_on() { [ -n "${RESTIC_REPOSITORY:-}" ] || [ -f "$ETC/backup.env" ]; }
platform_mem() { # MB the platform jobs reserve on this node
	m=0
	if [ "$MODE" = init ]; then
		m=256
		! logs_on || m=$((m + 512))
		! autoscaling_on || m=$((m + 448))
		! backups_on || m=$((m + 320))
		! registry_on || m=$((m + 384))
		[ "${TRACING:-}" != true ] || m=$((m + 640))
		[ "${PROFILING:-}" != true ] || m=$((m + 768))
	fi
	[ "$EDGE" != true ] || m=$((m + 416))
	! logs_on || m=$((m + 128))
	echo "$m"
}
platform_cpu() { # MHz
	c=0
	if [ "$MODE" = init ]; then
		c=400
		! logs_on || c=$((c + 300))
		! autoscaling_on || c=$((c + 300))
		! backups_on || c=$((c + 500))
		! registry_on || c=$((c + 300))
	fi
	[ "$EDGE" != true ] || c=$((c + 350))
	! logs_on || c=$((c + 100))
	echo "$c"
}
platform_disk() { # MB: sticky ephemeral disks + packages and images
	d=3072
	if [ "$MODE" = init ]; then
		! logs_on || d=$((d + ${P_LOGS_DISK:-8000} + 500))
		! autoscaling_on || d=$((d + 1500))
		! registry_on || d=$((d + 2000))
		[ "${TRACING:-}" != true ] || d=$((d + ${TRACES_MAX_DISK_MB:-4000} + 500))
		[ "${PROFILING:-}" != true ] || d=$((d + ${PROFILES_MAX_DISK_MB:-4000} + 500))
	fi
	echo "$d"
}
mem_total() { awk '/^MemTotal:/ { print int($2 / 1024) }' /proc/meminfo; }
cpu_total() { # MHz of all cores, as Nomad counts it; empty when unknown
	if [ -n "$CPU" ]; then echo "$CPU"; return; fi
	n=$(nproc 2>/dev/null || echo 1)
	f=$(cat /sys/devices/system/cpu/cpu0/cpufreq/cpuinfo_max_freq 2>/dev/null || true)
	case $f in '' | *[!0-9]*) f='' ;; *) f=$((f / 1000)) ;; esac
	[ -n "$f" ] || f=$(awk -F: '/^cpu MHz/ { print int($2); exit }' /proc/cpuinfo)
	case $f in '' | 0 | *[!0-9]*) ;; *) echo $((n * f)) ;; esac
}
# What the Nomad client keeps for the OS, Docker, Nomad and Consul (its
# reserved block): servers 640 MB, clients 384 MB, plus 1/32 of the memory
# (page tables, caches); CPU 500 / 250 MHz, at most a fifth of the host.
reserve_mem() { # role
	b=384
	[ "$1" != server ] || b=640
	echo $((b + $(mem_total) / 32))
}
reserve_cpu() { # role
	c=250
	[ "$1" != server ] || c=500
	t=$(cpu_total)
	[ -z "$t" ] || [ $((t / 5)) -ge "$c" ] || c=$((t / 5))
	echo "$c"
}

PF_FAIL=0
pf() { # ok|warn|fail MESSAGE [FIX]
	case $1 in
	ok) printf '  ok    %s\n' "$2" ;;
	warn) printf '  warn  %s\n' "$2" ;;
	fail) printf '  FAIL  %s\n' "$2"; PF_FAIL=$((PF_FAIL + 1)) ;;
	esac
	[ -z "${3:-}" ] || printf '        fix: %s\n' "$3"
}
# a host answers HTTPS (any status): curl's exit code
reach() { curl -s -o /dev/null --max-time 10 "https://$1/" >/dev/null 2>&1; }

preflight() {
	log "preflight: checking this server before installing"
	role=server
	[ "$MODE" = init ] || [ "$O_ROLE" != client ] || role=client
	# Network
	if [ "$SINGLE" = 1 ]; then
		pf ok "network: no private address, single node (Nomad and Consul on $SINGLE_IP, a dummy interface)"
	else
		pf ok "network: Nomad and Consul on $PRIV ($IFACE)"
	fi
	# Memory
	mt=$(mem_total) rm=$(reserve_mem $role) pm=$(platform_mem)
	free=$((mt - rm - pm))
	small="sudo env CENTRAL_LOGS=false APP_AUTOSCALING=false sh -s -- ... (the logs store and the autoscaler: 1088 MB less; --no-registry: 384 MB less, no git builds)"
	if [ $free -lt 256 ]; then
		if [ "$MODE" = init ] && { logs_on || autoscaling_on; }; then
			pf fail "memory: $mt MB; Nomad, Consul and Docker keep $rm MB, the platform jobs reserve $pm MB: nothing left for apps" \
				"a server with 4 GB of memory, or fewer platform jobs: $small"
		else
			pf fail "memory: $mt MB; Nomad, Consul and Docker keep $rm MB, the platform jobs reserve $pm MB: nothing left for apps" \
				"a server with more memory"
		fi
	elif [ $free -lt 1024 ]; then
		pf warn "memory: $mt MB leaves $free MB for apps and databases (Nomad, Consul and Docker $rm MB, platform jobs $pm MB)"
	else
		pf ok "memory: $mt MB ($free MB for apps and databases; Nomad, Consul and Docker $rm MB, platform jobs $pm MB)"
	fi
	# CPU
	ct=$(cpu_total) pc=$(platform_cpu)
	if [ -z "$ct" ]; then
		pf warn "CPU: speed unknown (Nomad may not detect it either)" \
			"--cpu-total-compute <MHz of all cores together>, e.g. $(($(nproc 2>/dev/null || echo 1) * 2000)) for $(nproc 2>/dev/null || echo 1) x 2 GHz"
	elif [ $((ct - $(reserve_cpu $role) - pc)) -lt 500 ]; then
		pf warn "CPU: $ct MHz leaves $((ct - $(reserve_cpu $role) - pc)) MHz for apps (platform jobs $pc MHz)" "a server with 2 or more cores"
	else
		pf ok "CPU: $ct MHz ($((ct - $(reserve_cpu $role) - pc)) MHz for apps)"
	fi
	# Disk: Nomad's data (ephemeral disks, volumes) and Docker's images
	need=$(platform_disk)
	avail=$(df -Pm /opt 2>/dev/null | awk 'NR == 2 { print $4 }')
	if [ -z "$avail" ]; then
		pf warn "disk: cannot read the free space of /opt"
	elif [ "$avail" -lt "$need" ]; then
		fix="a larger disk"
		[ "$MODE" != init ] || ! logs_on || fix="a larger disk, or a smaller logs store: sudo env LOGS_MAX_DISK_MB=2000 sh -s -- ..."
		pf fail "disk: $avail MB free, the platform needs $need MB (packages, images, the logs store and metrics history)" "$fix"
	elif [ "$avail" -lt $((need + 10240)) ]; then
		pf warn "disk: $avail MB free leaves $((avail - need)) MB for app images, volumes and databases"
	else
		pf ok "disk: $avail MB free ($((avail - need)) MB for apps and databases)"
	fi
	# Ports 80 and 443 (the edge), on a node that does not run it yet
	if [ "$EDGE" = true ] && [ -n "$FRESH" ]; then
		busy=$(ss -Hltnp 2>/dev/null | awk '$4 ~ /:(80|443)$/ { p = $6; sub(/^users:\(\("/, "", p); sub(/".*/, "", p); print $4 " (" (p == "" ? "?" : p) ")" }' | sort -u | tr '\n' ' ')
		if [ -n "$busy" ]; then
			pf fail "ports 80/443 are in use: ${busy% }" \
				"stop that server (e.g. systemctl disable --now nginx apache2 caddy), or --no-edge on this node"
		else
			pf ok "ports 80 and 443 are free"
		fi
	fi
	# DNS of the admin domain: the certificate needs it to point here
	if [ -n "$DOMAIN" ] && [ "$EDGE" = true ]; then
		ips=$(getent ahostsv4 "$DOMAIN" 2>/dev/null | awk '{ print $1 }' | sort -u | tr '\n' ' ')
		ips=${ips% }
		if [ -z "$ips" ]; then
			pf warn "DNS: $DOMAIN does not resolve yet" \
				"an A record $DOMAIN -> ${PUBLIC_IP:-the public IPv4 of this server}; the certificate is issued once it resolves"
		elif [ -n "$PUBLIC_IP" ] && ! printf ' %s ' "$ips" | grep -q " $PUBLIC_IP "; then
			pf warn "DNS: $DOMAIN resolves to $ips, not to this server ($PUBLIC_IP)" \
				"point the A record at $PUBLIC_IP (expected behind a CDN, a load balancer or NAT)"
		elif [ "$MODE" = init ] && [ -n "$FRESH" ] && [ -n "$PUBLIC_IP" ] && [ "$ips" != "$PUBLIC_IP" ]; then
			# Let's Encrypt asks any of them: five refusals and it issues
			# nothing for the name for up to an hour.
			pf warn "DNS: $DOMAIN also points at other servers: $ips" \
				"until those are nodes of this cluster, leave only $PUBLIC_IP: the certificate check may reach any of them, and Let's Encrypt stops trying after 5 failures an hour"
		else
			pf ok "DNS: $DOMAIN -> $ips"
		fi
	fi
	# Outbound HTTPS to what the install downloads from
	hosts=''
	command -v dockerd >/dev/null || hosts="$hosts download.docker.com"
	{ dpkg -s nomad >/dev/null 2>&1 && dpkg -s consul >/dev/null 2>&1; } || hosts="$hosts apt.releases.hashicorp.com"
	[ "$MODE" != init ] || [ -n "${O_SRC:-$SRC}" ] || hosts="$hosts github.com"
	case ${O_IMAGE:-${IMAGE:-ghcr.io/}}${O_EDGE_IMAGE:-${EDGE_IMAGE:-ghcr.io/}} in *ghcr.io/*) hosts="$hosts ghcr.io" ;; esac
	hosts="$hosts registry-1.docker.io"
	bad=''
	for h in $hosts; do
		reach "$h" || bad="$bad $h($?)"
	done
	if [ -z "$bad" ]; then
		pf ok "outbound HTTPS:$hosts"
	else
		case $bad in
		*'(60)'* | *'(35)'*) fix="TLS fails: check the clock (date -u) and any HTTPS proxy" ;;
		*'(6)'*) fix="names do not resolve: check /etc/resolv.conf" ;;
		*) fix="allow outbound HTTPS (port 443) from this server" ;;
		esac
		pf fail "outbound HTTPS fails to:$bad (curl exit codes)" "$fix"
	fi
	# Clock: TLS between the agents and Let's Encrypt need it right
	d=$(curl -sI --max-time 10 https://registry-1.docker.io/v2/ 2>/dev/null | tr -d '\r' | sed -n 's/^[Dd]ate: //p' | head -n 1)
	off=''
	[ -z "$d" ] || off=$(($(date -u +%s) - $(date -u -d "$d" +%s 2>/dev/null || date -u +%s)))
	[ -z "$off" ] || [ "$off" -ge 0 ] || off=$((-off))
	sync=$(timedatectl show -p NTPSynchronized --value 2>/dev/null || true)
	if [ -n "$off" ] && [ "$off" -gt 120 ]; then
		pf fail "clock: $off s off (TLS certificates would be refused)" "timedatectl set-ntp true (or install chrony), then check date -u"
	elif [ -n "$off" ] && [ "$off" -gt 10 ]; then
		pf warn "clock: $off s off" "timedatectl set-ntp true (or install chrony)"
	elif [ "$sync" != yes ]; then
		pf warn "clock: ${off:+${off} s off now, }not synchronized by NTP" "timedatectl set-ntp true (or apt install systemd-timesyncd)"
	else
		pf ok "clock: synchronized${off:+ (${off} s off)}"
	fi
	if [ "$PF_FAIL" -gt 0 ]; then
		if [ -n "$PREFLIGHT_ONLY" ] || [ -z "$O_SKIP_PRE" ]; then
			die "preflight: $PF_FAIL check(s) failed, nothing installed. Fix them and run this again (or --skip-preflight)."
		fi
		warn "continuing despite $PF_FAIL failed preflight check(s) (--skip-preflight)"
	fi
}
if [ -n "$FRESH" ] || [ -n "$PREFLIGHT_ONLY" ]; then
	preflight
	if [ -n "$PREFLIGHT_ONLY" ]; then
		echo "preflight passed: run the same command without --preflight to install."
		exit 0
	fi
fi
if [ "$SINGLE" = 1 ]; then
	single_net
	[ "$FIREWALL" = true ] || warn "single node without the firewall: hosts next to this one could route to $SINGLE_IP (Nomad, Consul, task ports); keep the firewall on (drop --no-firewall)"
elif [ -f /etc/systemd/system/flotila-net.service ]; then
	# Left single-node mode (--private-ip): the dummy goes at the next boot.
	systemctl disable -q flotila-net || true
	rm -f /etc/systemd/system/flotila-net.service
	systemctl daemon-reload
fi

repo() { # name key-url line
	install -d -m 0755 /etc/apt/keyrings
	[ -s "/etc/apt/keyrings/$1.asc" ] || curl -fsSL "$2" -o "/etc/apt/keyrings/$1.asc"
	echo "$3" >"/etc/apt/sources.list.d/$1.list.new"
	if ! cmp -s "/etc/apt/sources.list.d/$1.list.new" "/etc/apt/sources.list.d/$1.list"; then
		mv "/etc/apt/sources.list.d/$1.list.new" "/etc/apt/sources.list.d/$1.list"
		apt_updated=
	else
		rm "/etc/apt/sources.list.d/$1.list.new"
	fi
}
if ! command -v dockerd >/dev/null; then
	log "installing Docker"
	repo docker "https://download.docker.com/linux/$DIST/gpg" \
		"deb [arch=$ARCH signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/$DIST $CODENAME stable"
	apt_install docker-ce docker-ce-cli containerd.io
fi
if ! dpkg -s nomad >/dev/null 2>&1 || ! dpkg -s consul >/dev/null 2>&1; then
	log "installing Nomad and Consul"
	repo hashicorp https://apt.releases.hashicorp.com/gpg \
		"deb [arch=$ARCH signed-by=/etc/apt/keyrings/hashicorp.asc] https://apt.releases.hashicorp.com $CODENAME main"
	apt_install "nomad=$NOMAD_VERSION-1" "consul=$CONSUL_VERSION-1" ||
		die "cannot install Nomad $NOMAD_VERSION / Consul $CONSUL_VERSION from apt.releases.hashicorp.com"
	# Upgrade on purpose (one server at a time), not with the next apt upgrade.
	apt-mark hold nomad consul >/dev/null
fi
for p in nomad:$NOMAD_VERSION consul:$CONSUL_VERSION; do
	have=$(dpkg-query -W -f '${Version}' "${p%%:*}")
	[ "${have%-*}" = "${p#*:}" ] || warn "${p%%:*} $have is installed, this bootstrap.sh expects ${p#*:} (upgrades are manual)"
done
systemctl enable -q --now docker

# --- release ------------------------------------------------------------------
# First node: which flotila (images, job files) this cluster runs. Resolved
# before the agents are configured: older releases cannot run every feature.
if [ "$MODE" = init ]; then
	# Images and job files of the release. A new --version replaces both.
	if [ -n "$O_VERSION" ]; then
		VERSION=${O_VERSION#v} IMAGE='' EDGE_IMAGE='' SRC=''
		[ "$VERSION" != latest ] || VERSION=
	fi
	[ -z "$O_IMAGE" ] || IMAGE=$O_IMAGE
	[ -z "$O_EDGE_IMAGE" ] || EDGE_IMAGE=$O_EDGE_IMAGE
	[ -z "$O_SRC" ] || SRC=$O_SRC
	if [ -z "$VERSION" ] && { [ -z "$IMAGE" ] || [ -z "$SRC" ]; }; then
		tag=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" | jq -r .tag_name)
		case $tag in "" | null) die "cannot find the latest release of $REPO; pass --version" ;; esac
		VERSION=${tag#v}
	fi
	[ -n "$VERSION" ] || VERSION=custom
	[ -n "$IMAGE" ] || IMAGE=ghcr.io/$REPO:$VERSION
	if [ -z "$SRC" ]; then
		SRC=/opt/flotila/v$VERSION
		if [ ! -f "$SRC/deploy/install.sh" ]; then
			log "downloading flotila v$VERSION"
			rm -rf "$SRC.tmp"
			mkdir -p "$SRC.tmp"
			if ! curl -fsSL "https://github.com/$REPO/archive/refs/tags/v$VERSION.tar.gz" -o "$SRC.tgz" ||
				! tar xzf "$SRC.tgz" -C "$SRC.tmp" --strip-components=1; then
				rm -rf "$SRC.tmp" "$SRC.tgz"
				die "cannot download v$VERSION of $REPO"
			fi
			rm -f "$SRC.tgz"
			rm -rf "$SRC"
			mv "$SRC.tmp" "$SRC"
		fi
	fi
	[ -f "$SRC/deploy/install.sh" ] || die "$SRC/deploy/install.sh not found"
	# The edge image is versioned on its own (deploy/caddy/VERSION); releases
	# before that published it with the release's version.
	if [ -z "$EDGE_IMAGE" ]; then
		if [ -f "$SRC/deploy/caddy/VERSION" ]; then
			EDGE_IMAGE=ghcr.io/$REPO-caddy:$(cat "$SRC/deploy/caddy/VERSION")
		else
			EDGE_IMAGE=ghcr.io/$REPO-caddy:$VERSION
		fi
	fi
	# Consul ACLs need a release whose jobs carry consul blocks and whose
	# install.sh hands the edge its token (v0.2.0); with TLS, backups need
	# the snapshot job on the task socket (same release).
	if [ "$CACL" = 1 ] && ! grep -q EDGE_CONSUL_TOKEN "$SRC/deploy/install.sh"; then
		[ -n "$FRESH" ] ||
			die "flotila $VERSION cannot run with the Consul ACLs this cluster has: pick a newer --version"
		warn "flotila $VERSION predates Consul ACLs: this cluster runs without them (a newer --version has them)"
		CACL=''
	fi
fi

# --- secrets and role --------------------------------------------------------
# jcurl PATH [curl args]: a server's Nomad API, trusted by the pinned key
jcurl() {
	p=$1
	shift
	curl -sf --max-time 10 -k --pinnedpubkey "$O_PIN" "https://$JOIN:4646$p" "$@"
}
if [ "$MODE" = init ]; then
	ROLE=server
	[ -n "$NOMAD_KEY" ] || NOMAD_KEY=$(nomad operator gossip keyring generate)
	[ -n "$CONSUL_KEY" ] || CONSUL_KEY=$(consul keygen)
	# Consul ACL tokens are made up here and created in Consul once it runs
	# (initial_management bootstraps its ACL system).
	if [ "$CACL" = 1 ]; then
		install -d -m 0700 "$ETC"
		for t in consul-management consul-edge; do
			[ -s "$ETC/$t.token" ] || (umask 077; cat /proc/sys/kernel/random/uuid >"$ETC/$t.token")
		done
		[ -n "$CONSUL_AGENT_TOKEN" ] || CONSUL_AGENT_TOKEN=$(cat /proc/sys/kernel/random/uuid)
	fi
	if [ "$TLS" = 1 ] && [ ! -s "$TLSD/consul-server-key.pem" ]; then
		log "creating the cluster CAs and agent certificates (10 years)"
		umask 077
		rm -rf "$TLSD.tmp"
		mkdir -p "$TLSD.tmp"
		(
			cd "$TLSD.tmp"
			nomad tls ca create -days 3650 >/dev/null
			nomad tls cert create -server -region global -days 3650 -additional-dnsname=client.global.nomad >/dev/null
			nomad tls cert create -client -region global -days 3650 >/dev/null
			consul tls ca create -days 3650 >/dev/null
			consul tls cert create -server -dc dc1 -days 3650 >/dev/null
			mv nomad-agent-ca.pem nomad-ca.pem
			mv nomad-agent-ca-key.pem nomad-ca-key.pem
			mv global-server-nomad.pem nomad-server.pem
			mv global-server-nomad-key.pem nomad-server-key.pem
			mv global-client-nomad.pem nomad-client.pem
			mv global-client-nomad-key.pem nomad-client-key.pem
			mv consul-agent-ca.pem consul-ca.pem
			mv consul-agent-ca-key.pem consul-ca-key.pem
			mv dc1-server-consul-0.pem consul-server.pem
			mv dc1-server-consul-0-key.pem consul-server-key.pem
		) || die "could not create the TLS certificates"
		rm -rf "$TLSD"
		mv "$TLSD.tmp" "$TLSD"
		umask 022
	fi
elif [ -n "$O_JTOKEN" ]; then
	bundle=bootstrap/join files="nomad-ca nomad-server nomad-server-key nomad-client nomad-client-key consul-ca consul-server consul-server-key"
	if [ "$O_ROLE" = client ]; then
		bundle=bootstrap/join-client files="nomad-ca nomad-client nomad-client-key consul-ca"
	fi
	# --- join JWT (#572) ---
	# A join JWT from flotila (Add node, cluster autoscaling) logs in through
	# the auth method flotila-join as a 10-minute token that reads only the
	# client bundle.
	case $O_JTOKEN in *.*)
		[ "$O_ROLE" = client ] || die "a join JWT from flotila joins clients only: pass --client"
		log "logging in with the join JWT"
		O_JTOKEN=$(jq -n --arg t "$O_JTOKEN" '{AuthMethodName: "flotila-join", LoginToken: $t}' |
			jcurl /v1/acl/login -X PUT --data-binary @- | jq -r '.SecretID // empty') || O_JTOKEN=''
		check "the login's token" "$O_JTOKEN" '[0-9a-f-]{36}'
		[ -n "$O_JTOKEN" ] || die "the join JWT was refused by https://$JOIN:4646: expired (make a new join
command on the Cluster page), unreachable, or the cluster's first node has not run bootstrap.sh v0.28.0+"
		;;
	esac
	# --- end join JWT ---
	log "fetching the join bundle from $JOIN"
	b=$(jcurl "/v1/var/$bundle" -H "X-Nomad-Token: $O_JTOKEN") ||
		die "cannot read the join bundle from https://$JOIN:4646: unreachable (private network,
firewall?), wrong --pin, or an expired --join-token (make a new one: --join-command)"
	umask 077
	mkdir -p "$TLSD"
	for f in $files; do
		k=$(printf '%s' "$f" | tr - _)
		case $k in *_key) ;; *_ca) ;; *) k=${k}_cert ;; esac
		printf '%s' "$b" | jq -j --arg k "$k" '.Items[$k] // empty' >"$TLSD/$f.pem"
		[ -s "$TLSD/$f.pem" ] || die "the join bundle has no $k"
	done
	umask 022
	NOMAD_KEY=$(printf '%s' "$b" | jq -r .Items.nomad_key)
	CONSUL_KEY=$(printf '%s' "$b" | jq -r .Items.consul_key)
	[ -n "$O_INTRO" ] || O_INTRO=$(printf '%s' "$b" | jq -r '.Items.intro_token // empty')
	[ -n "$O_INTRO" ] || O_INTRO=$(jcurl /v1/var/bootstrap/join-intro -H "X-Nomad-Token: $O_JTOKEN" | jq -r '.Items.intro_token // empty') || O_INTRO=''
	[ -n "$O_INTRO" ] || die "no introduction token: pass --intro-token, or make a new join command (--join-command)"
	CONSUL_AGENT_TOKEN=$(printf '%s' "$b" | jq -r '.Items.consul_agent_token // empty')
	a=$(printf '%s' "$b" | jq -r '.Items.agent_token // empty')
	install -d -m 0700 "$ETC"
	[ -z "$a" ] || (umask 077; printf '%s\n' "$a" >"$ETC/nomad-agent.token")
	[ -z "$CONSUL_AGENT_TOKEN" ] || CACL=1
	r=$(printf '%s' "$b" | jq -r '.Items.registry // empty')
	check "the join bundle's registry" "$r" "$IPV4:[0-9]{1,5}"
	[ -z "$r" ] || REGISTRY_ADDR=$r
fi
if [ "$MODE" = join ] && [ -z "$ROLE" ]; then
	# First join: become a server while the cluster has fewer than 3.
	if [ "$TLS" = 1 ]; then
		peers=$(jcurl /v1/status/peers) || die "cannot reach Nomad at https://$JOIN:4646"
	else
		peers=$(curl -sf --max-time 10 "http://$JOIN:4646/v1/status/peers") ||
			die "cannot reach Nomad at $JOIN:4646 (private network, firewall?)"
	fi
	SERVERS=$(printf '%s' "$peers" | jq -r '.[] | sub(":[0-9]+$"; "")' | tr '\n' ' ')
	n=$(printf '%s' "$peers" | jq length)
	if [ -n "$O_ROLE" ]; then
		ROLE=$O_ROLE why="as asked with --$O_ROLE"
	elif [ "$n" -lt 3 ]; then
		ROLE=server why="three servers survive the failure of one"
	else
		ROLE=client why="the cluster has $n servers already"
	fi
	if [ "$ROLE" = server ]; then
		of=''
		[ "$n" -ge 3 ] || of=" of 3"
		log "joining as server $((n + 1))$of: it runs apps and keeps a copy of the cluster's state ($why)"
	else
		log "joining as a client: it only runs apps ($why)"
	fi
fi
[ -z "$SERVERS" ] || case " $SERVERS " in *" $JOIN "*) ;; *) SERVERS="$JOIN $SERVERS" ;; esac
[ "$MODE" = init ] || [ -n "$SERVERS" ] || SERVERS=$JOIN
# --- build registry -------------------------------------------------------------
# The first node runs the build registry (zot) on its private address, port
# 5000, plain HTTP: the network is the cluster's own (the firewall admits
# only it and local containers) and both logins are required. Docker on
# every node lists the address in insecure-registries; joining nodes get it
# with the join bundle. Never on a public address (--allow-public): set the
# registry up with a domain (TLS through the edge) on the Components page.
REGISTRY_PORT=5000
if [ "$MODE" = init ] && registry_on; then
	if is_private "$PRIV"; then
		REGISTRY_ADDR=$PRIV:$REGISTRY_PORT
	else
		warn "build registry: $PRIV is public, plain HTTP stays off it; set the registry up with a domain on the Components page"
		REGISTRY_ADDR=''
	fi
fi
# A node that joined before the cluster had a registry (an upgrade from an
# older release) learns it on a re-run from Consul: the job's service on
# the default port.
if [ "$MODE" = join ] && [ -z "$REGISTRY_ADDR" ] && [ -z "$FRESH" ] && [ -z "$O_REG_ADDR" ]; then
	# (not $r: is_private sets it)
	known=$(curl -sf --max-time 5 'http://127.0.0.1:8500/v1/catalog/service/flotila-registry' | jq -r '.[0] // empty | "\(.ServiceAddress):\(.ServicePort)"' 2>/dev/null) || known=''
	case $known in *:"$REGISTRY_PORT") ! is_private "${known%:*}" || REGISTRY_ADDR=$known ;; esac
fi
[ -z "$O_REG_ADDR" ] || REGISTRY_ADDR=$O_REG_ADDR
[ -z "$REGISTRY_ADDR" ] || is_private "${REGISTRY_ADDR%:*}" || die "--registry-address: $REGISTRY_ADDR is not a private address"
# insecure-registries is reloaded with SIGHUP: running containers stay.
# A reload drops Docker's built-in 127.0.0.0/8 entry once the list is set,
# so the list carries it explicitly (pulls from a registry on loopback).
docker_registry() {
	f=/etc/docker/daemon.json
	cur='{}'
	[ ! -s "$f" ] || cur=$(cat "$f")
	new=$(printf '%s' "$cur" | jq --arg add "$REGISTRY_ADDR" --arg old "$OLD_REGISTRY_ADDR" '
		."insecure-registries" = ([(."insecure-registries" // [])[] | select(. != $old and . != $add and . != "127.0.0.0/8")] + (if $add == "" then [] else [$add] end))
		| if ."insecure-registries" == [] then . else ."insecure-registries" += ["127.0.0.0/8"] end
		| if ."insecure-registries" == [] then del(."insecure-registries") else . end') ||
		die "$f is not valid JSON"
	[ "$(printf '%s' "$cur" | jq -cS .)" != "$(printf '%s' "$new" | jq -cS .)" ] || return 0
	install -d -m 0755 /etc/docker
	printf '%s\n' "$new" >"$f.tmp" && mv "$f.tmp" "$f"
	# Never a restart while Docker runs: it would stop every container.
	if systemctl is-active -q docker; then
		systemctl reload docker || warn "Docker did not reload $f: restart it when convenient (systemctl restart docker stops the containers)"
	else
		systemctl restart docker
	fi
	[ -z "$REGISTRY_ADDR" ] || log "Docker pulls build images from $REGISTRY_ADDR (private network, plain HTTP)"
}
docker_registry

# What the Nomad client keeps for the host, sized once (kept in node.env, so
# a re-run does not restart Nomad for a CPU clock that moved). Nodes from an
# older bootstrap.sh keep none (0): an upgrade must not shrink what a running
# cluster can place; set RESERVED_CPU/RESERVED_MEM in node.env to opt in.
if [ -z "$RESERVED_MEM" ] || [ -z "$RESERVED_CPU" ]; then
	if [ -n "$FRESH" ]; then
		RESERVED_MEM=$(reserve_mem "$ROLE") RESERVED_CPU=$(reserve_cpu "$ROLE")
	else
		RESERVED_MEM=0 RESERVED_CPU=0
	fi
fi
case $RESERVED_CPU$RESERVED_MEM in *[!0-9]*) die "invalid RESERVED_CPU/RESERVED_MEM in $STATE" ;; esac
save_state

# --- server certificate ---
# A server runs a client too: Nomad copies the data of an instance that moves
# (ephemeral_disk migrate) from the old node's client over HTTPS and wants
# the name client.global.nomad there. Certificates made before v0.95.0 do
# not have it, and the data was left behind. The first node signs the same
# key again (the --pin of join commands stays); the other servers take the
# new certificate from the first node's Nomad, checked against the CA.
cert_client_name() { openssl x509 -in "$1" -noout -checkhost client.global.nomad 2>/dev/null | grep -q 'does match'; }
server_cert() {
	c=$TLSD/nomad-server.pem
	[ -s "$c" ] && ! cert_client_name "$c" || return 0
	n=$(mktemp)
	if [ "$MODE" = init ]; then
		[ -s "$TLSD/nomad-ca-key.pem" ] || { rm -f "$n"; warn "no Nomad CA key in $TLSD: instances that move lose the data on their local disk"; return 0; }
		x=$(mktemp)
		cat >"$x" <<'EXT'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth,clientAuth
subjectKeyIdentifier=hash
authorityKeyIdentifier=keyid
subjectAltName=DNS:server.global.nomad,DNS:client.global.nomad,DNS:localhost,IP:127.0.0.1
EXT
		openssl req -new -key "$TLSD/nomad-server-key.pem" -subj /CN=server.global.nomad 2>/dev/null |
			openssl x509 -req -sha256 -days 3650 -CA "$TLSD/nomad-ca.pem" -CAkey "$TLSD/nomad-ca-key.pem" \
				-set_serial "0x$(openssl rand -hex 15)" -extfile "$x" >"$n" 2>/dev/null || :
		rm -f "$x"
	else
		timeout 10 openssl s_client -connect "$JOIN:4646" </dev/null 2>/dev/null | openssl x509 >"$n" 2>/dev/null || :
	fi
	if cert_client_name "$n" && openssl verify -CAfile "$TLSD/nomad-ca.pem" "$n" >/dev/null 2>&1 &&
		[ "$(pubkey_pin "$n")" = "$(pubkey_pin "$c")" ]; then
		chmod 0600 "$n"
		mv "$n" "$c"
		log "Nomad's server certificate also names client.global.nomad (moved instances keep their data)"
	else
		rm -f "$n"
		warn "Nomad's server certificate lacks client.global.nomad: instances that move lose the data on their local disk (run bootstrap.sh on the first node, then here)"
	fi
}
[ "$TLS" != 1 ] || [ "$ROLE" != server ] || server_cert
# --- end server certificate ---

# Agent certificates: servers (they run a client too) use the server ones.
tls_nomad_changed='' tls_consul_changed=''
if [ "$TLS" = 1 ]; then
	install -d -m 0755 /etc/nomad.d/tls /etc/consul.d/tls
	r=client
	[ "$ROLE" != server ] || r=server
	cp "$TLSD/nomad-ca.pem" /tmp/flotila-tls.$$
	install_file /tmp/flotila-tls.$$ /etc/nomad.d/tls/ca.pem 0644 && tls_nomad_changed=1
	cp "$TLSD/nomad-$r.pem" /tmp/flotila-tls.$$
	install_file /tmp/flotila-tls.$$ /etc/nomad.d/tls/agent.pem 0644 && tls_nomad_changed=1
	cp "$TLSD/nomad-$r-key.pem" /tmp/flotila-tls.$$
	install_file /tmp/flotila-tls.$$ /etc/nomad.d/tls/agent-key.pem 0600 && tls_nomad_changed=1
	cp "$TLSD/consul-ca.pem" /tmp/flotila-tls.$$
	install_file /tmp/flotila-tls.$$ /etc/consul.d/tls/ca.pem 0644 && tls_consul_changed=1
	if [ "$ROLE" = server ]; then
		cp "$TLSD/consul-server.pem" /tmp/flotila-tls.$$
		install_file /tmp/flotila-tls.$$ /etc/consul.d/tls/server.pem 0644 && tls_consul_changed=1
		cp "$TLSD/consul-server-key.pem" /tmp/flotila-tls.$$
		install_file /tmp/flotila-tls.$$ /etc/consul.d/tls/server-key.pem 0640 root:consul && tls_consul_changed=1
	fi
	# Shells on this node talk to the local Nomad over HTTPS.
	printf '%s\n' 'export NOMAD_ADDR=https://127.0.0.1:4646 NOMAD_CACERT=/etc/nomad.d/tls/ca.pem' >/tmp/flotila-tls.$$
	install_file /tmp/flotila-tls.$$ /etc/profile.d/flotila-nomad.sh 0644 || true
fi
nomad_env

# --- Consul ------------------------------------------------------------------
# shellcheck disable=SC2046
join_list=$(hcl_list $(for s in $SERVERS; do [ "$s" = "$PRIV" ] || echo "$s"; done))
# shellcheck disable=SC2086
consul_join=$(hcl_list "$PRIV" $SERVERS)
tmp=$(mktemp)
{
	cat <<EOF
# Written by flotila bootstrap.sh; re-run it to change. Secrets: root + consul only.
datacenter     = "dc1"
data_dir       = "/opt/consul"
bind_addr      = "$PRIV"
advertise_addr = "$PRIV"
# HTTP, DNS, gRPC on loopback only: Nomad and the edge use the local agent.
client_addr    = "127.0.0.1"
encrypt        = "$CONSUL_KEY"
# Itself included: the agent tells systemd it is ready after its first join.
retry_join     = [$consul_join]
EOF
	if [ "$ROLE" = server ]; then
		echo 'server         = true'
		echo 'ui_config { enabled = true }'
		# Only the first server bootstraps; the others join its Raft cluster
		# (one bootstrapping server: no split brain while growing to 3).
		[ "$MODE" != init ] || echo 'bootstrap_expect = 1'
	fi
	# ACLs: deny by default. Anonymous requests may read the catalog (Nomad
	# templates, DNS); KV (edge certificates), registrations and ACLs need
	# tokens. Consul's HTTP API is on loopback only.
	if [ "$CACL" = 1 ]; then
		cat <<EOF

acl {
  enabled                  = true
  default_policy           = "deny"
  enable_token_persistence = true
  tokens {
    agent = "$CONSUL_AGENT_TOKEN"
EOF
		[ "$MODE" != init ] || echo "    initial_management = \"$(cat "$ETC/consul-management.token")\""
		echo '  }'
		echo '}'
	fi
	# mTLS for RPC between agents (HTTP stays plain on loopback). Servers
	# have a certificate; client agents get theirs from the servers.
	if [ "$TLS" = 1 ] && [ "$ROLE" = server ]; then
		cat <<'EOF'

tls {
  defaults {
    ca_file         = "/etc/consul.d/tls/ca.pem"
    cert_file       = "/etc/consul.d/tls/server.pem"
    key_file        = "/etc/consul.d/tls/server-key.pem"
    verify_incoming = true
    verify_outgoing = true
  }
  internal_rpc {
    verify_server_hostname = true
  }
}
auto_encrypt {
  allow_tls = true
}
EOF
	elif [ "$TLS" = 1 ]; then
		cat <<'EOF'

tls {
  defaults {
    ca_file         = "/etc/consul.d/tls/ca.pem"
    verify_outgoing = true
  }
  internal_rpc {
    verify_server_hostname = true
  }
}
auto_encrypt {
  tls = true
}
EOF
	fi
} >"$tmp"
consul_changed=$tls_consul_changed
install_file "$tmp" /etc/consul.d/consul.hcl 0640 root:consul && consul_changed=1
rm -f /etc/consul.d/consul.hcl.dpkg-dist

# --- host volumes for flotila's own jobs ---------------------------------------
# Docker tasks cannot bind-mount host paths (unless --host-binds): what
# flotila's jobs need from the host comes through Nomad host volumes.
# flotila-alias: a dynamic host volume plugin whose volume is another
# volume's directory (parameter source: its volume ID, a directory the
# mkdir plugin made) or the volumes directory itself (source "all"), so
# volume backups, restores and volume usage in flotila-system reach the
# services' volumes. It creates and deletes nothing.
HV_PLUGINS=$NOMAD_DATA/host_volume_plugins
DOCKER_LINK_DIR=/run/flotila-docker
hostvol_changed=''
mkdir -p "$HV_PLUGINS"
tmp=$(mktemp)
cat >"$tmp" <<'PLUGIN'
#!/bin/sh
# flotila-alias (bootstrap.sh): a volume that is another volume's directory.
set -eu
case "${DHV_OPERATION:-}" in
fingerprint) echo '{"version":"1.0.0"}' ;;
create)
	src=$(printf '%s' "${DHV_PARAMETERS:-}" | sed -n 's/^{"source":"\([a-z0-9-]*\)"}$/\1/p')
	dir=${DHV_VOLUMES_DIR:?}
	case $src in
	all) ;;
	????????-????-????-????-????????????) dir=$dir/$src ;;
	*)
		echo "flotila-alias: parameter source must be a volume ID or all" >&2
		exit 1
		;;
	esac
	if [ ! -d "$dir" ] || [ -L "$dir" ]; then
		echo "flotila-alias: no volume directory $dir" >&2
		exit 1
	fi
	printf '{"path":"%s","bytes":0}\n' "$dir"
	;;
delete) ;;
*)
	echo "flotila-alias: unknown operation" >&2
	exit 1
	;;
esac
PLUGIN
install_file "$tmp" "$HV_PLUGINS/flotila-alias" 0755 root:root && hostvol_changed=1
# flotila-docker: the Docker socket, hard-linked into a directory of its
# own (a host volume is a directory), again whenever Docker's socket or
# daemon starts (a new socket is a new file). $$ is systemd's escaped $.
mkdir -p "$DOCKER_LINK_DIR"
chmod 0700 "$DOCKER_LINK_DIR"
tmp=$(mktemp)
cat >"$tmp" <<EOF
[Unit]
Description=flotila: the Docker socket for the host volume flotila-docker
After=docker.socket docker.service
PartOf=docker.socket docker.service
Before=nomad.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'mkdir -p -m 0700 $DOCKER_LINK_DIR; i=0; while [ ! -S /run/docker.sock ] && [ \$\$i -lt 30 ]; do sleep 1; i=\$\$((i+1)); done; ln -f /run/docker.sock $DOCKER_LINK_DIR/docker.sock'
ExecStop=/bin/rm -f $DOCKER_LINK_DIR/docker.sock

[Install]
WantedBy=docker.socket docker.service
EOF
if install_file "$tmp" /etc/systemd/system/flotila-docker-link.service 0644; then
	systemctl daemon-reload
	systemctl reenable -q flotila-docker-link.service
	hostvol_changed=1
fi
systemctl restart flotila-docker-link.service ||
	warn "flotila-docker-link.service failed: the log collector and CrowdSec agents cannot read Docker here (host volume flotila-docker)"

# flotila-storage: the socket of shared storage's daemon (the node agent
# installs it once shared storage is set up). Nomad starts only when the
# directory of a host volume is there, so it is made at every boot.
tmp=$(mktemp)
echo '# Written by flotila bootstrap.sh
d /run/flotila-storage 0700 root root
d /run/flotila-storage/csi 0700 root root' >"$tmp"
install_file "$tmp" /etc/tmpfiles.d/flotila-storage.conf 0644 && hostvol_changed=1
systemd-tmpfiles --create /etc/tmpfiles.d/flotila-storage.conf

# A connection to a machine that died without a word is given up after about
# 13 s, not 15 minutes: Nomad and Consul then use another server. Only the
# host's own connections, containers have their settings.
tmp=$(mktemp)
echo "# Written by flotila bootstrap.sh
net.ipv4.tcp_retries2 = 5" >"$tmp"
install_file "$tmp" /etc/sysctl.d/90-flotila.conf 0644 || true
sysctl -q -p /etc/sysctl.d/90-flotila.conf || warn "sysctl net.ipv4.tcp_retries2 could not be set"

# --- DNS for containers ---------------------------------------------------------
# A database with replicas has one address whichever server is the primary:
# a Consul DNS name. Containers cannot ask Consul (it listens on loopback),
# so systemd-resolved also listens on the Docker bridge, sends .consul to
# the node's Consul agent and everything else where the host's own queries
# go. Node meta flotila_dns tells flotila that containers here can use it.
# Left alone (such databases then keep the address that changes): a node
# without systemd-resolved, or whose DNS servers are set globally in it:
# those would be asked for .consul names too.
CONTAINER_DNS=''
RESOLVED_CONF=/etc/systemd/resolved.conf.d/flotila.conf
container_dns() {
	systemctl is-active -q systemd-resolved || { echo "systemd-resolved is not running"; return 1; }
	br=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null) || br=''
	case $br in *.*.*.*) ;; *) echo "the Docker bridge has no address"; return 1 ;; esac
	others=$(resolvectl dns 2>/dev/null | sed -n 's/^Global: *//p' | tr ' ' '\n' | grep -v -e '^127\.0\.0\.1:8600' -e '^$') || true
	[ -z "$others" ] || { echo "systemd-resolved has global DNS servers ($(printf %s "$others" | tr '\n' ' '))"; return 1; }
	before=''
	getent hosts flotila.dev >/dev/null 2>&1 && before=1
	tmp=$(mktemp)
	cat >"$tmp" <<EOF
# Written by flotila bootstrap.sh; re-run it to change.
[Resolve]
DNS=127.0.0.1:8600
Domains=~consul
DNSStubListenerExtra=$br
EOF
	mkdir -p "${RESOLVED_CONF%/*}"
	install_file "$tmp" "$RESOLVED_CONF" 0644 || return 0
	systemctl restart systemd-resolved
	i=0
	while [ $i -lt 10 ]; do
		if ss -lnuH "src $br" | grep -q ":53 " && { [ -z "$before" ] || getent hosts flotila.dev >/dev/null 2>&1; }; then return 0; fi
		i=$((i + 1))
		sleep 1
	done
	rm -f "$RESOLVED_CONF" # as it was
	systemctl restart systemd-resolved
	echo "systemd-resolved did not answer with it"
	return 1
}
if why=$(container_dns); then
	CONTAINER_DNS=1
else
	log "containers cannot resolve Consul names here: $why. Databases with replicas change their address with the primary."
	[ ! -f "$RESOLVED_CONF" ] || { rm -f "$RESOLVED_CONF"; systemctl try-restart systemd-resolved || true; }
fi

# --- Nomad -------------------------------------------------------------------
tmp=$(mktemp)
{
	cat <<EOF
# Written by flotila bootstrap.sh; re-run it to change.
datacenter = "dc1"
data_dir   = "$NOMAD_DATA"
bind_addr  = "$PRIV"

addresses {
  http = "127.0.0.1 $PRIV"
}

advertise {
  http = "$PRIV"
  rpc  = "$PRIV"
  serf = "$PRIV"
}

acl {
  enabled = true
}
EOF
	# mTLS for RPC and the HTTP API (HTTPS; API clients need no certificate:
	# ACL tokens authenticate them).
	[ "$TLS" != 1 ] || cat <<'EOF'

tls {
  http = true
  rpc  = true
  ca_file   = "/etc/nomad.d/tls/ca.pem"
  cert_file = "/etc/nomad.d/tls/agent.pem"
  key_file  = "/etc/nomad.d/tls/agent-key.pem"
  verify_server_hostname = true
  verify_https_client    = false
}
EOF
	if [ "$ROLE" = server ]; then
		# init: bootstrap_expect 1, a cluster of one. Joining servers expect 3:
		# they never bootstrap on their own, the leader adds them to Raft.
		expect=3
		[ "$MODE" != init ] || expect=1
		cat <<EOF

server {
  enabled          = true
  bootstrap_expect = $expect
  encrypt          = "$NOMAD_KEY"
  # Reschedule work of a dead leader's node after 30s, not 5m.
  failover_heartbeat_ttl = "30s"
  # A node may have been heartbeating through the server that died: time to
  # notice and reach another one (Nomad's 10s took healthy nodes for lost).
  heartbeat_grace = "30s"
  server_join {
    retry_join = [$join_list]
  }
  # Clients need an introduction token (bootstrap.sh --join-command).
  client_introduction {
    enforcement      = "strict"
    max_identity_ttl = "24h"
  }
}
EOF
	fi
	cat <<EOF

client {
  enabled = true
  # Task ports (apps, databases) are published on this interface only.
  network_interface = "$IFACE"
  # A service's shutdown timeout may be up to 30m (Nomad's default cap: 30s).
  max_kill_timeout = "30m"
  # Nomad's default (80%) removes finished allocations, logs included, as
  # soon as they end on a fuller disk: flotila reads one-shot jobs' output
  # (backup lists, dumps, table lists) from those logs. The disk health
  # check warns at 85%.
  gc_disk_usage_threshold  = 90
  gc_inode_usage_threshold = 90
  # flotila-alias (above)
  host_volume_plugin_dir = "$HV_PLUGINS"
EOF
	# shellcheck disable=SC2046
	[ "$ROLE" = server ] || cat <<EOF
  server_join {
    retry_join = [$(hcl_list $(for s in $SERVERS; do echo "$s:4647"; done))]
  }
EOF
	[ -z "$CPU" ] || echo "  cpu_total_compute = $CPU"
	[ "$RESERVED_CPU$RESERVED_MEM" = 00 ] || cat <<EOF
  # Kept for the OS, Docker, Nomad and Consul (bootstrap.sh sizes it from
  # the host's memory): jobs are placed in the rest, never overcommitting it.
  reserved {
    cpu    = $RESERVED_CPU
    memory = $RESERVED_MEM
  }
EOF
	[ -z "$NODE_POOL" ] || echo "  node_pool = \"$NODE_POOL\""
	echo '  meta {'
	# the host volume flotila-docker below (the log collector and CrowdSec
	# pick it over a bind mount of the socket where it is set)
	echo '    flotila_docker_volume = "true"'
	[ -z "$CONTAINER_DNS" ] || echo '    flotila_dns = "true"'
	if [ "$EDGE" = true ]; then
		echo '    flotila_edge = "true"'
		[ -z "$PUBLIC_IP" ] || echo "    flotila_public_ip = \"$PUBLIC_IP\""
	fi
	echo '  }'
	cat <<EOF
  # The Docker socket for flotila's log collector and CrowdSec agents,
  # read-only (a hard link kept by flotila-docker-link.service).
  host_volume "flotila-docker" {
    path      = "$DOCKER_LINK_DIR"
    read_only = true
  }
  # The socket of shared storage's daemon, for its CSI plugin.
  host_volume "flotila-storage" {
    path      = "/run/flotila-storage/csi"
    read_only = false
  }
}

plugin "docker" {
  config {
    # Bind mounts of host paths: off unless --host-binds (the old app
    # backup kind "volume"). Relative paths (the task's own directory)
    # always work; flotila's jobs reach service volumes through the
    # flotila-alias host volume plugin and the socket through the host
    # volume flotila-docker.
    volumes {
      enabled = $HOST_BINDS
    }
    # central logs: the collector tags each line with its job, group and task
    extra_labels = ["job_name", "task_group_name", "task_name", "namespace", "node_name"]
  }
}

# Per-allocation CPU/memory for flotila's metrics.
telemetry {
  publish_allocation_metrics = true
  # host disk use (disk_high alerts)
  publish_node_metrics       = true
  # /v1/metrics?format=prometheus, scraped for app autoscaling and alerts
  prometheus_metrics         = true
}
EOF
	# Consul ACLs: the agent's token registers Nomad's own services; job
	# services and tasks with a consul block (templates that look up
	# services) get tokens through workload identity (servers sign them,
	# Consul's auth method "nomad-workloads" checks them).
	if [ "$CACL" = 1 ]; then
		cat <<EOF

consul {
  token = "$CONSUL_AGENT_TOKEN"
EOF
		[ "$ROLE" != server ] || cat <<'EOF'
  task_identity {
    aud = ["consul.io"]
    ttl = "1h"
  }
  service_identity {
    aud = ["consul.io"]
    ttl = "1h"
  }
EOF
		echo '}'
	fi
} >"$tmp"
nomad_changed=$tls_nomad_changed
[ -z "$hostvol_changed" ] || nomad_changed=1
install_file "$tmp" /etc/nomad.d/nomad.hcl 0600 root:root && nomad_changed=1

mkdir -p /etc/systemd/system/nomad.service.d
tmp=$(mktemp)
net=''
[ "$SINGLE" != 1 ] || net=' flotila-net.service'
cat >"$tmp" <<EOF
[Unit]
Wants=consul.service docker.service flotila-docker-link.service$net
After=consul.service docker.service flotila-docker-link.service$net
EOF
install_file "$tmp" /etc/systemd/system/nomad.service.d/flotila.conf 0644 && { systemctl daemon-reload; nomad_changed=1; }
# Consul binds the dummy address too: after it exists.
if [ "$SINGLE" = 1 ]; then
	mkdir -p /etc/systemd/system/consul.service.d
	tmp=$(mktemp)
	printf '[Unit]\nWants=flotila-net.service\nAfter=flotila-net.service\n' >"$tmp"
	install_file "$tmp" /etc/systemd/system/consul.service.d/flotila.conf 0644 && systemctl daemon-reload
elif [ -f /etc/systemd/system/consul.service.d/flotila.conf ]; then
	rm -f /etc/systemd/system/consul.service.d/flotila.conf
	systemctl daemon-reload
fi

if [ -n "$O_INTRO" ]; then
	mkdir -p "$NOMAD_DATA/client"
	chmod 0700 "$NOMAD_DATA"
	(umask 077; printf '%s' "$O_INTRO" >"$NOMAD_DATA/client/intro_token.jwt")
	nomad_changed=1
fi

# --- firewall ------------------------------------------------------------------
# INPUT: loopback, established, ICMP, SSH, 80/443 on edge nodes, local
# containers, and the cluster: the private interface (or --trusted networks
# when the cluster address is public). DOCKER-USER: new connections to
# published container ports only from the same sources (Docker bypasses
# INPUT for them). IPv4 only: Nomad, Consul and task ports are IPv4.
FW=/usr/local/sbin/flotila-firewall
if [ "$FIREWALL" = true ]; then
	public=''
	is_private "$PRIV" || is_vpn "$IFACE" || public=1
	[ -z "$public" ] || [ -n "$TRUSTED" ] ||
		die "$PRIV is public: pass --trusted with the cluster's networks (e.g. 203.0.113.0/24),
or --no-firewall and firewall Nomad (4646-4648), Consul (8300-8302) yourself"
	ssh_ports=$({
		echo 22
		[ -z "${SSH_CONNECTION:-}" ] || echo "${SSH_CONNECTION##* }"
		ss -Hltnp 2>/dev/null | awk '/"sshd"/ { sub(/.*:/, "", $4); print $4 }'
	} | sort -un | tr '\n' ' ')
	open=${ssh_ports% }
	# Edge: HTTP(S) and the range of TCP and UDP services (a service's
	# tcp_port, udp_port).
	open_udp=''
	[ "$EDGE" != true ] || { open="$open 80 443 10000:10999"; open_udp=10000:10999; }
	tmp=$(mktemp)
	{
		echo "# Written by flotila bootstrap.sh; re-run it to change."
		echo "OPEN_TCP='$open'"
		echo "OPEN_UDP='$open_udp'"
		if [ -n "$public" ]; then echo "TRUSTED='$TRUSTED'" "IFACE=''"; else echo "TRUSTED=''" "IFACE='$IFACE'"; fi
	} >"$tmp"
	install_file "$tmp" $ETC/firewall.env 0644 || true
	tmp=$(mktemp)
	cat >"$tmp" <<'EOF'
#!/bin/sh
# flotila host firewall, written by bootstrap.sh (settings: /etc/flotila/firewall.env).
set -e
. /etc/flotila/firewall.env
ipt() { iptables -w "$@"; }
unhook() {
	while ipt -C INPUT -j FLOTILA-IN 2>/dev/null; do ipt -D INPUT -j FLOTILA-IN; done
	while ipt -C DOCKER-USER -j FLOTILA-FWD 2>/dev/null; do ipt -D DOCKER-USER -j FLOTILA-FWD; done
}
if [ "${1:-start}" = stop ]; then
	unhook
	for c in FLOTILA-IN FLOTILA-FWD; do ipt -F $c 2>/dev/null || true; ipt -X $c 2>/dev/null || true; done
	exit 0
fi
ipt -N DOCKER-USER 2>/dev/null || true
# New rules in fresh chains, then swap: never a moment without rules.
for c in FLOTILA-IN2 FLOTILA-FWD2; do ipt -N $c 2>/dev/null || ipt -F $c; done
ipt -A FLOTILA-IN2 -i lo -j ACCEPT
ipt -A FLOTILA-IN2 -m conntrack --ctstate ESTABLISHED,RELATED -j ACCEPT
ipt -A FLOTILA-IN2 -p icmp -j ACCEPT
for p in $OPEN_TCP; do ipt -A FLOTILA-IN2 -p tcp --dport "$p" -j ACCEPT; done
for p in ${OPEN_UDP:-}; do ipt -A FLOTILA-IN2 -p udp --dport "$p" -j ACCEPT; done
# Containers never reach the cloud metadata service (user data can hold a
# join token: cluster autoscaling).
ipt -A FLOTILA-FWD2 -d 169.254.169.254 -j DROP
ipt -A FLOTILA-FWD2 -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN
for i in docker0 br-+ nomad $IFACE; do
	ipt -A FLOTILA-IN2 -i "$i" -j ACCEPT
	ipt -A FLOTILA-FWD2 -i "$i" -j RETURN
done
for n in $TRUSTED; do
	ipt -A FLOTILA-IN2 -s "$n" -j ACCEPT
	ipt -A FLOTILA-FWD2 -s "$n" -j RETURN
done
ipt -A FLOTILA-IN2 -j DROP
ipt -A FLOTILA-FWD2 -m conntrack --ctstate NEW,INVALID -j DROP
ipt -I INPUT 1 -j FLOTILA-IN2
ipt -I DOCKER-USER 1 -j FLOTILA-FWD2
unhook
for c in FLOTILA-IN FLOTILA-FWD; do ipt -F $c 2>/dev/null || true; ipt -X $c 2>/dev/null || true; done
ipt -E FLOTILA-IN2 FLOTILA-IN
ipt -E FLOTILA-FWD2 FLOTILA-FWD
EOF
	install_file "$tmp" $FW 0755 || true
	tmp=$(mktemp)
	cat >"$tmp" <<EOF
[Unit]
Description=flotila host firewall
After=docker.service network-online.target
Wants=network-online.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=$FW start
ExecStop=$FW stop

[Install]
WantedBy=multi-user.target
EOF
	install_file "$tmp" /etc/systemd/system/flotila-firewall.service 0644 && systemctl daemon-reload
	systemctl enable -q flotila-firewall
	# Every run: cheap, and repairs rules removed by hand.
	$FW start || die "the firewall failed: $FW start"
	systemctl start flotila-firewall
	log "firewall: open tcp $open; cluster from ${IFACE:+$IFACE}${public:+$TRUSTED}"
elif [ -f /etc/systemd/system/flotila-firewall.service ]; then
	log "removing the firewall"
	systemctl disable -q --now flotila-firewall || true
	$FW stop || true
	rm -f /etc/systemd/system/flotila-firewall.service $FW $ETC/firewall.env
	systemctl daemon-reload
fi

# --- node agent ----------------------------------------------------------------
# flotila-agent carries out upgrades flotila asks for (Nomad/Consul packages,
# bootstrap.sh of a release), one node at a time: the control plane itself has
# no root on the machines. TLS clusters only (the token comes with the join
# bundle). Run by an operation (FLOTILA_AGENT_OP), this script leaves the agent
# running: it starts its new version itself when done.
install_agent() {
	[ -s "$ETC/nomad-agent.token" ] || return 0
	tmp=$(mktemp)
	cat >"$tmp" <<'AGENT'
#!/bin/sh
# flotila node agent, installed by bootstrap.sh (systemd: flotila-agent).
# Carries out what flotila asks in the Nomad variable
# flotila/cluster/ops/<node id>, once per operation, and reports in
# flotila/cluster/agents/<node id>. It also applies the network isolation
# rules of flotila/cluster/netiso/rules, runs the daemon of shared storage
# as flotila/cluster/storage/nodes/<node id> says (below) and, on the first
# node, switches Nomad's scheduler between binpack and spread (sched_step).
# Two operations:
#   hashicorp  install these Nomad/Consul package versions, restart them
#   flotila    run bootstrap.sh of a flotila release (--version on the
#              first node), from the release on GitHub
# Versions must be x.y.z. FLOTILA_AGENT_SCRIPT/FLOTILA_AGENT_ARGS in
# /etc/flotila/agent.env override the script and add options (tests).
set -u
AGENT_VERSION=6
# shellcheck disable=SC1091
. /etc/flotila/agent.env
LIB=/var/lib/flotila-agent
mkdir -p "$LIB"
OP='' KIND='' DOC='' REEXEC=''

api() { # PATH [curl args]: the local Nomad API with the agents' token
	p=$1
	shift
	[ -z "${NOMAD_CACERT:-}" ] || set -- --cacert "$NOMAD_CACERT" "$@"
	curl -sf --max-time 30 -H "X-Nomad-Token: $(cat /etc/flotila/nomad-agent.token)" "$@" "$NOMAD_ADDR$p"
}
apiraw() { # PATH [curl args]: the same, any status; prints the status code
	p=$1
	shift
	[ -z "${NOMAD_CACERT:-}" ] || set -- --cacert "$NOMAD_CACERT" "$@"
	curl -s --max-time 45 -w '%{http_code}' -H "X-Nomad-Token: $(cat /etc/flotila/nomad-agent.token)" "$@" "$NOMAD_ADDR$p"
}
pkgver() { dpkg-query -W -f '${Version}' "$1" 2>/dev/null | sed 's/-[0-9]*$//'; }
semver() { printf '%s' "$1" | grep -Eq '^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$'; }
field() { printf '%s' "$DOC" | jq -r --arg k "$1" '.Items[$k] // empty'; }
waitfor() { # SECONDS CMD...
	t=$1
	shift
	i=0
	until "$@" >/dev/null 2>&1; do
		i=$((i + 2))
		[ $i -le "$t" ] || return 1
		sleep 2
	done
}
consul_up() { curl -sf http://127.0.0.1:8500/v1/status/leader | grep -q ':'; }
nomad_up() { api /v1/status/leader | grep -q ':'; }

# moves_data: whether other nodes can copy an instance's local disk from here
# (they want the name client.global.nomad in this Nomad's certificate).
moves_data() {
	c=/etc/nomad.d/tls/agent.pem
	[ -e "$c" ] || { echo yes; return; }
	if openssl x509 -in "$c" -noout -checkhost client.global.nomad 2>/dev/null | grep -q 'does match'; then echo yes; else echo no; fi
}

# report STATE MESSAGE: kept until stored (Nomad may be restarting)
report() {
	printf '%s\n%s\n%s\n%s\n' "$OP" "$KIND" "$1" "$2" >"$LIB/state"
	echo "op ${OP:-none}: $1${2:+: $2}"
	i=0
	until jq -n --arg op "$OP" --arg kind "$KIND" --arg state "$1" --arg message "$2" \
		--arg nomad "$(pkgver nomad)" --arg consul "$(pkgver consul)" --arg agent "$AGENT_VERSION" \
		--arg moves_data "$(moves_data)" --arg mode "$MODE" --arg time "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '{Items: $ARGS.named}' |
		api "/v1/var/flotila/cluster/agents/$ID" -X PUT --data-binary @- >/dev/null; do
		i=$((i + 1))
		[ $i -lt 60 ] || return 1
		sleep 5
	done
}

op_hashicorp() {
	pk=''
	for p in consul nomad; do
		want=$(field "$p")
		[ -n "$want" ] || continue
		semver "$want" || { report failed "not a $p version: $want"; return; }
		if [ "$(pkgver "$p")" != "$want" ]; then
			pk="$pk $p=$want-1"
			: >"$LIB/restart-$p"
		fi
	done
	if [ -n "$pk" ]; then
		report running "installing$pk"
		# shellcheck disable=SC2086
		if ! out=$(apt-get update -o Dir::Etc::sourcelist=sources.list.d/hashicorp.list \
			-o Dir::Etc::sourceparts=- -o APT::Get::List-Cleanup=0 2>&1 &&
			DEBIAN_FRONTEND=noninteractive apt-get install -y -q --allow-change-held-packages \
				-o Dpkg::Options::=--force-confold $pk 2>&1); then
			report failed "apt-get install$pk: $(printf '%s' "$out" | tail -n 3 | tr '\n' ' ')"
			return
		fi
		apt-mark hold nomad consul >/dev/null
	fi
	if [ -f "$LIB/restart-consul" ]; then
		report running "restarting Consul $(pkgver consul)"
		systemctl restart consul
		waitfor 120 consul_up || { report failed "Consul has no leader after the restart: journalctl -u consul"; return; }
		rm -f "$LIB/restart-consul"
	fi
	if [ -f "$LIB/restart-nomad" ]; then
		report running "restarting Nomad $(pkgver nomad)"
		systemctl restart nomad
		waitfor 120 nomad_up || { report failed "Nomad does not reach a leader after the restart: journalctl -u nomad"; return; }
		rm -f "$LIB/restart-nomad"
	fi
	report 'done' ''
}

op_flotila() {
	v=$(field version)
	semver "$v" || { report failed "not a flotila version: $v"; return; }
	url=${FLOTILA_AGENT_SCRIPT:-}
	if [ -z "$url" ]; then
		if [ "$FLOTILA_REPO" = pipozzz/flotila ]; then
			url=https://flotila.dev/v$v/bootstrap.sh
		else
			url=https://raw.githubusercontent.com/$FLOTILA_REPO/v$v/deploy/bootstrap.sh
		fi
	fi
	report running "downloading bootstrap.sh v$v"
	curl -fsSL "$url" -o "$LIB/bootstrap.sh" || { report failed "cannot download $url"; return; }
	set --
	[ "$MODE" != init ] || set -- --version "$v"
	# shellcheck disable=SC2086
	set -- "$@" ${FLOTILA_AGENT_ARGS:-}
	report running "running bootstrap.sh v$v"
	if FLOTILA_AGENT_OP=1 sh "$LIB/bootstrap.sh" "$@" >"$LIB/bootstrap.log" 2>&1; then
		report 'done' ''
	else
		report failed "bootstrap.sh v$v: $(grep -v '^$' "$LIB/bootstrap.log" | tail -n 3 | tr '\n' ' ')"
	fi
	REEXEC=1 # bootstrap.sh may have installed a new agent
}

# sched_step: the scheduler algorithm asked for in flotila/cluster/scheduler,
# once per request, with the first node's management token: the control
# plane has no right to change the configuration, and nothing but these two
# values is taken from it.
MGMT=/etc/flotila/nomad-management.token
mapi() { # PATH [curl args]: with the management token, not on the command line
	p=$1
	shift
	[ -z "${NOMAD_CACERT:-}" ] || set -- --cacert "$NOMAD_CACERT" "$@"
	printf 'X-Nomad-Token: %s\n' "$(cat "$MGMT")" | curl -sf --max-time 30 -H @- "$@" "$NOMAD_ADDR$p"
}
sched_step() {
	[ "$MODE" = init ] && [ -s "$MGMT" ] || return 0
	v=$(api /v1/var/flotila/cluster/scheduler 2>/dev/null) || return 0
	id=$(printf '%s' "$v" | jq -r '.Items.id // empty')
	alg=$(printf '%s' "$v" | jq -r '.Items.algorithm // empty')
	[ -n "$id" ] && [ "$id" != "$(cat "$LIB/sched" 2>/dev/null)" ] || return 0
	case $alg in binpack | spread) ;; *) return 0 ;; esac
	cur=$(mapi /v1/operator/scheduler/configuration) || return 0
	cas=$(printf '%s' "$cur" | jq -r '.SchedulerConfig.ModifyIndex')
	new=$(printf '%s' "$cur" | jq -c --arg a "$alg" '.SchedulerConfig | .SchedulerAlgorithm = $a')
	if mapi "/v1/operator/scheduler/configuration?cas=$cas" -X PUT --data "$new" | jq -e .Updated >/dev/null; then
		printf '%s\n' "$id" >"$LIB/sched"
		echo "scheduler: $alg"
	fi
}

# --- network isolation between projects (flotila/cluster/netiso) ---
# flotila computes one document for the cluster (internal/netiso); the
# agent classifies its own containers, expands the document's @{group}
# placeholders to their bridge addresses and loads the rules with one
# iptables-restore. Only lines in this grammar are applied (the same
# expressions as internal/netiso: a test keeps them equal).
NETISO_RULE_RE='^-A FLOTILA-ISO(-[0-9A-F]{8})? (-m conntrack --ctstate RELATED,ESTABLISHED |-s @\{[a-z0-9:-]+\} |-d @\{[a-z0-9:-]+\} |-d [0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}/32 -p (tcp|udp) -m (tcp|udp) --dport [0-9]{1,5} )?-j (RETURN|DROP|FLOTILA-ISO-[0-9A-F]{8})$'
NETISO_GROUP_RE='(platform|legacy|p:[a-z][a-z0-9-]{0,62})'
NETISO_LINE_RE='^(flotila-netiso 1|mode (audit|enforce)|project [a-z][a-z0-9]*(-[a-z0-9]+)*|job [A-Za-z0-9_.~:-]{1,128}/[A-Za-z0-9_.~:@-]{1,256} GROUP|alloc [0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12} GROUP|chain FLOTILA-ISO-[0-9A-F]{8} GROUP)$'
NI_INDEX=0 NI_MODE=off NI_HASH='' NI_KEY='' NI_IDS='' NI_REPORTED=0 NI_STATE=''
# Files of this process alone: a curl left over from the agent before a
# restart may still write its answer.
rm -f "$LIB"/netiso.var* "$LIB"/netiso.hdr*
NI_VAR=$LIB/netiso.var.$$ NI_HDR=$LIB/netiso.hdr.$$

# netiso_valid DOC: every line in the grammar
netiso_valid() {
	[ "$(head -n 1 "$1")" = 'flotila-netiso 1' ] || return 1
	! grep -Evx -e "$(printf '%s' "$NETISO_LINE_RE" | sed "s/GROUP/$NETISO_GROUP_RE/g")" -e "^rule ${NETISO_RULE_RE#^}" "$1" | grep -q .
}

# netiso_render DOC CONTAINERS STATS: the iptables-restore input. A
# container line is "alloc id|namespace|job name|addresses"; STATS gets
# "containers N unknown M".
netiso_render() {
	awk -v stats="$3" '
	NR == FNR {
		if ($1 == "project") proj[$2] = 1
		else if ($1 == "job") job[$2] = $3
		else if ($1 == "alloc") alloc[$2] = $3
		else if ($1 == "chain") ch[++nch] = $2
		else if ($1 == "rule") rl[++nr] = substr($0, 6)
		next
	}
	{
		split($0, f, "|")
		a = f[1]; ns = f[2]; j = f[3]; ips = f[4]
		if (ips !~ /[0-9]/) next
		sub(/\/.*/, "", j)
		nc++
		g = ""
		i = index(j, "--")
		if (a in alloc) g = alloc[a]
		else if ((ns "/" j) in job) g = job[ns "/" j]
		else if (ns == "flotila-system" && j != "" && j !~ /^flotila-build-/) g = "platform"
		else if (ns == "default" && i > 1 && (substr(j, 1, i - 1) in proj)) g = "p:" substr(j, 1, i - 1)
		else if (ns == "default" && (j == "flotila" || j ~ /^flotila-/)) g = "platform"
		if (g == "") { unk++; next }
		m = split(ips, ip, " ")
		for (k = 1; k <= m; k++) if (ip[k] ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/) mem[g] = mem[g] " " ip[k]
	}
	END {
		print "*filter"
		print ":FLOTILA-ISO - [0:0]"
		for (i = 1; i <= nch; i++) print ":" ch[i] " - [0:0]"
		for (i = 1; i <= nr; i++) {
			r = rl[i]
			p = index(r, "@{")
			if (!p) { print r; continue }
			rest = substr(r, p + 2)
			q = index(rest, "}")
			m = split(mem[substr(rest, 1, q - 1)], ip, " ")
			for (k = 1; k <= m; k++) print substr(r, 1, p - 1) ip[k] "/32" substr(rest, q + 1)
		}
		print "COMMIT"
		printf "containers %d unknown %d\n", nc, unk > stats
	}' "$1" "$2"
}

ipt() { iptables -w "$@"; }
netiso_chains() { iptables -w -S 2>/dev/null | sed -n 's/^-N \(FLOTILA-ISO-[0-9A-F]*\)$/\1/p'; }
# Two hooks: DOCKER-USER sees a container's connections to other nodes and,
# with bridge-nf-call-iptables, to its neighbours on the bridge; INPUT the
# ones to a port of this node, which Docker's NAT leaves to docker-proxy.
netiso_first() { # the INPUT rules (stdin) check containers before anything else
	awk '/^-A / { if (/ -j FLOTILA-ISO$/) n++; else exit } END { exit n != 3 }'
}
netiso_hooked() {
	for i in docker0 br-+ nomad; do ipt -C DOCKER-USER -i "$i" -j FLOTILA-ISO 2>/dev/null || return 1; done
	ipt -S INPUT | netiso_first && netiso_bridged
}
netiso_bridged() { [ "$(cat /proc/sys/net/bridge/bridge-nf-call-iptables 2>/dev/null)" = 1 ]; }
netiso_unhook() { # CHAIN
	for i in docker0 br-+ nomad; do
		while ipt -C "$1" -i "$i" -j FLOTILA-ISO 2>/dev/null; do ipt -D "$1" -i "$i" -j FLOTILA-ISO; done
	done
}
# netiso_blocked: packets that reached each project chain's last rule:
# the totals kept over re-applies plus the live counters ("chain n").
netiso_blocked() {
	{
		cat "$LIB/netiso.blocked" 2>/dev/null
		for c in $(netiso_chains); do
			printf '%s ' "$c"
			iptables -w -L "$c" -n -v -x 2>/dev/null | awk 'NR > 2 { p = $1 } END { print p + 0 }'
		done
	} | awk '{ s[$1] += $2 } END { for (c in s) if (s[c] > 0) print c, s[c] }' | sort
}
netiso_off() {
	netiso_unhook DOCKER-USER
	netiso_unhook INPUT
	cs="$(netiso_chains) $(iptables -w -S FLOTILA-ISO >/dev/null 2>&1 && echo FLOTILA-ISO)"
	for c in $cs; do ipt -F "$c"; done
	for c in $cs; do ipt -X "$c"; done
	rm -f "$LIB/netiso.blocked"
}
# netiso_apply DOC: load the rules for this node's containers
netiso_apply() {
	command -v docker >/dev/null || { NI_ERR='docker not found'; return 1; }
	ipt -C FORWARD -j DOCKER-USER 2>/dev/null || { NI_ERR="FORWARD does not jump to DOCKER-USER (Docker's nftables firewall backend is not supported)"; return 1; }
	netiso_blocked >"$LIB/netiso.blocked.new" && mv "$LIB/netiso.blocked.new" "$LIB/netiso.blocked"
	netiso_render "$1" "$LIB/netiso.ctr" "$LIB/netiso.stats" >"$LIB/netiso.rules" || { NI_ERR='the rules could not be rendered'; return 1; }
	if ! out=$(iptables-restore -w --noflush <"$LIB/netiso.rules" 2>&1); then
		NI_ERR="iptables-restore: $(printf '%s' "$out" | tail -n 2 | tr '\n' ' ')"
		return 1
	fi
	for i in docker0 br-+ nomad; do
		ipt -C DOCKER-USER -i "$i" -j FLOTILA-ISO 2>/dev/null || ipt -I DOCKER-USER 1 -i "$i" -j FLOTILA-ISO
	done
	if ! ipt -S INPUT | netiso_first; then # also after flotila-firewall put its chain first
		netiso_unhook INPUT
		for i in docker0 br-+ nomad; do ipt -I INPUT 1 -i "$i" -j FLOTILA-ISO; done
	fi
	for c in $(netiso_chains); do
		grep -qx ":$c - \[0:0\]" "$LIB/netiso.rules" || { ipt -F "$c"; ipt -X "$c"; }
	done
	if ! netiso_bridged; then
		modprobe br_netfilter 2>/dev/null || true
		sysctl -qw net.bridge.bridge-nf-call-iptables=1 2>/dev/null || true
		netiso_bridged || { NI_ERR='containers of this node reach each other unchecked: the kernel module br_netfilter cannot be loaded'; return 1; }
	fi
	NI_ERR=''
}
# netiso_report STATE: flotila/cluster/netiso/nodes/<node id>
netiso_report() {
	NI_STATE=$1 NI_REPORTED=$(date +%s)
	read -r _ nc _ nu 2>/dev/null <"$LIB/netiso.stats" || { nc=0 nu=0; }
	[ "$1" != off ] || { nc=0 nu=0; }
	jq -n --arg state "$1" --arg mode "$NI_MODE" --arg hash "$NI_HASH" --arg error "${NI_ERR:-}" \
		--arg containers "$nc" --arg unknown "$nu" --arg blocked "$(netiso_blocked | tr '\n' ',' | sed 's/,$//')" \
		--arg agent "$AGENT_VERSION" --arg time "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '{Items: $ARGS.named}' |
		api "/v1/var/flotila/cluster/netiso/nodes/$ID" -X PUT --data-binary @- >/dev/null || true
}
# netiso_step: wait for the document (a blocking query: at most 2 s while
# isolation is on), then bring the rules in line with it and the
# containers running here.
netiso_step() {
	w=30
	[ "$NI_MODE" = off ] || w=2
	code=$(apiraw "/v1/var/flotila/cluster/netiso/rules?index=$NI_INDEX&wait=${w}s" -o "$NI_VAR" -D "$NI_HDR") || code=000
	idx=$(tr -d '\r' <"$NI_HDR" 2>/dev/null | awk 'tolower($1) == "x-nomad-index:" && $2 ~ /^[0-9]+$/ { i = $2 } END { print i }')
	case $code in
	200)
		[ -z "$idx" ] || NI_INDEX=$idx
		m=$(jq -r '.Items.mode // "off"' "$NI_VAR")
		if [ "$m" = off ]; then
			NI_MODE=off
		elif h=$(jq -r '.Items.hash // empty' "$NI_VAR") && [ "$h" != "$NI_HASH" ]; then
			if jq -r '.Items.rules // empty' "$NI_VAR" | base64 -d 2>/dev/null | gzip -dc >"$LIB/netiso.doc.new" 2>/dev/null &&
				netiso_valid "$LIB/netiso.doc.new"; then
				mv "$LIB/netiso.doc.new" "$LIB/netiso.doc"
				NI_HASH=$h NI_MODE=$m
			else
				NI_ERR='the rules document is not valid: kept the rules applied before'
				[ "$NI_STATE" = error ] || netiso_report error
				return
			fi
		fi
		;;
	404) NI_MODE=off ;;
	*) # Nomad unreachable, or an ACL policy from before isolation (403)
		NI_INDEX=0
		sleep 10
		return
		;;
	esac
	if [ "$NI_MODE" = off ]; then
		if [ "$NI_STATE" != off ] || iptables -w -S FLOTILA-ISO >/dev/null 2>&1; then
			netiso_off
			NI_HASH='' NI_KEY='' NI_ERR=''
			netiso_report off
		fi
		[ "$code" = 200 ] || sleep 15
		return
	fi
	ids=$(docker ps -q --no-trunc 2>/dev/null | sort | tr '\n' ' ')
	if [ "$ids" != "$NI_IDS" ] || [ ! -f "$LIB/netiso.ctr" ]; then
		# shellcheck disable=SC2086
		[ -z "$ids" ] || docker inspect -f '{{index .Config.Labels "com.hashicorp.nomad.alloc_id"}}|{{index .Config.Labels "com.hashicorp.nomad.namespace"}}|{{index .Config.Labels "com.hashicorp.nomad.job_name"}}|{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' $ids >"$LIB/netiso.ctr.new" 2>/dev/null || :
		[ -n "$ids" ] || : >"$LIB/netiso.ctr.new"
		mv "$LIB/netiso.ctr.new" "$LIB/netiso.ctr"
		NI_IDS=$ids
	fi
	key="$NI_HASH $(cksum <"$LIB/netiso.ctr")"
	if [ "$key" != "$NI_KEY" ] || ! netiso_hooked; then
		if netiso_apply "$LIB/netiso.doc"; then
			NI_KEY=$key
			netiso_report applied
		else
			NI_KEY=''
			netiso_report error
			sleep 5
		fi
	elif [ $(($(date +%s) - NI_REPORTED)) -ge 120 ]; then
		netiso_report applied # the counters
	fi
}

# --- shared storage (flotila/cluster/storage) ---
# The daemon that mounts shared volumes is a systemd service outside Nomad, so
# neither Nomad's nor its own restart touches a mount. flotila gives this node
# its sign-in and a release's version; the programs come from the releases on
# GitHub, checked against checksums. FLOTILA_AGENT_STORAGE_BIN in agent.env is
# a flotila binary to use instead (tests).
JUICEFS=1.3.4
JUICEFS_SHA_amd64=98111cc7a67660eee9dd35915c0d33529e519282c9a5adf44c85a9e6dabfa676
JUICEFS_SHA_arm64=4128460e837d75fb5dda1dbaeeee1546f09825f511087cb83a9d718fabe9fcb7
SF=/etc/flotila/storage SF_BIN=/usr/local/lib/flotila SF_ERR='' SF_WAS='' SF_SENT=0 SF_RETRY=0
sf_put() { # DST < content: 0 if it changed
	cat >"$1.new"
	if cmp -s "$1.new" "$1"; then
		rm -f "${1:?}.new"
		return 1
	fi
	mv "$1.new" "$1"
}
sf_report() { # STATE
	now=$(date +%s)
	[ "$1 $SF_ERR" != "$SF_WAS" ] || [ $((now - SF_SENT)) -ge 120 ] || return 0
	SF_WAS="$1 $SF_ERR" SF_SENT=$now
	jq -n --arg state "$1" --arg message "$SF_ERR" --arg version "$(cat $SF_BIN/flotila.version 2>/dev/null)" \
		--arg juicefs "$(cat $SF_BIN/juicefs.version 2>/dev/null)" --arg time "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '{Items: $ARGS.named}' |
		api "/v1/var/flotila/cluster/storage/reports/$ID" -X PUT --data-binary @- >/dev/null || true
}
# sf_unpack URL SHA256 PROGRAM VERSION: one program of a .tar.gz
sf_unpack() {
	d=$(mktemp -d "$SF_BIN/tmp.XXXXXX") || { SF_ERR="cannot write to $SF_BIN"; return 1; }
	if ! curl -fsSL --max-time 300 "$1" -o "$d/a.tgz"; then
		SF_ERR="cannot download $1"
	elif [ "$(sha256sum "$d/a.tgz" | cut -d ' ' -f 1)" != "$2" ]; then
		SF_ERR="wrong checksum: $1"
	elif ! tar -xzf "$d/a.tgz" -C "$d" "$3"; then
		SF_ERR="cannot unpack $1"
	else
		chown root:root "$d/$3" && chmod 0755 "$d/$3" && mv "$d/$3" "$SF_BIN/$3" && printf '%s\n' "$4" >"$SF_BIN/$3.version"
	fi
	rm -rf "${d:?}"
	[ -z "$SF_ERR" ]
}
sf_install() { # VERSION: sets SF_NEW when the daemon's program changed
	mkdir -p "$SF_BIN"
	if ! command -v fusermount3 >/dev/null; then
		apt-get update -qq >/dev/null 2>&1
		DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends fuse3 >/dev/null 2>&1 || { SF_ERR='cannot install the package fuse3'; return 1; }
	fi
	arch=$(dpkg --print-architecture)
	if [ "$(cat "$SF_BIN/juicefs.version" 2>/dev/null)" != "$JUICEFS" ]; then
		case $arch in amd64) sum=$JUICEFS_SHA_amd64 ;; arm64) sum=$JUICEFS_SHA_arm64 ;; *) SF_ERR="no JuiceFS for $arch"; return 1 ;; esac
		sf_unpack "https://github.com/juicedata/juicefs/releases/download/v$JUICEFS/juicefs-$JUICEFS-linux-$arch.tar.gz" "$sum" juicefs "$JUICEFS" || return 1
	fi
	if [ -n "${FLOTILA_AGENT_STORAGE_BIN:-}" ]; then
		cmp -s "$FLOTILA_AGENT_STORAGE_BIN" "$SF_BIN/flotila" && return 0
		install -m 0755 "$FLOTILA_AGENT_STORAGE_BIN" "$SF_BIN/flotila.new" && mv "$SF_BIN/flotila.new" "$SF_BIN/flotila" && SF_NEW=1
		return
	fi
	[ "$(cat "$SF_BIN/flotila.version" 2>/dev/null)" != "$1" ] || return 0
	if ! semver "$1"; then
		[ -x "$SF_BIN/flotila" ] && return 0 # a control plane between releases
		SF_ERR='the control plane is not a release: no program to download'
		return 1
	fi
	rel=https://github.com/$FLOTILA_REPO/releases/download/v$1 name=flotila_$1_linux_$arch.tar.gz
	sum=$(curl -fsSL --max-time 60 "$rel/SHA256SUMS" | awk -v n="$name" '$2 == n { print $1 }')
	[ -n "$sum" ] || { SF_ERR="no checksum of $name in $rel/SHA256SUMS"; return 1; }
	sf_unpack "$rel/$name" "$sum" flotila "$1" && SF_NEW=1
}
storage_step() {
	(umask 077; mkdir -p "$SF"; : >"$SF/signin")
	code=$(apiraw "/v1/var/flotila/cluster/storage/nodes/$ID" -o "$SF/signin") || code=000
	if [ "$code" = 404 ] && [ -f "$SF/node.json" ] && ! grep -q "^JuiceFS:[^ ]* $NOMAD_DATA/client/csi/node/flotila-shared/" /proc/mounts; then
		systemctl disable -q --now flotila-storage.socket flotila-storage.service # shared storage was removed
		rm -f "${SF:?}/node.json"
	fi
	if [ "$code" != 200 ] || [ "$(jq -r '.Items.ready // empty' "$SF/signin")" != true ]; then
		rm -f "${SF:?}/signin"
		return
	fi
	SF_NEW='' SF_ERR=''
	if [ "$(date +%s)" -lt "$SF_RETRY" ]; then
		SF_ERR=${SF_WAS#* }
	elif ! sf_install "$(jq -r '.Items.version // empty' "$SF/signin")"; then
		SF_RETRY=$(($(date +%s) + 300))
	fi
	umask 077
	! jq -r .Items.ca "$SF/signin" | sf_put "$SF/ca.pem" || SF_NEW=1
	! jq -S --arg h "$NOMAD_DATA/client/csi/node/flotila-shared" '.Items.config | fromjson | . + {host_dir: $h}' "$SF/signin" | sf_put "$SF/node.json" || SF_NEW=1
	umask 022
	rm -f "${SF:?}/signin"
	sf_unit=''
	sf_put /etc/systemd/system/flotila-storage.socket <<UNIT && sf_unit=1
[Unit]
Description=flotila shared storage: the mounts' way to the metadata database

[Socket]
# systemd keeps it while the daemon restarts: connections wait, not fail.
ListenStream=127.0.0.1:6432
Backlog=4096

[Install]
WantedBy=sockets.target
UNIT
	sf_put /etc/systemd/system/flotila-storage.service <<UNIT && sf_unit=1
[Unit]
Description=flotila shared storage: mounts the volumes of this node
Requires=flotila-storage.socket
After=network-online.target flotila-storage.socket
Wants=network-online.target
StartLimitIntervalSec=0

[Service]
ExecStart=$SF_BIN/flotila storage-node $SF/node.json
Restart=always
RestartSec=2
# The mounts are processes of their own: a restart leaves them alone.
KillMode=process
OOMPolicy=continue
OOMScoreAdjust=-500
LimitNOFILE=1048576
TasksMax=infinity

[Install]
WantedBy=multi-user.target
UNIT
	if [ -n "$sf_unit" ]; then
		systemctl daemon-reload
		SF_NEW=1
	fi
	if [ -x "$SF_BIN/flotila" ] && [ -x "$SF_BIN/juicefs" ]; then
		systemctl enable -q flotila-storage.socket flotila-storage.service
		if [ -n "$SF_NEW" ] || ! systemctl is-active -q flotila-storage; then systemctl restart flotila-storage; fi
	fi
	[ -n "$SF_ERR" ] || systemctl is-active -q flotila-storage || SF_ERR='the daemon does not start: journalctl -u flotila-storage'
	if [ -n "$SF_ERR" ]; then sf_report error; else sf_report running; fi
}

ID=''
until ID=$(cat "$NOMAD_DATA/client/client-id" 2>/dev/null) && [ -n "$ID" ]; do sleep 5; done
if [ -f "$LIB/state" ]; then
	{ read -r OP; read -r KIND; read -r st; read -r msg; } <"$LIB/state"
	report "$st" "$msg" || true
else
	report idle '' || true
fi
LAST_OPS=0
while :; do
	# shellcheck disable=SC1091
	. /etc/flotila/agent.env # bootstrap.sh may have changed it
	now=$(date +%s)
	if [ $((now - LAST_OPS)) -ge 15 ] && LAST_OPS=$now && DOC=$(api "/v1/var/flotila/cluster/ops/$ID" 2>/dev/null); then
		id=$(field id)
		if [ -n "$id" ] && [ "$id" != "$(cat "$LIB/last" 2>/dev/null)" ]; then
			# Once per operation, even if the agent stops halfway: flotila
			# then times out, and a retry is a new operation.
			printf '%s\n' "$id" >"$LIB/last"
			OP=$id KIND=$(field kind)
			case $KIND in
			hashicorp) op_hashicorp ;;
			flotila) op_flotila ;;
			*) report failed "unknown operation: $KIND" ;;
			esac
		fi
	fi
	[ -z "$REEXEC" ] || exec /usr/local/sbin/flotila-agent
	[ "$LAST_OPS" != "$now" ] || storage_step
	[ "$LAST_OPS" != "$now" ] || sched_step
	netiso_step
	[ "$(date +%s)" -gt "$now" ] || sleep 1 # never a busy loop
done
AGENT
	changed=''
	install_file "$tmp" /usr/local/sbin/flotila-agent 0755 && changed=1
	tmp=$(mktemp)
	{
		nomad_env
		echo "NOMAD_ADDR='$NOMAD_ADDR'"
		echo "NOMAD_CACERT='${NOMAD_CACERT:-}'"
		echo "NOMAD_DATA='$NOMAD_DATA'"
		echo "FLOTILA_REPO='$REPO'"
		echo "MODE='$MODE'"
		# test overrides, kept
		grep '^FLOTILA_AGENT_' "$ETC/agent.env" 2>/dev/null || true
	} >"$tmp"
	install_file "$tmp" "$ETC/agent.env" 0600 && changed=1
	tmp=$(mktemp)
	cat >"$tmp" <<'UNIT'
[Unit]
Description=flotila node agent (upgrades, network isolation, shared storage)
After=network-online.target nomad.service docker.service

[Service]
ExecStart=/usr/local/sbin/flotila-agent
Restart=always
RestartSec=10
# A restart leaves an upgrade it started (apt, bootstrap.sh) running.
KillMode=process

[Install]
WantedBy=multi-user.target
UNIT
	install_file "$tmp" /etc/systemd/system/flotila-agent.service 0644 && { systemctl daemon-reload; changed=1; }
	systemctl enable -q flotila-agent
	if [ -n "${FLOTILA_AGENT_OP:-}" ]; then
		:
	elif [ -n "$changed$tls_nomad_changed" ] || ! systemctl is-active -q flotila-agent; then # it reports the certificate
		log "(re)starting the node agent"
		systemctl restart flotila-agent
	fi
}

start() { # unit changed
	systemctl enable "$1" >/dev/null 2>&1
	if [ -n "$2" ] || ! systemctl is-active -q "$1"; then
		log "(re)starting $1"
		systemctl restart "$1"
	fi
}
# client registered since the restart below (accepted introduction)
registered() { journalctl -u nomad --since "$t0" | grep -q "node registration complete"; }
t0=$(date '+%Y-%m-%d %H:%M:%S')
start consul "$consul_changed"
start nomad "$nomad_changed"

if [ "$ROLE" = server ]; then
	wait_for 120 "Consul leader" consul_up || die "Consul has no leader: journalctl -u consul"
	wait_for 120 "Nomad leader" nomad_up || die "Nomad has no leader: journalctl -u nomad"
fi

# --- join: done --------------------------------------------------------------
if [ "$MODE" = join ]; then
	if [ -n "$nomad_changed" ]; then
		wait_for 90 "" registered || {
			systemctl is-active -q nomad || die "nomad is not running: journalctl -u nomad"
			die "the servers did not accept this node: expired introduction token?
Get a new join command on the first node (--join-command) and run it here."
		}
		log "Nomad client registered"
	fi
	install_agent
	echo
	echo "Joined $JOIN as $ROLE ($PRIV)$([ "$EDGE" = true ] && echo ', edge: serves 80/443')."
	[ "$ROLE" != server ] || echo "Check on the first node: nomad server members (NOMAD_TOKEN from $ETC/nomad-management.token)"
	exit 0
fi

# --- init: ACL, own client, flotila ------------------------------------------
nomad_env

# Consul ACL policies and tokens (idempotent: tokens have fixed secrets).
acl_policy() { # name description rules
	if CONSUL_HTTP_TOKEN=$CMGMT consul acl policy read -name "$1" >/dev/null 2>&1; then
		CONSUL_HTTP_TOKEN=$CMGMT consul acl policy update -name "$1" -description "$2" -rules "$3" >/dev/null
	else
		CONSUL_HTTP_TOKEN=$CMGMT consul acl policy create -name "$1" -description "$2" -rules "$3" >/dev/null
	fi
}
acl_token() { # secret description policy
	CONSUL_HTTP_TOKEN=$1 consul acl token read -self >/dev/null 2>&1 ||
		CONSUL_HTTP_TOKEN=$CMGMT consul acl token create -secret "$1" -description "$2" -policy-name "$3" >/dev/null
}
if [ "$CACL" = 1 ]; then
	CMGMT=$(cat "$ETC/consul-management.token")
	wait_for 60 "Consul ACLs" env CONSUL_HTTP_TOKEN="$CMGMT" consul acl token read -self ||
		die "Consul ACLs are not ready: journalctl -u consul"
	acl_policy flotila-agents "Consul and Nomad agents: own node, Nomad's services" '
agent_prefix "" { policy = "read" }
node_prefix "" { policy = "write" }
service_prefix "" { policy = "write" }'
	acl_policy flotila-anonymous "anonymous: read the catalog (templates, DNS)" '
node_prefix "" { policy = "read" }
service_prefix "" { policy = "read" }'
	acl_policy flotila-edge "edge (Caddy): certificates in flotila/caddytls/ with locks" '
agent_prefix "" { policy = "read" }
node_prefix "" { policy = "read" }
service_prefix "" { policy = "read" }
session_prefix "" { policy = "write" }
key_prefix "flotila/caddytls/" { policy = "write" }'
	acl_token "$CONSUL_AGENT_TOKEN" "flotila agents" flotila-agents
	acl_token "$(cat "$ETC/consul-edge.token")" "flotila edge" flotila-edge
	# Patroni on shared storage's database servers keeps its lock there.
	acl_policy flotila-storage "shared storage: Patroni's keys in flotila/storage/ with locks" '
agent_prefix "" { policy = "read" }
node_prefix "" { policy = "read" }
service_prefix "" { policy = "read" }
session_prefix "" { policy = "write" }
key_prefix "flotila/storage/" { policy = "write" }'
	[ -s "$ETC/consul-storage.token" ] || (umask 077; cat /proc/sys/kernel/random/uuid >"$ETC/consul-storage.token")
	acl_token "$(cat "$ETC/consul-storage.token")" "flotila shared storage" flotila-storage
	CONSUL_HTTP_TOKEN=$CMGMT consul acl token update -id 00000000-0000-0000-0000-000000000002 \
		-description "Anonymous Token" -policy-name flotila-anonymous >/dev/null
	# Workload identity for job services (Nomad 1.10+ has no other way).
	if ! CONSUL_HTTP_TOKEN=$CMGMT consul acl auth-method read -name nomad-workloads >/dev/null 2>&1; then
		log "Consul auth method for Nomad workloads"
		CONSUL_HTTP_TOKEN=$CMGMT nomad setup consul -y \
			-jwks-url https://127.0.0.1:4646/.well-known/jwks.json -jwks-ca-file /etc/nomad.d/tls/ca.pem >/dev/null ||
			die "nomad setup consul failed"
	fi
	# Tasks may read the catalog, not KV (setup's default allows all KV,
	# where the edge keeps its certificates), in both Nomad namespaces.
	acl_policy policy-nomad-tasks "Nomad tasks: read the catalog" '
node_prefix "" { policy = "read" }
service_prefix "" { policy = "read" }'
	for ns in default flotila-system; do
		CONSUL_HTTP_TOKEN=$CMGMT consul acl role read -name "nomad-$ns-tasks" >/dev/null 2>&1 ||
			CONSUL_HTTP_TOKEN=$CMGMT consul acl role create -name "nomad-$ns-tasks" \
				-description "Nomad tasks in namespace $ns" -policy-name policy-nomad-tasks >/dev/null
	done
fi
if [ ! -s "$ETC/nomad-management.token" ]; then
	log "bootstrapping Nomad ACL"
	out=$(nomad acl bootstrap -json) ||
		die "nomad acl bootstrap failed. If ACLs were bootstrapped before, put the management token in $ETC/nomad-management.token"
	(umask 077; printf '%s\n' "$out" | jq -r .SecretID >"$ETC/nomad-management.token")
fi
NOMAD_TOKEN=$(token)
export NOMAD_TOKEN
if [ "$TLS" = 1 ]; then
	agent_token_ensure
	install_agent
fi

self_ready() { [ "$(nomad node status -self -t '{{.Status}}' 2>/dev/null)" = ready ]; }
if ! self_ready; then
	# Strict client introduction applies to this node's client as well.
	if ! wait_for 20 "" self_ready; then
		log "registering this node's Nomad client"
		mkdir -p "$NOMAD_DATA/client"
		(umask 077; nomad node intro create -ttl 10m -t '{{.JWT}}' >"$NOMAD_DATA/client/intro_token.jwt")
		systemctl restart nomad
		wait_for 120 "local client" self_ready || die "Nomad client not ready: journalctl -u nomad"
	fi
fi

# --- disaster recovery -------------------------------------------------------
# The snapshot replaces the new cluster's Nomad state with the old one's: its
# ACL tokens (so this node's management token stops working: reset the ACL
# bootstrap), its keyring and its nodes (so this client must introduce itself
# again with a fresh identity). Volumes of the old nodes are gone with them:
# dropped here, flotila re-creates them when a database or app is saved.
# install.sh below then writes this cluster's tokens over the restored ones.
if [ -n "$O_RESTORE" ]; then
	snap=$O_RESTORE
	if [ "$snap" = latest ]; then
		# shellcheck disable=SC1091
		[ -n "${RESTIC_REPOSITORY:-}" ] || [ ! -f "$ETC/backup.env" ] || . "$ETC/backup.env"
		[ -n "${RESTIC_REPOSITORY:-}" ] && [ -n "${RESTIC_PASSWORD:-}" ] ||
			die "--restore latest needs RESTIC_REPOSITORY and RESTIC_PASSWORD"
		log "fetching the latest snapshot from $RESTIC_REPOSITORY"
		snap=$ETC/restore.snap
		docker pull -q restic/restic:0.17.3 >/dev/null || die "could not pull restic/restic:0.17.3"
		(umask 077; docker run --rm --network host -e RESTIC_REPOSITORY -e RESTIC_PASSWORD -e AWS_ACCESS_KEY_ID -e AWS_SECRET_ACCESS_KEY -e AWS_DEFAULT_REGION \
			restic/restic:0.17.3 dump --host flotila --tag nomad-snapshot latest /alloc/data/nomad.snap >"$snap") ||
			die "could not fetch the snapshot"
	fi
	# Encrypted to the snapshot key (age): decrypted with the identity by the
	# flotila binary of this release's image. Older snapshots are plain.
	if [ "$(head -c 21 "$snap" | tr -cd 'a-z0-9./-')" = age-encryption.org/v1 ]; then
		[ -n "$O_SNAPKEY" ] || die "--restore: the snapshot is encrypted: give its key with --snapshot-key FILE (the age identity the first run wrote to $ETC/snapshot-key-*.txt)"
		log "decrypting the snapshot"
		plain=$ETC/restore.plain.snap
		(umask 077; docker run --rm -i --network none --user 0 -v "$O_SNAPKEY:/snapshot-key:ro" --entrypoint /flotila "$IMAGE" \
			snapshot decrypt -i /snapshot-key <"$snap" >"$plain") || {
			rm -f "$plain"
			die "could not decrypt the snapshot with $O_SNAPKEY (the key of the snapshot's time? after a rotation older snapshots need the older key)"
		}
		[ "$snap" = "$O_RESTORE" ] || rm -f "$snap"
		snap=$plain
	elif [ -n "$O_SNAPKEY" ]; then
		log "the snapshot is not encrypted (taken before snapshot encryption): --snapshot-key is not needed"
	fi
	nomad operator snapshot inspect "$snap" >/dev/null || die "--restore: not a Nomad snapshot: $snap"
	log "restoring the Nomad snapshot"
	nomad operator snapshot restore "$snap" >/dev/null || die "snapshot restore failed"
	[ "$snap" = "$O_RESTORE" ] || rm -f "$snap"
	reset=$(NOMAD_TOKEN='' nomad acl bootstrap 2>&1 | sed -n 's/.*reset index: \([0-9]*\).*/\1/p')
	[ -n "$reset" ] || die "no ACL reset index after the restore"
	printf '%s\n' "$reset" >"$NOMAD_DATA/server/acl-bootstrap-reset"
	out=$(NOMAD_TOKEN='' nomad acl bootstrap -json) || die "ACL bootstrap after the restore failed"
	rm -f "$NOMAD_DATA/server/acl-bootstrap-reset"
	(umask 077; printf '%s\n' "$out" | jq -r .SecretID >"$ETC/nomad-management.token")
	NOMAD_TOKEN=$(token)
	export NOMAD_TOKEN
	log "introducing this node's client to the restored cluster"
	intro=$(nomad node intro create -ttl 10m -t '{{.JWT}}') || die "could not create an introduction token"
	systemctl stop nomad
	docker ps -aq --filter label=com.hashicorp.nomad.alloc_id | xargs -r docker rm -f >/dev/null
	rm -f "$NOMAD_DATA/client/client-id" "$NOMAD_DATA/client/secret-id" "$NOMAD_DATA/client/state.db"
	(umask 077; printf '%s' "$intro" >"$NOMAD_DATA/client/intro_token.jwt")
	systemctl start nomad
	wait_for 120 "local client" self_ready || die "Nomad client not ready: journalctl -u nomad"
	# Every other node in the snapshot is one of the lost cluster's: purge
	# them (their allocations become lost), then drop their volumes.
	self=$(nomad node status -self -t '{{.ID}}')
	for n in $(nomad node status -json | jq -r --arg self "$self" '.[] | select(.ID != $self) | .ID'); do
		ncurl "/v1/node/$n/purge" -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" >/dev/null || warn "could not purge node $n"
	done
	old_volumes() {
		nomad volume status -type host -namespace '*' -json 2>/dev/null |
			jq -r --arg self "$self" '.[]? | select(.NodeID != $self) | "\(.ID) \(.Namespace)"'
	}
	drop_old_volumes() {
		old_volumes | while read -r id ns; do
			nomad volume delete -type host -force -namespace "$ns" "$id" >/dev/null 2>&1 || true
		done
		[ -z "$(old_volumes)" ]
	}
	wait_for 120 "" drop_old_volumes || warn "volumes of the old nodes are left: nomad volume delete -type host -force ID"
	# The replacements of allocations with a sticky, migrating disk (the
	# registry, central logs, metrics) wait forever for their predecessor on
	# a purged node (Nomad's migrator is refused asking for that node). Stop
	# them and restart the client so it lets go: their jobs place new ones.
	sleep 15
	stuck=0
	for a in $(ncurl "/v1/allocations?namespace=*" -H "X-Nomad-Token: $NOMAD_TOKEN" |
		jq -r --arg self "$self" '.[] | select(.NodeID == $self and .ClientStatus == "pending") | "\(.ID)/\(.Namespace)"'); do
		info=$(ncurl "/v1/allocation/${a%/*}?namespace=${a#*/}" -H "X-Nomad-Token: $NOMAD_TOKEN") || continue
		prev=$(printf '%s' "$info" | jq -r '.PreviousAllocation // empty')
		[ -n "$prev" ] || continue
		pnode=$(ncurl "/v1/allocation/$prev?namespace=${a#*/}" -H "X-Nomad-Token: $NOMAD_TOKEN" | jq -r '.NodeID // empty') || pnode=''
		[ "$pnode" != "$self" ] || continue
		ncurl "/v1/allocation/${a%/*}/stop?namespace=${a#*/}" -X POST -H "X-Nomad-Token: $NOMAD_TOKEN" >/dev/null && stuck=$((stuck + 1))
	done
	if [ "$stuck" -gt 0 ]; then
		log "restarting the Nomad client for $stuck allocation(s) waiting on the lost nodes"
		systemctl restart nomad
		wait_for 120 "local client" self_ready || die "Nomad client not ready: journalctl -u nomad"
	fi
	restored=1
fi

if [ ! -s "$ETC/flotila-token" ]; then
	(umask 077; head -c 32 /dev/urandom | base64 | tr -d '\n=+/' >"$ETC/flotila-token")
fi

# Backups: the restic repository of every backup job, and Raft snapshots of
# Nomad (all flotila state) to it, hourly. Which settings win:
#   1. given on this run (--backup-* flags or the environment): written to
#      the cluster (nomad/jobs) and kept in backup.env;
#   2. the cluster's own (set in the UI, or by an earlier run): kept as they
#      are, the snapshot job installed (a rotated password stays valid);
#   3. backup.env from an earlier run (a cluster without them yet).
# With --backup-repo and no password one is generated: a new repository.
mask_repo() { printf '%s' "$1" | sed 's#\(://[^/@:]*\):[^/]*@#\1:***@#'; }
cluster_repo=$(nomad var get -namespace flotila-system -item RESTIC_REPOSITORY nomad/jobs 2>/dev/null || true)
SNAPSHOTS=''
generated=''
if [ -n "$BACKUP_GIVEN" ] && [ -n "${RESTIC_REPOSITORY:-}" ]; then
	# The same address as the cluster's: its password stays (a re-run with
	# the first run's flags must not generate a new one, and a key rotated
	# in the UI must not be undone); S3 settings not given are kept.
	if [ -n "$cluster_repo" ] && [ "$cluster_repo" = "$RESTIC_REPOSITORY" ]; then
		cluster_pw=$(nomad var get -namespace flotila-system -item RESTIC_PASSWORD nomad/jobs 2>/dev/null || true)
		if [ -n "$cluster_pw" ]; then
			[ -z "${RESTIC_PASSWORD:-}" ] || [ "$RESTIC_PASSWORD" = "$cluster_pw" ] ||
				warn "the given backup password differs from the one flotila uses for $(mask_repo "$RESTIC_REPOSITORY") (rotated on the Components page?): keeping flotila's"
			RESTIC_PASSWORD=$cluster_pw
		fi
		for k in AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_DEFAULT_REGION; do
			eval "v=\${$k:-}"
			# shellcheck disable=SC2154
			[ -n "$v" ] || eval "$k=\$(nomad var get -namespace flotila-system -item $k nomad/jobs 2>/dev/null || true)"
		done
	fi
	if [ -z "${RESTIC_PASSWORD:-}" ] && [ -n "$O_BREPO" ]; then
		RESTIC_PASSWORD=$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
		generated=1
	fi
	[ -n "${RESTIC_PASSWORD:-}" ] || die "RESTIC_REPOSITORY needs RESTIC_PASSWORD"
	(
		umask 077
		for k in RESTIC_REPOSITORY RESTIC_PASSWORD AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_DEFAULT_REGION; do
			eval "v=\${$k:-}"
			# shellcheck disable=SC2154
			[ -z "$v" ] || printf "%s='%s'\n" "$k" "$(printf '%s' "$v" | sed "s/'/'\\\\''/g")"
		done >"$ETC/backup.env"
	)
elif [ -n "$cluster_repo" ]; then
	unset RESTIC_REPOSITORY
	SNAPSHOTS=1
elif [ -f "$ETC/backup.env" ]; then
	# shellcheck disable=SC1091
	. "$ETC/backup.env"
fi
if { [ -n "${RESTIC_REPOSITORY:-}" ] || [ -n "$SNAPSHOTS" ]; } && [ "$TLS" = 1 ] && ! grep -q SNAPSHOT_NOMAD_ADDR "$SRC/deploy/install.sh"; then
	die "backups on a TLS cluster need flotila v0.2.0 or newer (--version)"
fi
if [ -n "${RESTIC_REPOSITORY:-}" ]; then
	[ -n "${RESTIC_PASSWORD:-}" ] || die "RESTIC_REPOSITORY needs RESTIC_PASSWORD"
	export RESTIC_REPOSITORY RESTIC_PASSWORD AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_DEFAULT_REGION
	backups="to $(mask_repo "$RESTIC_REPOSITORY") (Raft snapshots hourly)"
elif [ -n "$SNAPSHOTS" ]; then
	backups="to $(mask_repo "$cluster_repo") as set in flotila (Raft snapshots hourly)"
else
	unset RESTIC_REPOSITORY
	backups=''
fi
export SNAPSHOTS

# Raft snapshot encryption: a snapshot holds Nomad's ACL tokens and the
# control plane holds the backup repository's password, so the snapshot job
# encrypts each one to an age public key (in the job, which the control
# plane cannot change). Which key: --snapshot-recipient, else the installed
# job's (re-runs and a restored cluster keep it), else a new pair whose
# private half is written here once, for the operator to move off.
SNAPSHOT_RECIPIENT='' snapkey=''
if [ -n "$backups" ] && grep -q SNAPSHOT_RECIPIENT "$SRC/deploy/install.sh"; then
	cur_rcpt=$(nomad job inspect -namespace flotila-ops -t '{{ index .Meta "flotila.recipient" }}' flotila-snapshot 2>/dev/null) || cur_rcpt=''
	printf '%s\n' "$cur_rcpt" | grep -Eqx "$AGE_RECIPIENT" || cur_rcpt=''
	case $O_SNAPRCPT in
	new) ;;
	'') SNAPSHOT_RECIPIENT=$cur_rcpt ;;
	*) SNAPSHOT_RECIPIENT=$O_SNAPRCPT ;;
	esac
	if [ -z "$SNAPSHOT_RECIPIENT" ]; then
		snapkey=$ETC/snapshot-key-$(date -u +%Y%m%dT%H%M%SZ).txt
		log "making the key pair Raft snapshots are encrypted to"
		(umask 077; docker run --rm --network none --entrypoint /flotila "$IMAGE" snapshot keygen >"$snapkey.tmp") || {
			rm -f "$snapkey.tmp"
			die "could not make the snapshot key with $IMAGE"
		}
		mv "$snapkey.tmp" "$snapkey"
		SNAPSHOT_RECIPIENT=$(sed -n 's/^# public key: //p' "$snapkey")
		printf '%s\n' "$SNAPSHOT_RECIPIENT" | grep -Eqx "$AGE_RECIPIENT" || die "the snapshot key in $snapkey has no age public key"
	fi
	if [ -n "$cur_rcpt" ] && [ "$cur_rcpt" != "$SNAPSHOT_RECIPIENT" ]; then
		log "Raft snapshots: encrypted to $SNAPSHOT_RECIPIENT from now on (snapshots taken before need the earlier key)"
	fi
elif [ -n "$O_SNAPRCPT" ]; then
	if [ -z "$backups" ]; then
		warn "--snapshot-recipient: no backup repository, so no Raft snapshots to encrypt"
	else
		warn "--snapshot-recipient: this release's install.sh does not encrypt Raft snapshots"
	fi
fi
export SNAPSHOT_RECIPIENT

acme_ca=''
[ "$ACME_STAGING" != true ] || acme_ca=$ACME_STAGING_CA
log "installing flotila ($IMAGE)"
if [ "$TLS" = 1 ]; then
	# The snapshot job reaches Nomad through its task API socket.
	snap=unix:///secrets/api.sock
else
	# Clusters without TLS: the snapshot job (a container) uses the private address.
	snap=http://$PRIV:4646
fi
[ "$CACL" != 1 ] || EDGE_CONSUL_TOKEN=$(cat "$ETC/consul-edge.token")
# Platform jobs (kept from earlier runs): see "Smaller servers" in --help.
CENTRAL_LOGS=${P_LOGS:-true} APP_AUTOSCALING=${P_AUTOSCALING:-true} LOGS_MAX_DISK_MB=${P_LOGS_DISK:-8000}
export CENTRAL_LOGS APP_AUTOSCALING LOGS_MAX_DISK_MB
# The build registry: flotila sets it up once it runs (logins, then the job).
reg=''
! registry_on || reg=$REGISTRY_ADDR
if [ -n "$reg" ] && ! grep -q REGISTRY_ADDRESS "$SRC/deploy/install.sh"; then
	warn "this release's install.sh does not install the build registry: set it up on the Components page"
fi
EDGE_CONSUL_TOKEN=${EDGE_CONSUL_TOKEN:-} SNAPSHOT_NOMAD_ADDR=$snap FLOTILA_IMAGE=$IMAGE EDGE_IMAGE=$EDGE_IMAGE \
	FLOTILA_TOKEN=$(cat "$ETC/flotila-token") FLOTILA_DOMAIN=$DOMAIN ACME_EMAIL=$EMAIL ACME_CA=$acme_ca \
	REGISTRY_ADDRESS=$reg sh "$SRC/deploy/install.sh" >/dev/null

if [ -n "$O_ADMIN_ALLOW" ]; then
	set_admin_allow "$(admin_allow_value "$O_ADMIN_ALLOW")"
	if [ "$O_ADMIN_ALLOW" = off ]; then
		log "admin UI: no address restriction"
	else
		log "admin UI: only from $O_ADMIN_ALLOW (the way back: run this again with --admin-allow off)"
	fi
fi

# The apps domain: the variable flotila reads (item "domain" wins over
# what the Edge page stored).
if [ "$O_APPS_DOMAIN" = off ]; then
	nomad var purge flotila/apps-domain >/dev/null 2>&1 || true
	log "apps domain: off"
elif [ -n "$O_APPS_DOMAIN" ]; then
	nomad var put -force flotila/apps-domain domain="$O_APPS_DOMAIN" >/dev/null || die "could not write the apps domain"
	case $O_APPS_DOMAIN in
	*.sslip.io) log "apps domain: $O_APPS_DOMAIN" ;;
	*) log "apps domain: $O_APPS_DOMAIN (create the DNS record *.$O_APPS_DOMAIN -> the edge nodes' public addresses)" ;;
	esac
fi

flotila_up() { [ "$(curl -sf 'http://127.0.0.1:8500/v1/health/service/flotila?passing' | jq length)" -gt 0 ]; }
log "waiting for flotila (pulls images)"
wait_for 600 "flotila to pass its health check" flotila_up ||
	warn "flotila is not healthy yet: nomad job status flotila"
# An upgrade: the old replicas answer until the new ones took over one by one.
deploy_state() { nomad operator api /v1/job/flotila/deployment 2>/dev/null </dev/null | jq -r '.Status // "none"' 2>/dev/null || echo unknown; }
flotila_settled() { case $(deploy_state) in running | pending) return 1 ;; esac; }
sleep 3 # Nomad makes the deployment a moment after the job is registered
if ! flotila_settled; then
	log "waiting for the new replicas to take over"
	wait_for 900 "every flotila replica to run this version" flotila_settled ||
		warn "the replicas are still being replaced: nomad job status flotila"
fi
[ "$(deploy_state)" != failed ] ||
	warn "this version of flotila did not start; the one before keeps running: nomad job status flotila, nomad alloc logs -job flotila"
if [ -n "$reg" ]; then
	registry_up() { [ "$(curl -sf 'http://127.0.0.1:8500/v1/health/service/flotila-registry?passing' | jq length)" -gt 0 ]; }
	log "waiting for the build registry ($reg)"
	wait_for 300 "the build registry to pass its health check" registry_up ||
		warn "the build registry is not running yet: nomad job status flotila-registry"
fi

# --- summary -------------------------------------------------------------------
# Where to go, how to sign in, the platform health checks (what flotila
# doctor prints) and what is still to set up.
pub=$PUBLIC_IP
[ -n "$pub" ] || pub=$(public_ip)
api_addr=$(curl -sf 'http://127.0.0.1:8500/v1/health/service/flotila?passing' | jq -r '.[0].Service | "\(.Address):\(.Port)"' 2>/dev/null) || api_addr=''
case $api_addr in *:[0-9]*) ;; *) api_addr='' ;; esac
fapi() { # PATH [curl args]: flotila's API with the install token
	[ -n "$api_addr" ] || return 1
	fapi_with "$ETC/flotila-token" "$@"
}
health=$(fapi '/api/health/checks?refresh=true') || health=''
channels=$(fapi /api/notifications | jq '.channels | length' 2>/dev/null) || channels=''

# Nobody has an account yet: a link that makes the first admin, once. Each
# run makes a new one and the one before stops working.
no_users=$(fapi /api/login/hint | jq -r .no_users 2>/dev/null) || no_users=''
signin=''
if [ "$no_users" = true ]; then
	signin=$(fapi /api/invites -H 'Content-Type: application/json' -d '{"role":"admin","first":true,"expires_in":"24h"}' |
		jq -r '.token // empty' 2>/dev/null) || signin=''
fi

echo
echo "flotila is installed (Nomad $(nomad version | sed -n '1s/Nomad v//p'), Consul $(consul version | sed -n '1s/Consul v//p'))$([ "$SINGLE" = 1 ] && echo ' on one server')."
echo
if [ -n "$DOMAIN" ]; then
	echo "  Open      https://$DOMAIN"
	ips=$(getent ahostsv4 "$DOMAIN" 2>/dev/null | awk '{ print $1 }' | sort -u | tr '\n' ' ')
	if [ -z "$ips" ]; then
		echo "            DNS: $DOMAIN does not resolve yet: add an A record -> ${pub:-the public IPv4 of this server}"
	elif [ -n "$pub" ] && ! printf ' %s ' "$ips" | grep -q " $pub "; then
		echo "            DNS: $DOMAIN -> ${ips% }, this server is $pub (fine behind a CDN or NAT)"
	fi
	case $DOMAIN in
	*.sslip.io) echo "            (a temporary name; your own: run this again with --domain admin.example.com)" ;;
	*) echo "            (the certificate comes from Let's Encrypt within a minute of DNS pointing here)" ;;
	esac
	allow=$(nomad var get -item ADMIN_ALLOW nomad/jobs/flotila-edge 2>/dev/null) || allow=''
	[ -z "$allow" ] || echo "            only from: $allow (--admin-allow; off undoes it)"
else
	echo "  Open      no --domain: only through an SSH tunnel, e.g."
	echo "            ssh -L 8080:${api_addr:-<flotila address>} root@${pub:-<this server>}   then http://localhost:8080"
	echo "            (or run this again with --domain admin.example.com --email you@example.com)"
fi
if [ -n "$signin" ]; then
	base=http://localhost:8080
	[ -z "$DOMAIN" ] || base=https://$DOMAIN
	echo "  Sign in   make your admin account with this link (works once, for 24 hours;"
	echo "            whoever opens it first is the admin):"
	echo "            $base/invite/$signin"
elif [ "$no_users" = false ]; then
	echo "  Sign in   with your account (the install token: sudo cat $ETC/flotila-token)"
else
	echo "  Sign in   with the install token: sudo cat $ETC/flotila-token"
	echo "            the Setup page then creates your admin account (with two-factor sign-in)"
fi
echo "  CLI       flotila login https://${DOMAIN:-<domain>}"
[ "$ACME_STAGING" != true ] || echo "  Note      Let's Encrypt STAGING: browsers will not trust the certificates (--acme-production to switch)."
echo
echo "Health (flotila doctor):"
if [ -n "$health" ]; then
	printf '%s' "$health" | jq -r --arg single "$SINGLE" '.checks[] | select(.status != "ok") |
		"  \(.status | ascii_upcase)  \(.title): \(.finding)" +
		(if $single == "1" and .status == "warn" and (.id == "raft" or .id == "edge") then " (expected with one server)"
		 elif (.hint // "") != "" then "\n        -> \(.hint)" else "" end)'
	printf '%s' "$health" | jq -r '"  \(.counts.ok) ok, \(.counts.warn) warning(s), \(.counts.fail) failure(s); some settle in a few minutes (certificates, metrics): flotila doctor, or the Health card on the Cluster page"'
else
	echo "  not available yet (flotila is still starting: nomad job status flotila); later: flotila doctor"
fi
echo
echo "Still to set up:"
todo=''
if [ -z "$backups" ]; then
	todo=1
	no_backups_box
fi
if [ -n "$health" ] && printf '%s' "$health" | jq -e '.checks[] | select(.id == "registry") | .finding | startswith("no build registry")' >/dev/null; then
	todo=1
	if registry_on; then
		echo "  - Git builds: a build registry (Components page -> Build registry)"
	else
		echo "  - Git builds: no build registry (--no-registry): run this again with --registry, or Components page -> Build registry"
	fi
fi
if [ -n "$health" ] && printf '%s' "$health" | jq -e '.checks[] | select(.id == "apps_domain") | .finding | startswith("not set")' >/dev/null; then
	todo=1
	echo "  - Apps domain: run this again with --apps-domain apps.example.com (or the Edge page), so web apps get a URL without DNS work"
fi
if [ "$channels" = 0 ]; then
	todo=1
	echo "  - Alerts: a notification channel (Notifications page: email, Slack, ...), or nobody hears of a failure"
fi
[ -n "$todo" ] || echo "  nothing: backups, builds and alerts are configured"
[ -z "$backups" ] || echo "  (backups: $(printf '%s' "$backups" | sed 's#://[^/]*@#://***@#'))"
[ -z "$generated" ] || echo "  A new backup repository password was generated: copy $ETC/backup.env off this cluster (a restore needs it)."
[ -z "$SNAPSHOT_RECIPIENT" ] || echo "  (Raft snapshots encrypted to $SNAPSHOT_RECIPIENT)"
if [ -n "$snapkey" ]; then
	echo
	snapshot_key_box "$snapkey"
else
	for f in "$ETC"/snapshot-key-*.txt; do
		[ -f "$f" ] || continue
		echo "  The snapshot key $f is still on this node: keep a copy outside the cluster, then delete it here."
	done
fi
if [ -n "${restored:-}" ]; then
	echo
	echo "Restored from the snapshot. Database (and app volume) data lived on the old"
	echo "nodes: save each database again and restore its latest backup (docs: Disaster"
	echo "recovery). Certificates are issued anew."
fi
echo
echo "Nomad management token: $ETC/nomad-management.token"
echo "  export NOMAD_TOKEN=\$(sudo cat $ETC/nomad-management.token)"
[ "$CACL" != 1 ] || echo "Consul management token: $ETC/consul-management.token (CONSUL_HTTP_TOKEN)"
[ "$TLS" != 1 ] || echo "  (Nomad API: https://127.0.0.1:4646 with the CA $TLSD/nomad-ca.pem; login shells here set NOMAD_ADDR/NOMAD_CACERT)"
echo
if [ "$SINGLE" = 1 ]; then
	# No join settings: nothing outside this host reaches Nomad here.
	echo "One server: Nomad and Consul listen on $SINGLE_IP ($SINGLE_IFACE), only this host reaches them."
	echo "To add nodes later: give it a private network (provider's or WireGuard), run this again"
	echo "with --private-ip <its address there>, then --join-command."
	exit 0
fi
[ "$TLS" != 1 ] || autoscale_join
echo "Add a node (servers until there are 3, then clients; token valid 24 h,"
echo "a new one: the same curl | sudo sh -s -- --join-command):"
echo
print_join
echo
# Raft needs a majority: 1 server has none to spare, 2 stop when either
# fails, 3 survive one failure.
servers=$(ncurl /v1/status/peers | jq length 2>/dev/null) || servers=''
case $servers in
1) echo "One server so far: when it fails, it takes the cluster with it. Add two more machines to survive a failure." ;;
2) echo "Two servers so far: when either fails, nothing can be changed. Add one more machine to survive a failure." ;;
esac
