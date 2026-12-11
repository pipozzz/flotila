# Edge, TLS & DNS

```sh
# build the edge image (add DNS providers via DNS_MODULES)
docker build -t registry.example.com/flotila-caddy deploy/caddy

# DNS-01: default provider, per-zone overrides, wildcards; other keys = env for Caddy
nomad var put -force nomad/jobs/flotila-edge \
  ACME_EMAIL=ops@example.com \
  ACME_DNS='cloudflare {env.CF_API_TOKEN}' CF_API_TOKEN=... \
  DNS_ZONES='firma.sk=route53
example.org=digitalocean {env.DO_AUTH_TOKEN}' \
  AWS_ACCESS_KEY_ID=... AWS_SECRET_ACCESS_KEY=... AWS_REGION=eu-central-1 DO_AUTH_TOKEN=... \
  WILDCARDS='*.apps.example.com'
```

Changing the variable restarts the edge allocs (each after a random delay of up to 30 s, so they rarely restart together).
Without any DNS settings Caddy uses HTTP-01. Details in [Design](/reference/design).

## Access rules: redirects, IP allowlist, basic auth

A web service can ask the edge to do more than proxy to it. In the UI: app →
Edit → a service → **Access**.

```json
"services": [{
  "name": "web", "port": 8080,
  "domains": ["shop.example.com"],
  "redirect_from": ["www.shop.example.com", "shop.example.org"],
  "allow_ips": ["203.0.113.0/24", "198.51.100.7"],
  "basic_auth": [{"user": "qa", "password": "a long password"}]
}]
```

- `redirect_from`: these domains answer with a permanent redirect (308) to
  the service's first domain, path and query kept. Each gets its own
  certificate. Up to 10.
- `allow_ips`: IP addresses or CIDR ranges (IPv4 or IPv6); a request from
  anywhere else gets `403 forbidden`, before any password prompt. Addresses
  are stored as ranges (`198.51.100.7` → `198.51.100.7/32`). Behind a CDN
  or load balancer, set [`TRUSTED_PROXIES`](#behind-a-cdn-or-load-balancer)
  so the rule checks the visitor's address, not the proxy's.
- `basic_auth`: users the browser asks for (up to 10). The password (8 to
  72 characters) is stored only as a bcrypt hash: `GET` returns
  `password_hash`, never the password. Sending a user back with its
  `password_hash`, or without a password, keeps it; the same password again
  (Terraform) keeps the same hash, so the job does not change.

All three need a domain, and apply to every domain of the service. The rules
travel with the service's Consul registration (meta and tags), so they keep
working when the control plane is down, like the routes themselves.
Terraform: the same attributes on a `flotila_app` service (`password` is
sensitive).

## TCP services

A service that does not speak HTTP (SSH for git, MQTT, a database you
connect to from outside) can be published as plain TCP: set its
`tcp_port`, or choose **TCP** as the service type in the app form.

```yaml
services:
  - name: mqtt
    port: 1883          # where the container listens
    tcp_port: 10883     # where every edge node listens
    allow_ips: [203.0.113.0/24]
```

- Ports are 10000-10999 (bootstrap.sh opens that range on edge nodes);
  each one belongs to a single service in the cluster.
- The edge forwards connections to the instances that pass a TCP check,
  without TLS: use the protocol's own (MQTT over TLS, `sslmode=require`).
- `allow_ips` closes connections from other addresses. Behind a TCP load
  balancer the edge sees the balancer's address, not the client's.
- No domains, basic auth or redirects; DNS for the edge nodes is enough
  (`mqtt.example.com` → the edge, then port 10883).
- Copies of an environment and pull request previews get the lowest free
  port.

Needs edge image 2.11-2 or newer (caddy-l4); `deploy/install.sh` updates it.

## Behind a CDN or load balancer

With Cloudflare (proxied DNS) or a cloud load balancer in front of the
edge, every request comes from the proxy's address. Tell the edge which
proxies to trust, in the same variable as the DNS settings:

```sh
nomad var get nomad/jobs/flotila-edge   # keep the existing keys in the put below
nomad var put -force nomad/jobs/flotila-edge ... \
  TRUSTED_PROXIES='173.245.48.0/20 103.21.244.0/22 ...' \
  CLIENT_IP_HEADERS='CF-Connecting-IP X-Forwarded-For'
```

- `TRUSTED_PROXIES`: CIDR ranges (space or comma separated), or
  `private_ranges` for a load balancer on the private network. For
  Cloudflare use its published list (https://www.cloudflare.com/ips/) and
  update it when that changes.
- `CLIENT_IP_HEADERS` (optional): where the client address is, in order;
  default `X-Forwarded-For`.

Only requests from those ranges are believed; the forwarded chain is read
from the right (`trusted_proxies_strict`), so a client cannot spoof its
address by sending its own `X-Forwarded-For`. The visitor's address then
applies to `allow_ips`, and apps get it in `X-Forwarded-For`.

## CrowdSec

[CrowdSec](https://www.crowdsec.net/) bans addresses that scan for files,
probe for known vulnerabilities or brute-force logins, and the edge blocks
them (403) on every node. It is off by default; turn it on under
**System → CrowdSec** in the UI, or:

```sh
curl -X PUT https://admin.example.com/api/crowdsec -H "Authorization: Bearer $TOKEN" \
  -d '{"enabled":true,"community":true}'
```

What runs (namespace `flotila-system`, image `crowdsecurity/crowdsec`):

- `flotila-crowdsec`: CrowdSec's Local API, one instance, decisions in a
  database on its sticky disk, Consul service `flotila-crowdsec`.
- `flotila-crowdsec-agent`: an agent on every edge node. It reads the
  edge's access log from Docker (the Caddy containers' output) with the
  collections `crowdsecurity/caddy`, `crowdsecurity/http-cve` and
  `crowdsecurity/base-http-scenarios`, and reports to the Local API. The
  nodes need Docker volumes enabled in the Nomad client (`bootstrap.sh` does
  that), as for central logs.
- The edge (image 2.11-3 or newer) gets the bouncer's key
  (`CROWDSEC_API_KEY` in `nomad/jobs/flotila-edge`) and, once the Local API
  is healthy in Consul, checks every request against the decisions (pulled
  every 15 seconds, so a check costs no round trip) and writes an access log
  for the agents. While the Local API is down the edge lets everything
  through: CrowdSec never takes the sites down.

Settings:

- `community` (default on): share what your edge bans with CrowdSec and
  block the addresses on the community blocklist (CrowdSec's Central API).
  Off: only your own agents' and admins' decisions.
- `enroll_key`: enroll the Local API in the
  [CrowdSec console](https://app.crowdsec.net) (Security Engines → Enroll)
  to see alerts and decisions there; `"-"` forgets the key. Needs
  `community`.

The page lists the addresses blocked now (by the agents and by admins; the
community blocklist is not listed), with **Unblock**, and **Block an
address** bans an address or range by hand for a while. Bans by scenarios
last 4 hours (CrowdSec's default).

The client address: CrowdSec and the bouncer use the address the edge sees
as the client, so behind a CDN or load balancer set `TRUSTED_PROXIES`
([above](#behind-a-cdn-or-load-balancer)) or use proxy protocol
([edge entry](#load-balancer-or-floating-ip)); otherwise the proxy's own
address would be banned. Private addresses are never banned (CrowdSec's
whitelist). TCP services (`tcp_port`) are not checked. The access log also
reaches [central logs](/guide/logs) (job `flotila-edge`).

Turning it off removes the edge's key first (the edge stops checking), then
stops both jobs; their decisions go with them.

## Edge DNS

Every node with meta `flotila_edge=true` runs the edge, so any of them can
take the traffic. Edge DNS keeps A records with the public addresses of the
healthy ones, so a node that dies drops out of DNS without a floating IP or
a load balancer. The provider is Cloudflare.

Set it up under **System → Edge DNS** in the UI, or:

```sh
curl -X PUT https://admin.example.com/api/edge/dns -H "Authorization: Bearer $TOKEN" \
  -d '{"token":"<cloudflare token>","names":["edge.example.com","example.com"],"ttl":60}'
```

- `names` (1-10): host names whose A records flotila owns. Point app
  domains at one with a CNAME (`shop.example.com CNAME edge.example.com`);
  an apex name (`example.com`) can be listed directly. Their zones must be
  in the Cloudflare account.
- `token`: a Cloudflare API token with **Zone:Read** and **DNS:Edit** on
  those zones. flotila checks it can see a zone for every name before
  saving.
- `ttl`: 30-86400 seconds, default 60. Resolvers keep the old answer this
  long, so 60 lets a failed node drop out within about two minutes.
- `enabled: false` pauses updates; the records stay as they are.

Every 30 seconds one control-plane replica checks each edge node: ready and
not draining in Nomad, a running `flotila-edge` allocation on it, and its
public address answering on the edge's https port (443). The address comes
from node meta `flotila_public_ip`, which `bootstrap.sh` sets (`--public-ip`
behind NAT; on other clusters set it in the Nomad client's `meta`).

- A node leaves DNS after **2 failed checks in a row** (about a minute) and
  comes back after one good check.
- New addresses are added before old ones are removed.
- When no node is healthy the records are left as they are (never an empty
  answer, which would take every domain down); the status says so.
- The records are DNS only (not proxied) and carry the comment
  `managed by flotila (edge DNS)`. Records of the same name that flotila
  did not create are replaced too: the name is flotila's.
- Removing the edge DNS settings leaves the records in DNS.

With Cloudflare's proxy (orange cloud) in front instead, Cloudflare does the
failover itself only with its paid load balancing; edge DNS is for
DNS-only setups.

## Load balancer or floating IP

Instead of (or besides) edge DNS, flotila can manage one stable public
address in front of the edge in Hetzner Cloud:

- a **load balancer** whose targets are the healthy edge nodes: traffic is
  spread over all of them and Hetzner's own health checks take a dead node
  out within seconds; or
- a **floating IP** kept on one healthy edge node, moved to another when
  that node fails (one node takes all the traffic).

Which one:

| | Edge DNS | Load balancer | Floating IP |
|---|---|---|---|
| Failover | TTL + 2 checks (about 2 min) | seconds (Hetzner) + 2 checks for the targets | 2 checks (about a minute) |
| Traffic | every healthy node | every healthy node | one node |
| Client address at the edge | direct | with proxy protocol | direct |
| Cost (Hetzner) | free | a load balancer (lb11) | a floating IP |
| Needs | Cloudflare | a Hetzner cloud account | a Hetzner cloud account, `--floating-ip` on the nodes |

Set it up under **System → Edge entry** in the UI, or:

```sh
# a new load balancer in the cluster's private network, with proxy protocol
curl -X PUT https://admin.example.com/api/edge/entry -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"load_balancer","cloud":"hetzner","proxy_protocol":true,
       "create":{"location":"fsn1","network":"4711"}}'
# an existing one
curl -X PUT .../api/edge/entry -d '{"kind":"load_balancer","cloud":"hetzner","load_balancer":"2201784"}'
# a floating IP
curl -X PUT .../api/edge/entry -d '{"kind":"floating_ip","cloud":"hetzner","floating_ip":"81234"}'
```

- `cloud`: a Hetzner [cloud account](/guide/autoscaling) (the project the
  edge nodes are in). Edge nodes are matched to its servers by public IPv4
  (node meta `flotila_public_ip`, as for edge DNS).
- `create`: `name` (default `flotila-edge`), `type` (default `lb11`),
  `location`, `network` (the private network's ID: targets are reached over
  it). Made when you save; flotila adds TCP services 80 → the edge's HTTP
  port and 443 → its HTTPS port (TLS stays on the edge) with TCP health
  checks, and manages the server targets. An existing load balancer gets the
  same: its services on 80 and 443 and its server targets are flotila's
  from then on.
- `proxy_protocol` (load balancer only): the load balancer prepends the
  client's address (PROXY protocol), so `allow_ips`, logs and the
  `X-Forwarded-For` apps get show the visitor, not the load balancer. flotila
  first writes the load balancer's addresses to `PROXY_PROTOCOL_FROM` in
  `nomad/jobs/flotila-edge` (the edge then accepts PROXY headers from them,
  and plain connections still); the load balancer starts sending them on the
  next sync. Turning it off goes the other way round.
- `floating_ip`: the ID of an IPv4 floating IP. Every edge node must answer
  for the address: run `bootstrap.sh --floating-ip <address>` on each (a
  systemd unit adds it to the public interface; `--floating-ip none`
  removes it). On other clusters: `ip addr add <address>/32 dev eth0` on
  every edge node, made permanent your way.
- `enabled: false` pauses updates.

Every 30 seconds one control-plane replica checks the edge nodes exactly as
for edge DNS. A node stops being a target (or loses the floating IP) after
**2 failed checks in a row**; new targets are added before old ones are
removed; the floating IP stays where it is while its node is healthy; with
no healthy node nothing changes. Server targets that are not edge nodes are
removed. **Sync now** runs a check at once.

Point app domains at the address shown (A record). Removing the setting
(`DELETE /api/edge/entry`) leaves the load balancer, its targets and the
floating IP as they are; delete them in the Hetzner console when no longer
needed.
