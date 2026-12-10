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
  are stored as ranges (`198.51.100.7` → `198.51.100.7/32`). The edge sees
  the address that connects to it: behind a CDN or load balancer that is
  the proxy's, not the visitor's.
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
