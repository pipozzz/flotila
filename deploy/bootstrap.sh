#!/bin/sh
# flotila bootstrap: a bare Debian 12/13 or Ubuntu 22.04/24.04 server (amd64,
# arm64) -> Docker + Nomad + Consul (+ flotila on the first node).
#
#   curl -fsSL https://flotila.dev/bootstrap.sh \
#     | sudo sh -s -- --domain admin.example.com --email ops@example.com
#
# The first run prints the command that adds the next node. Run it again with
# the same (or no) flags at any time: it only changes what differs. State and
# secrets: /etc/flotila (root only).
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

First node (Nomad + Consul server, flotila, edge):
  --domain HOST          admin UI host, routed by the edge (TLS via Let's Encrypt)
  --email ADDR           ACME contact
  --acme-staging         Let's Encrypt staging CA (tests: no rate limits,
                         untrusted certificates); --acme-production undoes it
  --version VER          flotila release (image tag), default: latest release
Next nodes (the first run prints this command):
  --join IP              private IP of a server
  --join-token TOKEN     Nomad ACL token that reads the join bundle (24 h)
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
  --floating-ip IP|none  a Hetzner floating IPv4 the edge entry may move to
                         this edge node: configured on the public interface
                         (give it to every edge node; "none" removes it)
  --cpu-total-compute N  CPU MHz, when Nomad cannot detect it
Disaster recovery (a new first node, same flags as the lost cluster's):
  --restore FILE|latest  load a Nomad snapshot (the hourly backup) into the
                         new cluster: every app, database record, secret and
                         setting; "latest" fetches it from RESTIC_REPOSITORY
On a server:
  --join-command         print a join command with a fresh token and exit
                         (with --node-pool NAME: for a client of that pool)
Backups (first node; Nomad Raft snapshots to restic every hour): set
  RESTIC_REPOSITORY RESTIC_PASSWORD [AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY]
  in the environment (sudo env ... sh -s --) or in /etc/flotila/backup.env.
Development:
  --image REF --edge-image REF   images instead of ghcr.io/pipozzz/...:<version>
  --src DIR                      repo checkout instead of the release tarball
  NOMAD_VERSION, CONSUL_VERSION  other package versions (first install only)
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
O_NOEDGE='' O_PUBLIC='' O_PUBLIC_IP='' O_RESTORE='' JOIN_CMD_ONLY='' O_JTOKEN='' O_PIN='' O_TRUSTED='' O_FIREWALL='' O_STAGING='' O_POOL='' O_FIP=''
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
	--allow-public) O_PUBLIC=1 ;;
	--public-ip) value O_PUBLIC_IP "$a" "$@"; shift ;;
	--floating-ip) value O_FIP "$a" "$@"; shift ;;
	--join-command) JOIN_CMD_ONLY=1 ;;
	--restore) value O_RESTORE "$a" "$@"; shift ;;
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
check --floating-ip "$O_FIP" "$IPV4|none"
check --keys "$O_KEYS" '[A-Za-z0-9+/_=-]+:[A-Za-z0-9+/_=-]+'
check --intro-token "$O_INTRO" '[A-Za-z0-9._-]+'
check --join-token "$O_JTOKEN" '[0-9a-f-]{36}'
check --pin "$O_PIN" 'sha256//[A-Za-z0-9+/]{43}='
check --trusted "$O_TRUSTED" "$IPV4/[0-9]{1,2}(,$IPV4/[0-9]{1,2})*"
check --image "$O_IMAGE" '[A-Za-z0-9._:/@-]+'
check --edge-image "$O_EDGE_IMAGE" '[A-Za-z0-9._:/@-]+'
check --src "$O_SRC" '/[A-Za-z0-9._/-]*'
check --cpu-total-compute "$O_CPU" '[0-9]+'
check --node-pool "$O_POOL" '[A-Za-z0-9_-]{1,128}'
check --restore "$O_RESTORE" '/[A-Za-z0-9._/-]+|latest'

[ "$(id -u)" = 0 ] || die "run as root (sudo sh -s -- ...)"

# --- state -------------------------------------------------------------------
# node.env: KEY='value' lines; flags override, everything else is kept.
MODE='' ROLE='' PRIV='' IFACE='' JOIN='' SERVERS='' EDGE='' NOMAD_KEY='' CONSUL_KEY='' DOMAIN='' EMAIL='' VERSION='' IMAGE='' EDGE_IMAGE='' SRC='' CPU=''
TLS='' FIREWALL='' TRUSTED='' ACME_STAGING='' PUBLIC='' CACL='' CONSUL_AGENT_TOKEN='' NODE_POOL='' PUBLIC_IP='' FLOATING_IP=''
FRESH=1
if [ -f "$STATE" ]; then
	FRESH=''
	# shellcheck disable=SC1090
	. "$STATE"
fi

save_state() {
	umask 077
	mkdir -p "$ETC"
	{
		for k in MODE ROLE PRIV IFACE JOIN SERVERS EDGE NOMAD_KEY CONSUL_KEY DOMAIN EMAIL VERSION IMAGE EDGE_IMAGE SRC CPU TLS FIREWALL TRUSTED ACME_STAGING PUBLIC CACL CONSUL_AGENT_TOKEN NODE_POOL PUBLIC_IP FLOATING_IP; do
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
	[ -z "$O_PUBLIC" ] || PUBLIC=1
	if ! is_private "$PRIV" && ! is_vpn "$IFACE" && [ -z "$PUBLIC" ]; then
		die "$PRIV is public: Nomad and Consul would be reachable from the internet.
Use a private address, or --allow-public if a firewall protects it."
	fi
	n=$(ip -o -4 addr show dev "$IFACE" scope global | grep -v " ${O_FIP:-${FLOATING_IP:-none}}/32 " | grep -c .)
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
# Clients (--client) read bootstrap/join-client: no server certificates. Cluster
# autoscaling (flotila) joins nodes with a token that never expires and can read
# only that bundle (no introduction token: flotila makes one per node); it is
# kept in flotila/cluster/join with the pin. Join commands also read the 24 h
# introduction token in bootstrap/join-intro.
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
  }
}'
agent_token_ensure() { # needs NOMAD_TOKEN (management); sets AGENT_TOKEN
	f=$(mktemp)
	printf '%s\n' "$AGENT_POLICY" >"$f"
	nomad acl policy apply -description "flotila node agents: upgrade operations" flotila-agent "$f" >/dev/null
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
  --intro-token '$intro'
EOF
		return
	fi
	agent_token_ensure
	jq -n --arg nomad_key "$NOMAD_KEY" --arg consul_key "$CONSUL_KEY" --arg intro_token "$intro" \
		--arg consul_agent_token "$CONSUL_AGENT_TOKEN" --arg agent_token "$AGENT_TOKEN" \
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
		--arg consul_agent_token "$CONSUL_AGENT_TOKEN" --arg agent_token "$AGENT_TOKEN" \
		--rawfile nomad_ca "$TLSD/nomad-ca.pem" \
		--rawfile nomad_client_cert "$TLSD/nomad-client.pem" --rawfile nomad_client_key "$TLSD/nomad-client-key.pem" \
		--rawfile consul_ca "$TLSD/consul-ca.pem" \
		'{Items: $ARGS.named}' | ncurl /v1/var/bootstrap/join-client -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
		die "could not store the client join bundle"
}

# What flotila's cluster autoscaling needs to join a node: a token that reads
# the client bundle (kept while it still works), the pin, and the script ref.
autoscale_join() {
	nomad_env
	NOMAD_TOKEN=$(token)
	export NOMAD_TOKEN
	put_client_bundle
	f=$(mktemp)
	printf '%s\n' "$CLIENT_JOIN_POLICY" >"$f"
	nomad acl policy apply -description "bootstrap.sh: read the client join bundle" flotila-join-client "$f" >/dev/null
	rm -f "$f"
	jt=$(ncurl /v1/var/flotila/cluster/join -H "X-Nomad-Token: $NOMAD_TOKEN" | jq -r '.Items.join_token // empty') || jt=''
	if [ -z "$jt" ] || ! ncurl /v1/acl/token/self -H "X-Nomad-Token: $jt" >/dev/null; then
		jt=$(nomad acl token create -name "flotila cluster autoscaling" -policy flotila-join-client -json | jq -r .SecretID) ||
			die "could not create the autoscaling join token"
	fi
	url=$(script_url)
	jq -n --arg join_token "$jt" --arg pin "$(pubkey_pin "$TLSD/nomad-server.pem")" \
		--arg script "$url" \
		'{Items: $ARGS.named}' | ncurl /v1/var/flotila/cluster/join -X PUT -H "X-Nomad-Token: $NOMAD_TOKEN" --data-binary @- >/dev/null ||
		die "could not store the autoscaling join settings"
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
[ -z "$O_POOL" ] || [ "$O_ROLE" = client ] || [ "$ROLE" = client ] || die "--node-pool needs --client"
[ -z "$O_POOL" ] || NODE_POOL=$O_POOL
[ "$MODE" = join ] || [ -z "$O_JTOKEN$O_PIN" ] || die "--join-token and --pin go with --join"
[ "$MODE" = init ] || [ -z "$O_RESTORE" ] || die "--restore runs on the first node of a new cluster"
[ -z "$O_RESTORE" ] || [ "$O_RESTORE" = latest ] || [ -s "$O_RESTORE" ] || die "--restore: no such file: $O_RESTORE"
# A new cluster gets TLS; one bootstrapped by an older bootstrap.sh keeps
# running without it (turning it on needs every node at once).
if [ "$MODE" = init ] && [ -n "$FRESH" ]; then TLS=1 CACL=1; fi
if [ -n "$O_KEYS" ]; then
	NOMAD_KEY=${O_KEYS%%:*}
	CONSUL_KEY=${O_KEYS#*:}
fi
case $O_NOEDGE in 1) EDGE=false ;; 0) EDGE=true ;; *) [ -n "$EDGE" ] || EDGE=true ;; esac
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
debian:bookworm | debian:trixie | ubuntu:jammy | ubuntu:noble) ;;
debian:* | ubuntu:*) warn "untested release $DIST ${CODENAME:-?}, continuing" ;;
*) die "unsupported OS: $DIST (Debian 12/13 or Ubuntu 22.04/24.04)" ;;
esac
ARCH=$(dpkg --print-architecture)
case $ARCH in amd64 | arm64) ;; *) die "unsupported architecture: $ARCH" ;; esac

detect_ip
# Edge DNS lists edge nodes by this address: --public-ip, else the source
# address of the default route when it is public (NAT: pass --public-ip).
[ -z "$O_PUBLIC_IP" ] || PUBLIC_IP=$O_PUBLIC_IP
if [ -z "$PUBLIC_IP" ]; then
	PUBLIC_IP=$(ip -o -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
	[ -z "$PUBLIC_IP" ] || ! is_private "$PUBLIC_IP" || PUBLIC_IP=''
fi
log "private address $PRIV ($IFACE), mode $MODE"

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
			nomad tls cert create -server -region global -days 3650 >/dev/null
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
	[ -z "$NODE_POOL" ] || echo "  node_pool = \"$NODE_POOL\""
	if [ "$EDGE" = true ]; then
		echo '  meta {'
		echo '    flotila_edge = "true"'
		[ -z "$PUBLIC_IP" ] || echo "    flotila_public_ip = \"$PUBLIC_IP\""
		echo '  }'
	fi
	cat <<'EOF'
}

plugin "docker" {
  config {
    # host-path volume backups; the log collector reads the Docker socket
    volumes {
      enabled = true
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
	# Edge: HTTP(S) and the range of TCP services (a service's tcp_port).
	[ "$EDGE" != true ] || open="$open 80 443 10000:10999"
	tmp=$(mktemp)
	{
		echo "# Written by flotila bootstrap.sh; re-run it to change."
		echo "OPEN_TCP='$open'"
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

# --- floating IP ---------------------------------------------------------------
# The edge entry (System page) moves a Hetzner floating IP to a healthy edge
# node; the node must answer for it, so every edge node has it on its public
# interface (traffic reaches only the one Hetzner routes it to).
case $O_FIP in none) FLOATING_IP='' ;; ?*) FLOATING_IP=$O_FIP ;; esac
[ -z "$FLOATING_IP" ] || [ "$EDGE" = true ] || warn "--floating-ip on a node without the edge: it never gets the address's traffic"
FIP_UNIT=/etc/systemd/system/flotila-floating-ip.service
if [ -n "$FLOATING_IP" ]; then
	pub=$(ip -o -4 route show default 2>/dev/null | sed -n 's/.* dev \([^ ]*\).*/\1/p' | head -n1)
	[ -n "$pub" ] || die "--floating-ip: no default route to find the public interface"
	tmp=$(mktemp)
	cat >"$tmp" <<EOF
[Unit]
Description=flotila floating IP $FLOATING_IP on $pub
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/sh -c 'ip addr replace $FLOATING_IP/32 dev $pub'
ExecStop=/bin/sh -c 'ip addr del $FLOATING_IP/32 dev $pub || true'

[Install]
WantedBy=multi-user.target
EOF
	if install_file "$tmp" $FIP_UNIT 0644; then
		systemctl stop flotila-floating-ip 2>/dev/null || true # the old address goes
		systemctl daemon-reload
	fi
	systemctl enable -q flotila-floating-ip
	systemctl start flotila-floating-ip
	log "floating IP $FLOATING_IP on $pub"
elif [ -f $FIP_UNIT ]; then
	log "removing the floating IP"
	systemctl disable -q --now flotila-floating-ip || true
	rm -f $FIP_UNIT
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
# flotila/cluster/agents/<node id>. Only two operations exist:
#   hashicorp  install these Nomad/Consul package versions, restart them
#   flotila    run bootstrap.sh of a flotila release (--version on the
#              first node), from the release on GitHub
# Versions must be x.y.z. FLOTILA_AGENT_SCRIPT/FLOTILA_AGENT_ARGS in
# /etc/flotila/agent.env override the script and add options (tests).
set -u
AGENT_VERSION=1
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

# report STATE MESSAGE: kept until stored (Nomad may be restarting)
report() {
	printf '%s\n%s\n%s\n%s\n' "$OP" "$KIND" "$1" "$2" >"$LIB/state"
	echo "op ${OP:-none}: $1${2:+: $2}"
	i=0
	until jq -n --arg op "$OP" --arg kind "$KIND" --arg state "$1" --arg message "$2" \
		--arg nomad "$(pkgver nomad)" --arg consul "$(pkgver consul)" --arg agent "$AGENT_VERSION" \
		--arg mode "$MODE" --arg time "$(date -u +%Y-%m-%dT%H:%M:%SZ)" '{Items: $ARGS.named}' |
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

ID=''
until ID=$(cat "$NOMAD_DATA/client/client-id" 2>/dev/null) && [ -n "$ID" ]; do sleep 5; done
if [ -f "$LIB/state" ]; then
	{ read -r OP; read -r KIND; read -r st; read -r msg; } <"$LIB/state"
	report "$st" "$msg" || true
else
	report idle '' || true
fi
while :; do
	# shellcheck disable=SC1091
	. /etc/flotila/agent.env # bootstrap.sh may have changed it
	if DOC=$(api "/v1/var/flotila/cluster/ops/$ID" 2>/dev/null); then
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
	sleep 15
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
Description=flotila node agent (upgrades)
After=network-online.target nomad.service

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
	elif [ -n "$changed" ] || ! systemctl is-active -q flotila-agent; then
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
		(umask 077; docker run --rm --network host -e RESTIC_REPOSITORY -e RESTIC_PASSWORD -e AWS_ACCESS_KEY_ID -e AWS_SECRET_ACCESS_KEY \
			restic/restic:0.17.3 dump --host flotila --tag nomad-snapshot latest /alloc/data/nomad.snap >"$snap") ||
			die "could not fetch the snapshot"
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
	restored=1
fi

if [ ! -s "$ETC/flotila-token" ]; then
	(umask 077; head -c 32 /dev/urandom | base64 | tr -d '\n=+/' >"$ETC/flotila-token")
fi

# Backups: Raft snapshots of Nomad (all flotila state) to restic, hourly.
# Settings from the environment are kept in backup.env for later runs.
if [ -n "${RESTIC_REPOSITORY:-}" ]; then
	[ -n "${RESTIC_PASSWORD:-}" ] || die "RESTIC_REPOSITORY needs RESTIC_PASSWORD"
	(
		umask 077
		for k in RESTIC_REPOSITORY RESTIC_PASSWORD AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY; do
			eval "v=\${$k:-}"
			# shellcheck disable=SC2154
			[ -z "$v" ] || printf "%s='%s'\n" "$k" "$(printf '%s' "$v" | sed "s/'/'\\\\''/g")"
		done >"$ETC/backup.env"
	)
elif [ -f "$ETC/backup.env" ]; then
	# shellcheck disable=SC1091
	. "$ETC/backup.env"
fi
if [ -n "${RESTIC_REPOSITORY:-}" ] && [ "$TLS" = 1 ] && ! grep -q SNAPSHOT_NOMAD_ADDR "$SRC/deploy/install.sh"; then
	die "backups on a TLS cluster need flotila v0.2.0 or newer (--version)"
fi
if [ -n "${RESTIC_REPOSITORY:-}" ]; then
	export RESTIC_REPOSITORY RESTIC_PASSWORD AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
	backups="Raft snapshots hourly to $RESTIC_REPOSITORY"
else
	unset RESTIC_REPOSITORY
	backups=''
fi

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
EDGE_CONSUL_TOKEN=${EDGE_CONSUL_TOKEN:-} SNAPSHOT_NOMAD_ADDR=$snap FLOTILA_IMAGE=$IMAGE EDGE_IMAGE=$EDGE_IMAGE \
	FLOTILA_TOKEN=$(cat "$ETC/flotila-token") FLOTILA_DOMAIN=$DOMAIN ACME_EMAIL=$EMAIL ACME_CA=$acme_ca \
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
[ "$CACL" != 1 ] || echo "Consul management token: $ETC/consul-management.token (CONSUL_HTTP_TOKEN)"
[ "$TLS" != 1 ] || echo "  (Nomad API: https://127.0.0.1:4646 with the CA $TLSD/nomad-ca.pem; login shells here set NOMAD_ADDR/NOMAD_CACERT)"
[ "$ACME_STAGING" != true ] || echo "Let's Encrypt STAGING: browsers will not trust the certificates (--acme-production to switch)."
echo
if [ -n "$backups" ]; then
	echo "Backups: $backups."
else
	echo "No backups: set RESTIC_REPOSITORY and RESTIC_PASSWORD (see --help) and run this again."
fi
if [ -n "${restored:-}" ]; then
	echo
	echo "Restored from the snapshot. Database (and app volume) data lived on the old"
	echo "nodes: save each database again and restore its latest backup (docs: Disaster"
	echo "recovery). Certificates are issued anew."
fi
echo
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
1) echo "One server so far: add two more nodes (they join as servers) to survive a failed one." ;;
2) echo "With 2 servers, losing either stops changes: add the third soon." ;;
esac
