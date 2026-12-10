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
