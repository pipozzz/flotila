# flotila edge image: Caddy + Consul certificate storage + DNS providers.
#  - caddy-tlsconsul: certs in Consul KV, shared by every edge node, so only
#    one node obtains each certificate (Consul is Raft-replicated: no SPOF).
#  - caddy-dns/*: DNS-01 challenges (required for wildcard certs).
#  - caddy-l4: TCP services (a service's tcp_port, "layer4" in the edge job).
#  - caddy-crowdsec-bouncer: blocks addresses CrowdSec decided on (the
#    crowdsec handler; off unless CrowdSec is turned on, server/crowdsec.go).
#  - caddy-ratelimit: a service's rate_limit (rate_limit handler, one zone
#    per service, keyed by the client IP).
#  - coraza-caddy: a service's waf (coraza_waf handler with the OWASP Core
#    Rule Set compiled into the binary, @owasp_crs/...).
#  - cache-handler (Souin) + the otter storage: a service's cache (cache
#    handler, one bounded in-memory store per node). The storage is patched:
#    bounded by KiB (max_kib) instead of a number of entries (size).
#  - caddy-maxmind-geolocation: a service's geo (maxmind_geolocation
#    matcher over the country database the edge job downloads).
#
# Add a provider: append its module (github.com/caddy-dns/<name>[@version])
# to DNS_MODULES, rebuild, then set ACME_DNS / DNS_ZONES (see edge job).
#   docker build --build-arg DNS_MODULES="cloudflare@v0.2.4 gandi" deploy/caddy
# Runs on the build host and cross-compiles (multi-arch without QEMU).
FROM --platform=$BUILDPLATFORM caddy:2.11-builder AS build
ARG TARGETOS TARGETARCH
ARG DNS_MODULES="cloudflare@v0.2.4 route53@v1.6.3 digitalocean hetzner/v2@v2.0.1"
# caddy-tlsconsul, pinned + patched: certmagic lock names for wildcard certs
# contain "*" ("issue_cert_*.example.com"), which Consul rejects as a KV key,
# so wildcard issuance could never take the lock. Map "*" -> "wildcard_"
# (certmagic already does that for the certificate keys themselves).
ARG TLSCONSUL_REF=d585db3
# caddy-l4 has no releases: pinned commit.
ARG L4_REF=83261eddca6a
ARG CROWDSEC_REF=v0.15.1
# caddy-ratelimit: its one tag is old; pinned commit.
ARG RATELIMIT_REF=5625512f24f6
ARG CORAZA_REF=v2.7.0
ARG CACHE_HANDLER_REF=v0.17.0
ARG OTTER_REF=v0.0.20
ARG GEO_REF=v1.0.3
RUN set -e; apk add --no-cache git; \
    git clone -q https://github.com/pteich/caddy-tlsconsul /src/tlsconsul; \
    cd /src/tlsconsul; git checkout -q "$TLSCONSUL_REF"; \
    sed -i 's|return path.Join(cs.Prefix, key)|return path.Join(cs.Prefix, strings.ReplaceAll(key, "*", "wildcard_"))|' storage.go; \
    grep -q 'ReplaceAll(key, "\*", "wildcard_")' storage.go
RUN set -e; git clone -q --depth 1 -b "otter/$OTTER_REF" https://github.com/darkweak/storages /src/storages; \
    cd /src/storages/otter; \
    sed -i -e 's|oc\["size"\]; found|oc["max_kib"]; found|' -e 's|return 1$|return uint32((len(key)+len(value))/1024) + 1|' otter.go; \
    grep -q 'oc\["max_kib"\]; found' otter.go; grep -q 'len(value))/1024) + 1' otter.go
RUN set -e; with=""; \
    for m in $DNS_MODULES; do with="$with --with github.com/caddy-dns/$m"; done; \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH xcaddy build --with github.com/pteich/caddy-tlsconsul=/src/tlsconsul \
      --with github.com/mholt/caddy-l4@$L4_REF \
      --with github.com/mholt/caddy-ratelimit@$RATELIMIT_REF \
      --with github.com/corazawaf/coraza-caddy/v2@$CORAZA_REF \
      --with github.com/caddyserver/cache-handler@$CACHE_HANDLER_REF \
      --with github.com/darkweak/storages/otter/caddy@$OTTER_REF \
      --replace github.com/darkweak/storages/otter=/src/storages/otter \
      --with github.com/porech/caddy-maxmind-geolocation@$GEO_REF \
      --with github.com/hslatman/caddy-crowdsec-bouncer/http@$CROWDSEC_REF \
      --with github.com/hslatman/caddy-crowdsec-bouncer/layer4@$CROWDSEC_REF $with

FROM caddy:2.11
COPY --from=build /usr/bin/caddy /usr/bin/caddy
