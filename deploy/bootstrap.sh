#!/bin/sh
# flotila bootstrap: a bare Debian 12/13 or Ubuntu 22.04/24.04 server (amd64,
# arm64) -> Docker + Nomad + Consul (+ flotila on the first node).
#
#   curl -fsSL https://raw.githubusercontent.com/pipozzz/flotila/main/deploy/bootstrap.sh \
#     | sudo sh -s -- --domain admin.example.com --email ops@example.com
#
# The first run prints the command that adds the next node. Run it again with
# the same (or no) flags at any time: it only changes what differs. State and
# secrets: /etc/flotila (root only).
set -eu

REPO=${FLOTILA_REPO:-pipozzz/flotila}
ETC=/etc/flotila
STATE=$ETC/node.env
NOMAD_DATA=/opt/nomad/data

usage() {
	cat <<'EOF'
Usage: bootstrap.sh [flags]

First node (Nomad + Consul server, flotila, edge):
  --domain HOST          admin UI host, routed by the edge (TLS via Let's Encrypt)
  --email ADDR           ACME contact
  --version VER          flotila release (image tag), default: latest release
Next nodes (the first run prints this command):
  --join IP              private IP of a server
  --keys NOMAD:CONSUL    gossip keys
  --intro-token JWT      Nomad client introduction token
  --server | --client    role (default: server while there are fewer than 3)
Any node:
  --private-ip IP        address for Nomad, Consul and task ports (default:
                         the only private / VPN address on this host)
  --allow-public         allow --private-ip to be a public address (unsafe)
  --no-edge | --edge     run the edge (Caddy on public 80/443) here; default: yes
  --cpu-total-compute N  CPU MHz, when Nomad cannot detect it
On a server:
  --join-command         print a join command with a fresh token and exit
Development:
  --image REF --edge-image REF   images instead of ghcr.io/pipozzz/...:<version>
  --src DIR                      repo checkout instead of the release tarball
EOF
}

die() { echo "bootstrap: $*" >&2; exit 1; }
log() { echo "==> $*"; }
warn() { echo "warning: $*" >&2; }

# value VAR FLAG ARG: checks that ARG exists and is not another flag
value() {
	case ${3:-} in "" | --*) die "$2 needs a value" ;; esac
	eval "$1=\$3"
}

O_DOMAIN='' O_EMAIL='' O_VERSION='' O_PRIV='' O_JOIN='' O_ROLE='' O_KEYS='' O_INTRO='' O_IMAGE='' O_EDGE_IMAGE='' O_SRC='' O_CPU=''
O_NOEDGE='' O_PUBLIC='' JOIN_CMD_ONLY=''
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
	--image) value O_IMAGE "$a" "$@"; shift ;;
	--edge-image) value O_EDGE_IMAGE "$a" "$@"; shift ;;
	--src) value O_SRC "$a" "$@"; shift ;;
	--cpu-total-compute) value O_CPU "$a" "$@"; shift ;;
	--server) O_ROLE=server ;;
	--client) O_ROLE=client ;;
	--no-edge) O_NOEDGE=1 ;;
	--edge) O_NOEDGE=0 ;;
	--allow-public) O_PUBLIC=1 ;;
	--join-command) JOIN_CMD_ONLY=1 ;;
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
check --keys "$O_KEYS" '[A-Za-z0-9+/_=-]+:[A-Za-z0-9+/_=-]+'
check --intro-token "$O_INTRO" '[A-Za-z0-9._-]+'
check --image "$O_IMAGE" '[A-Za-z0-9._:/@-]+'
check --edge-image "$O_EDGE_IMAGE" '[A-Za-z0-9._:/@-]+'
check --src "$O_SRC" '/[A-Za-z0-9._/-]*'
check --cpu-total-compute "$O_CPU" '[0-9]+'

[ "$(id -u)" = 0 ] || die "run as root (sudo sh -s -- ...)"

# --- state -------------------------------------------------------------------
# node.env: KEY='value' lines; flags override, everything else is kept.
MODE='' ROLE='' PRIV='' IFACE='' JOIN='' SERVERS='' EDGE='' NOMAD_KEY='' CONSUL_KEY='' DOMAIN='' EMAIL='' VERSION='' IMAGE='' EDGE_IMAGE='' SRC='' CPU=''
if [ -f "$STATE" ]; then
	# shellcheck disable=SC1090
	. "$STATE"
fi

save_state() {
	umask 077
	mkdir -p "$ETC"
	{
		for k in MODE ROLE PRIV IFACE JOIN SERVERS EDGE NOMAD_KEY CONSUL_KEY DOMAIN EMAIL VERSION IMAGE EDGE_IMAGE SRC CPU; do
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

detect_ip() {
	if [ -n "$O_PRIV" ]; then
		PRIV=$O_PRIV
	elif [ -z "$PRIV" ]; then
		c=$(addresses | while read -r ifc a; do
			if is_private "$a" || is_vpn "$ifc"; then echo "$a ($ifc)"; fi
		done)
		case $(printf '%s' "$c" | grep -c .) in
		1) PRIV=${c%% *} ;;
		0) die "no private address found (RFC 1918, 100.64/10 or VPN). Nomad and Consul
must not listen on a public address: set up a private network or WireGuard, or
pass --private-ip (with --allow-public if it is public, firewall it yourself)." ;;
		*) die "several private addresses, pick one with --private-ip:
$c" ;;
		esac
	fi
	IFACE=$(addresses | while read -r ifc a; do [ "$a" = "$PRIV" ] && echo "$ifc" && break; done)
	[ -n "$IFACE" ] || die "$PRIV is not an address of this host"
	if ! is_private "$PRIV" && ! is_vpn "$IFACE" && [ -z "$O_PUBLIC" ]; then
		die "$PRIV is public: Nomad and Consul would be reachable from the internet.
Use a private address, or --allow-public if a firewall protects it."
	fi
	n=$(ip -o -4 addr show dev "$IFACE" scope global | grep -c .)
	[ "$n" -le 1 ] || warn "$IFACE has $n IPv4 addresses; Nomad may publish task ports on any of them. A dedicated private interface is safer."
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

nomad_up() { curl -sf http://127.0.0.1:4646/v1/status/leader | grep -q ':'; }
consul_up() { curl -sf http://127.0.0.1:8500/v1/status/leader | grep -q ':'; }

token() { cat "$ETC/nomad-management.token"; }

# --- join command (on a server) ----------------------------------------------
print_join() {
	intro=$(NOMAD_TOKEN=$(token) nomad node intro create -ttl 24h -t '{{.JWT}}') ||
		die "could not create an introduction token"
	ref=main
	case $VERSION in "" | custom) ;; *) ref=v$VERSION ;; esac
	cat <<EOF
curl -fsSL https://raw.githubusercontent.com/$REPO/$ref/deploy/bootstrap.sh | sudo sh -s -- \\
  --join $PRIV --keys '$NOMAD_KEY:$CONSUL_KEY' \\
  --intro-token '$intro'
EOF
}

if [ -n "$JOIN_CMD_ONLY" ]; then
	[ "$ROLE" = server ] && [ -f "$ETC/nomad-management.token" ] ||
		die "--join-command runs on the first node (needs $ETC/nomad-management.token)"
	print_join
	exit 0
fi

# --- mode --------------------------------------------------------------------
if [ -n "$O_JOIN" ]; then
	[ "$MODE" != init ] || die "this node is the first node of its cluster, it cannot --join another"
	MODE="join"
	JOIN=$O_JOIN
	[ -n "$O_KEYS" ] || [ -n "$NOMAD_KEY" ] || die "--join needs --keys (printed by the first node)"
	[ -n "$O_INTRO" ] || [ -n "$NOMAD_KEY" ] || die "--join needs --intro-token (printed by the first node)"
elif [ -z "$MODE" ]; then
	MODE=init
fi
[ "$MODE" = join ] || [ -z "$O_ROLE" ] || die "--server/--client go with --join"
if [ -n "$O_KEYS" ]; then
	NOMAD_KEY=${O_KEYS%%:*}
	CONSUL_KEY=${O_KEYS#*:}
fi
case $O_NOEDGE in 1) EDGE=false ;; 0) EDGE=true ;; *) [ -n "$EDGE" ] || EDGE=true ;; esac
[ -z "$O_DOMAIN" ] || DOMAIN=$O_DOMAIN
[ -z "$O_EMAIL" ] || EMAIL=$O_EMAIL
[ -z "$O_CPU" ] || CPU=$O_CPU
if [ "$MODE" = join ] && { [ -n "$O_DOMAIN" ] || [ -n "$O_EMAIL" ] || [ -n "$O_VERSION" ]; }; then
	die "--domain, --email and --version are for the first node"
fi

# --- OS ----------------------------------------------------------------------
[ -r /etc/os-release ] || die "no /etc/os-release"
# A subshell: os-release sets VERSION, which is ours.
# shellcheck disable=SC1091
DIST=$(. /etc/os-release && echo "$ID")
# shellcheck disable=SC1091
CODENAME=$(. /etc/os-release && echo "${VERSION_CODENAME:-}")
case "$DIST:$CODENAME" in
debian:bookworm | debian:trixie | ubuntu:jammy | ubuntu:noble) ;;
debian:* | ubuntu:*) warn "untested release $DIST ${CODENAME:-?}, continuing" ;;
*) die "unsupported OS: $DIST (Debian 12/13 or Ubuntu 22.04/24.04)" ;;
esac
ARCH=$(dpkg --print-architecture)
case $ARCH in amd64 | arm64) ;; *) die "unsupported architecture: $ARCH" ;; esac

detect_ip
log "private address $PRIV ($IFACE), mode $MODE"

# --- packages ----------------------------------------------------------------
export DEBIAN_FRONTEND=noninteractive
apt_updated=
apt_install() {
	[ -n "$apt_updated" ] || { apt-get update -qq; apt_updated=1; }
	apt-get install -y -qq --no-install-recommends "$@" >/dev/null
}
missing=
for p in ca-certificates curl jq iproute2; do dpkg -s "$p" >/dev/null 2>&1 || missing="$missing $p"; done
# shellcheck disable=SC2086
[ -z "$missing" ] || { log "installing$missing"; apt_install $missing; }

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
	apt_install nomad consul
	# Upgrade on purpose (one server at a time), not with the next apt upgrade.
	apt-mark hold nomad consul >/dev/null
fi
systemctl enable -q --now docker

# --- secrets and role --------------------------------------------------------
if [ "$MODE" = init ]; then
	ROLE=server
	[ -n "$NOMAD_KEY" ] || NOMAD_KEY=$(nomad operator gossip keyring generate)
	[ -n "$CONSUL_KEY" ] || CONSUL_KEY=$(consul keygen)
elif [ -z "$ROLE" ]; then
	# First join: become a server while the cluster has fewer than 3.
	peers=$(curl -sf --max-time 10 "http://$JOIN:4646/v1/status/peers") ||
		die "cannot reach Nomad at $JOIN:4646 (private network, firewall?)"
	SERVERS=$(printf '%s' "$peers" | jq -r '.[] | sub(":[0-9]+$"; "")' | tr '\n' ' ')
	if [ -n "$O_ROLE" ]; then
		ROLE=$O_ROLE
	elif [ "$(printf '%s' "$peers" | jq length)" -lt 3 ]; then
		ROLE=server
	else
		ROLE=client
	fi
fi
[ -z "$SERVERS" ] || case " $SERVERS " in *" $JOIN "*) ;; *) SERVERS="$JOIN $SERVERS" ;; esac
[ "$MODE" = init ] || [ -n "$SERVERS" ] || SERVERS=$JOIN
save_state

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
} >"$tmp"
consul_changed=
install_file "$tmp" /etc/consul.d/consul.hcl 0640 root:consul && consul_changed=1
rm -f /etc/consul.d/consul.hcl.dpkg-dist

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
EOF
	# shellcheck disable=SC2046
	[ "$ROLE" = server ] || cat <<EOF
  server_join {
    retry_join = [$(hcl_list $(for s in $SERVERS; do echo "$s:4647"; done))]
  }
EOF
	[ -z "$CPU" ] || echo "  cpu_total_compute = $CPU"
	[ "$EDGE" != true ] || cat <<'EOF'
  meta {
    flotila_edge = "true"
  }
EOF
	cat <<'EOF'
}

plugin "docker" {
  config {
    # host-path volume backups
    volumes {
      enabled = true
    }
  }
}

# Per-allocation CPU/memory for flotila's metrics.
telemetry {
  publish_allocation_metrics = true
}
EOF
} >"$tmp"
nomad_changed=
install_file "$tmp" /etc/nomad.d/nomad.hcl 0600 root:root && nomad_changed=1

mkdir -p /etc/systemd/system/nomad.service.d
tmp=$(mktemp)
cat >"$tmp" <<'EOF'
[Unit]
Wants=consul.service docker.service
After=consul.service docker.service
EOF
install_file "$tmp" /etc/systemd/system/nomad.service.d/flotila.conf 0644 && { systemctl daemon-reload; nomad_changed=1; }

if [ -n "$O_INTRO" ]; then
	mkdir -p "$NOMAD_DATA/client"
	chmod 0700 "$NOMAD_DATA"
	(umask 077; printf '%s' "$O_INTRO" >"$NOMAD_DATA/client/intro_token.jwt")
	nomad_changed=1
fi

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
			die "the servers did not accept this node: expired or wrong --intro-token?
Get a new join command on the first node (--join-command) and run it here."
		}
		log "Nomad client registered"
	fi
	echo
	echo "Joined $JOIN as $ROLE ($PRIV)$([ "$EDGE" = true ] && echo ', edge: serves 80/443')."
	[ "$ROLE" != server ] || echo "Check on the first node: nomad server members (NOMAD_TOKEN from $ETC/nomad-management.token)"
	exit 0
fi

# --- init: ACL, own client, flotila ------------------------------------------
export NOMAD_ADDR=http://127.0.0.1:4646 NOMAD_CLI_SHOW_HINTS=0
if [ ! -s "$ETC/nomad-management.token" ]; then
	log "bootstrapping Nomad ACL"
	out=$(nomad acl bootstrap -json) ||
		die "nomad acl bootstrap failed. If ACLs were bootstrapped before, put the management token in $ETC/nomad-management.token"
	(umask 077; printf '%s\n' "$out" | jq -r .SecretID >"$ETC/nomad-management.token")
fi
NOMAD_TOKEN=$(token)
export NOMAD_TOKEN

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
save_state

if [ ! -s "$ETC/flotila-token" ]; then
	(umask 077; head -c 32 /dev/urandom | base64 | tr -d '\n=+/' >"$ETC/flotila-token")
fi

log "installing flotila ($IMAGE)"
# NOMAD_ADDR reaches the snapshot job (in a container) too: the private address.
NOMAD_ADDR=http://$PRIV:4646 FLOTILA_IMAGE=$IMAGE EDGE_IMAGE=$EDGE_IMAGE \
	FLOTILA_TOKEN=$(cat "$ETC/flotila-token") FLOTILA_DOMAIN=$DOMAIN ACME_EMAIL=$EMAIL \
	sh "$SRC/deploy/install.sh" >/dev/null

flotila_up() { [ "$(curl -sf 'http://127.0.0.1:8500/v1/health/service/flotila?passing' | jq length)" -gt 0 ]; }
log "waiting for flotila (pulls images)"
wait_for 600 "flotila to pass its health check" flotila_up ||
	warn "flotila is not healthy yet: nomad job status flotila"

pub=$(ip -o -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
[ -z "$pub" ] || ! is_private "$pub" || pub=''
echo
echo "flotila is installed (Nomad $(nomad version | sed -n '1s/Nomad v//p'), Consul $(consul version | sed -n '1s/Consul v//p'))."
echo
echo "Sign in with the token in $ETC/flotila-token (sudo cat $ETC/flotila-token),"
echo "then add users under Users."
if [ -n "$DOMAIN" ]; then
	echo "  https://$DOMAIN  (DNS: $DOMAIN -> this node's public address${pub:+, $pub}; ports 80 and 443 open)"
else
	addr=$(curl -sf http://127.0.0.1:8500/v1/catalog/service/flotila | jq -r '.[0] | "\(.ServiceAddress):\(.ServicePort)"')
	echo "No --domain: the UI is reachable over the private network only, e.g."
	echo "  ssh -L 8080:$addr root@<this server>   then http://localhost:8080"
fi
echo
echo "Nomad management token: $ETC/nomad-management.token"
echo "  export NOMAD_TOKEN=\$(sudo cat $ETC/nomad-management.token)"
echo
echo "Add a node (servers until there are 3, then clients; token valid 24 h,"
echo "a new one: the same curl | sudo sh -s -- --join-command):"
echo
print_join
echo
echo "With 2 servers, losing either stops changes: add the third soon."
