# flotila edge: Caddy on every node with meta.flotila_edge = "true".
#
# Routing: rendered from the Consul catalog. Every service tagged "flotila"
# with "flotila.domain=<host>" joins the site of <host>, proxied to the
# instances whose health checks pass (Consul filters out failing ones):
# at its path (meta flotila_path, a prefix: the longest one matching wins,
# flotila_strip removes it before the proxy) or, without one, for the rest
# of the domain. Service meta adds rules: flotila_allow (IP allowlist), flotila_auth_<n> (basic auth users),
# flotila_maint + flotila_maint_allow (maintenance page instead of the
# proxy), flotila_page_<502|503|504> (error page messages, already HTML
# escaped by the control plane), flotila_rate ("<requests> <window>" per
# client IP, 429 over it) with flotila_rate_paths, flotila_waf ("<detect|block>
# <paranoia>": the OWASP Core Rule Set in coraza_waf) with flotila_waf_exclude
# (rule IDs to remove), flotila_sso (flotila's sign-in: forward_auth to the
# control plane, which answers with the user or a sign-in redirect),
# flotila_hdr_<n> ("<op><name> <value>": response headers to set, op "?"
# only when the app sent none) with flotila_hdr_remove (names to remove),
# flotila_cors (CORS: the preflight max age) with flotila_cors_any or
# flotila_cors_origins_<n> (regular expression alternatives),
# flotila_cors_methods, flotila_cors_headers, flotila_cors_expose and
# flotila_cors_credentials (preflights answered at the edge),
# flotila_redir_<n> and flotila_rw_<n> (path redirects and rewrites:
# space-separated "<n>><code>><regexp>><to>" and "<n>><regexp>><to>"),
# flotila_limits ("<max_body> <dial> <read> <write> <regexp>": request_body
# max_size, a 413 for a Content-Length matching <regexp>, and the proxy's
# transport timeouts; "-" for an unset one);
# flotila_mtls ("<require|verify_if_given> <hash>": client certificates
# for the whole site, verified against the CAs in item ca_<hash> of the
# variable nomad/jobs/flotila-edge/caddy/caddy; the app gets the verified
# certificate's subject, issuer and fingerprint as X-Client-Cert-*);
# flotila_cache ("<ttl> <version>": the HTTP cache of the service's GET
# responses, keyed by the version, which every deploy changes) with
# flotila_cache_exclude (paths never cached);
# flotila_geo ("allow|deny <CC> ...": countries served or refused, 403,
# looked up in the country database below);
# a "flotila.redirect=<from> <to>" tag is a site redirecting to <to>.
# Canary and blue-green deploys: instances tagged "flotila.canary" (a new
# version waiting for promotion) get flotila_weight % of the traffic (or
# the service's entry in CANARY_WEIGHTS), and every request with the header
# X-Flotila-Canary: 1 or the cookie flotila_canary=1. Nomad re-renders on any
# change and Caddy reloads gracefully; the flotila control plane is not involved.
#
# TLS: certificates live in Consul KV (shared by all edge nodes, so only one
# node obtains each cert), or are uploaded (below). Image: deploy/caddy/Dockerfile.
#
# Optional variable nomad/jobs/flotila-edge (namespace default):
#   ACME_EMAIL   contact for Let's Encrypt
#   ACME_CA      e.g. https://acme-staging-v02.api.letsencrypt.org/directory
#   ACME_DNS     default DNS-01 provider for all certs (Caddy syntax), e.g.
#                  cloudflare {env.CF_API_TOKEN}
#                  route53
#                  digitalocean {env.DO_AUTH_TOKEN}
#                  hetzner {env.HETZNER_API_TOKEN}
#   DNS_ZONES    per-zone overrides, one "zone=provider" per line, e.g.
#                  example.com=cloudflare {env.CF_API_TOKEN}
#                  firma.sk=route53
#                a site uses the first zone it equals or ends with.
#   WILDCARDS    comma-separated, e.g. "*.apps.example.com" (needs DNS-01);
#                apps below it share the wildcard cert
#   STORAGE      override the cert storage block (default: local Consul agent)
#   TRUSTED_PROXIES  CIDR ranges (space or comma separated) of a CDN or load
#                balancer in front of the edge, or "private_ranges"; their
#                X-Forwarded-For gives the client IP (allow_ips, logs, the
#                X-Forwarded-For apps get)
#   CLIENT_IP_HEADERS  headers to read it from, in order (default
#                X-Forwarded-For), e.g. "CF-Connecting-IP X-Forwarded-For"
#   ACCESS_LOG   "true": every site writes Caddy's access log (JSON on
#                stderr, into central logs) for traffic analytics; set from
#                the Edge page (CrowdSec turns it on as well)
#   UNKNOWN_APP_PAGE  HTML the edge answers (404) for a host it has no app
#                for (plain HTTP and wildcard sites); set from the Edge page
#   STATUS_DOMAINS  space-separated domains of status pages; set by the
#                control plane: sites proxied to its /status/_domain/
#   CANARY_WEIGHTS  "<service>=<percent> ..."; set by the control plane while
#                a canary deployment's weight differs from its spec
#   ADMIN_ALLOW  addresses and CIDRs (space separated) or "private_ranges":
#                the only clients of flotila's own route (its UI and API;
#                hooks, pings, badges, status pages, calendar feeds, ack
#                links and SCIM stay open); set from the Users page or by
#                bootstrap.sh --admin-allow (off: removed)
#   CROWDSEC_API_KEY  the bouncer's key; set by the control plane while
#                CrowdSec is on (Edge page): every site then goes through
#                the crowdsec handler and writes an access log
#   any other key (CF_API_TOKEN, AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY,
#   AWS_REGION, DO_AUTH_TOKEN, ...) is exported to Caddy as an env var, so
#   provider credentials never appear in the Caddyfile or the job spec.
#   Shortcut: CF_API_TOKEN without ACME_DNS means Cloudflare.
#
# Providers in the image: deploy/caddy/Dockerfile (DNS_MODULES build arg).
#
# Uploaded certificates (server/certs.go): the variable
# nomad/jobs/flotila-edge/caddy, written by the control plane, which only
# the caddy group reads: cert_<slot> (PEM chain and key, rendered to
# secrets/certs/<slot>.pem), meta_<slot> (facts), sites ("<domain>=<slot>
# ..."). A site whose name (or, failing that, the wildcard of its parent)
# has one is served with it instead of ACME.
#
# Uptime checks from the edge (group "probe", server/edgechecks.go): curl in
# a shell loop asks the control plane which checks this node runs, runs the
# due ones from the node's own network and posts the results. Its variable
# nomad/jobs/flotila-edge/probe (written by the control plane once a check
# uses the edge):
#   FLOTILA_PROBE_TOKEN    the token its requests carry
#   FLOTILA_CONTROL_PLANE  optional: the control plane's addresses (host:port
#                          or URLs, space separated) instead of the Consul
#                          service "flotila"

variable "caddy_image" {
  type = string
}

# The probe group's image (a shell and curl).
variable "probe_image" {
  type    = string
  default = "curlimages/curl:8.11.1"
}

# Memory for the HTTP cache (services' cache, app.Cache), added to Caddy's:
# the store holds that many MB of responses of at most 1 MiB each.
variable "cache_mb" {
  type    = number
  default = 128
}

# The country database for services' geo rules (app.Geo): a MaxMind-format
# country .mmdb (or .mmdb.gz) the edge downloads when it starts, checked
# against geo_db_sha256 (the file at the URL). Set from the Edge page.
variable "geo_db_url" {
  type        = string
  default     = ""
  description = "URL of the country database (.mmdb or .mmdb.gz) for country rules; empty: none"
}

variable "geo_db_sha256" {
  type        = string
  default     = ""
  description = "SHA-256 of the file at geo_db_url"
}

variable "http_port" {
  type    = number
  default = 80
}

variable "https_port" {
  type    = number
  default = 443
}

job "flotila-edge" {
  priority = 55 # above apps, below databases (render/priority.go)
  type        = "system"
  datacenters = ["*"]
  meta = { flotila = "edge" }

  constraint {
    attribute = "${meta.flotila_edge}"
    value     = "true"
  }

  update {
    max_parallel = 1
    stagger      = "30s"
  }

  group "caddy" {
    # Host networking: upstream addresses are node IPs, the local Consul agent
    # is on 127.0.0.1, and the proxy sees real client IPs.
    network {
      mode = "host"
      port "http" {
        static = var.http_port
      }
      port "https" {
        static = var.https_port
      }
      # Prometheus metrics (requests per host) on the private address, for
      # app autoscaling (jobs/autoscaler.nomad.hcl).
      port "metrics" {}
    }

    service {
      name     = "flotila-edge-metrics"
      provider = "consul"
      port     = "metrics"
    }

    task "caddy" {
      driver = "docker"

      # A Consul token for the templates below (catalog reads) when Consul
      # ACLs are on; Caddy's own token (certificates) is CONSUL_HTTP_TOKEN.
      consul {}

      # Services' country rules (app.Geo): the database next to the
      # Caddyfile, and the meta its template reads to know it is there.
      dynamic "artifact" {
        for_each = var.geo_db_url != "" ? [1] : []
        content {
          source      = var.geo_db_url
          destination = "local/geo/country.mmdb"
          mode        = "file"
          options {
            checksum = "sha256:${var.geo_db_sha256}"
          }
        }
      }
      meta {
        flotila_geo = var.geo_db_url != "" ? "1" : ""
      }

      config {
        image        = var.caddy_image
        network_mode = "host"
        command      = "caddy"
        args         = ["run", "--config", "/local/Caddyfile", "--adapter", "caddyfile"]
      }

      env {
        FLOTILA_CACHE_ENTRIES = "${var.cache_mb * 8}"
        FLOTILA_CACHE_KIB     = "${var.cache_mb * 1024}"
      }

      # Secrets as env, never in the Caddyfile. A change restarts Caddy
      # (staggered by splay so edge nodes do not restart at the same moment).
      # An item only the Caddyfile reads belongs in the list below: a change
      # of it reloads Caddy instead, without dropping a connection.
      template {
        destination = "secrets/edge.env"
        env         = true
        change_mode = "restart"
        splay       = "30s"
        data        = <<-EOT
        {{- if nomadVarExists "nomad/jobs/flotila-edge" }}{{ with nomadVar "nomad/jobs/flotila-edge" }}{{ range .Tuples }}
        {{- if not (.K | regexMatch "^(ACME_EMAIL|ACME_CA|ACME_DNS|DNS_ZONES|WILDCARDS|STORAGE|TRUSTED_PROXIES|CLIENT_IP_HEADERS|UNKNOWN_APP_PAGE|STATUS_DOMAINS|CANARY_WEIGHTS|ACCESS_LOG|ADMIN_ALLOW|SLEEPING)$") }}
        {{ .K }}={{ .V | toJSON }}
        {{- end }}{{ end }}{{ end }}{{ end }}
        EOT
      }

      template {
        destination = "local/Caddyfile"
        change_mode = "script"
        # Nomad's default waits 5 s for more changes: that long an instance
        # that is gone keeps getting requests and a waking app none.
        wait {
          min = "2s"
          max = "10s"
        }
        change_script {
          command       = "/usr/bin/caddy"
          args          = ["reload", "--config", "/local/Caddyfile", "--adapter", "caddyfile"]
          timeout       = "20s"
          fail_on_error = false
        }
        data = <<-EOT
        {{- /* Pages the edge answers with itself (maintenance, error pages):
               the message is HTML already (app.PageHTML), without quotes,
               backslashes, braces or line breaks. */}}
        {{- define "flotila_style" }}<style>body{font-family:system-ui,sans-serif;margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;background:#f6f7f9;color:#1f2328}main{max-width:32rem;padding:2rem;text-align:center}h1{font-size:1.4rem;margin:0 0 .75rem}p{line-height:1.5;margin:0;color:#57606a}@media (prefers-color-scheme:dark){body{background:#0d1117;color:#e6edf3}p{color:#9198a1}}</style>{{ end }}
        {{- define "flotila_maint_page" }}<!doctype html><html lang='en'><meta charset='utf-8'><meta name='viewport' content='width=device-width,initial-scale=1'><title>Down for maintenance</title>{{ template "flotila_style" }}<main><h1>Down for maintenance</h1><p>{{ . }}</p></main></html>{{ end }}
        {{- define "flotila_error_page" }}<!doctype html><html lang='en'><meta charset='utf-8'><meta name='viewport' content='width=device-width,initial-scale=1'><title>Service unavailable</title>{{ template "flotila_style" }}<main><h1>Service unavailable</h1><p>{{ . }}</p></main></html>{{ end }}
        {{- /* A site's certificate: an uploaded one for its name or, failing
               that, for the wildcard of its parent (server/certs.go: the
               files secrets/certs/<slot>.pem, chain and key), else ACME,
               with the DNS-01 provider of its zone (DNS_ZONES). */}}
        {{- define "flotila_tls" }}{{ $d := . }}
        {{- $c := scratch.Get (printf "crt_%s" $d) }}{{ if not $c }}{{ $c = scratch.Get (printf "crt_%s" ($d | regexReplaceAll "^[^.]+\\." "*.")) }}{{ end }}
        {{- $mm := scratch.Get (printf "mtlsm_%s" $d) }}
        {{- if $c }}
          tls /secrets/certs/{{ $c }}.pem /secrets/certs/{{ $c }}.pem{{ if $mm }} {
        {{- template "flotila_client_auth" $d }}
          }{{ end }}
        {{- else }}
        {{- $p := "" }}{{ range scratch.Get "zones" | split "\n" }}{{ $l := . | trimSpace }}{{ if and (not $p) ($l | regexMatch "^[^=#]+=") }}
        {{- $z := $l | regexReplaceAll "=.*$" "" | trimSpace }}
        {{- if $d | regexMatch (printf "(^|\\.)%s$" ($z | replaceAll "." "\\.")) }}{{ $p = $l | regexReplaceAll "^[^=]+=" "" | trimSpace }}{{ end }}
        {{- end }}{{ end }}
        {{- if or $p $mm }}
          tls {
        {{- with $p }}
            dns {{ . }}
        {{- end }}
        {{- template "flotila_client_auth" $d }}
          }
        {{- end }}{{ end }}{{ end }}
        {{- /* Client certificates (app.ClientAuth, server/clientauth.go): the
               site's mode (require_and_verify or verify_if_given) and its
               CAs as base64 DER, set by the site from its services' meta
               flotila_mtls and the CA variable. Nothing without CAs: a
               trust pool may not be empty. */}}
        {{- define "flotila_client_auth" }}{{ $d := . }}{{ with scratch.Get (printf "mtlsm_%s" $d) }}
            client_auth {
              mode {{ . }}
              trust_pool inline {
                trust_der {{ scratch.Get (printf "mtlsc_%s" $d) }}
              }
            }
        {{- end }}{{ end }}
        {
          # The admin API on a socket inside the container: with host
          # networking, localhost:2019 may belong to another Caddy on the node.
          admin unix//tmp/caddy-admin.sock
          http_port {{ env "NOMAD_PORT_http" }}
          https_port {{ env "NOMAD_PORT_https" }}
          metrics {
            per_host
          }
        {{- $storage := "" }}{{ $wild := "" }}{{ $zones := "" }}{{ $cs := false }}{{ $access := false }}{{ $unknown := "" }}{{ $status := "" }}{{ $weights := "" }}{{ $sleeping := "" }}{{ $adminAllow := "" }}
        {{- if nomadVarExists "nomad/jobs/flotila-edge" }}{{ with nomadVar "nomad/jobs/flotila-edge" }}
        {{- with .ACME_EMAIL.Value }}
          email {{ . }}
        {{- end }}
        {{- with .ACME_CA.Value }}
          acme_ca {{ . }}
        {{- end }}
        {{- if .ACME_DNS.Value }}
          acme_dns {{ .ACME_DNS.Value }}
        {{- else if .CF_API_TOKEN.Value }}
          acme_dns cloudflare {env.CF_API_TOKEN}
        {{- end }}
        {{- $hdrs := .CLIENT_IP_HEADERS.Value }}
        {{- with .TRUSTED_PROXIES.Value }}
          servers {
            trusted_proxies static {{ . | replaceAll "," " " }}
            trusted_proxies_strict
        {{- with $hdrs }}
            client_ip_headers {{ . }}
        {{- end }}
          }
        {{- end }}
        {{- /* CrowdSec (server/crowdsec.go): the bouncer once its Local API is
               healthy in Consul, so the edge never depends on it. */}}
        {{- if .CROWDSEC_API_KEY.Value }}{{ range service "flotila-crowdsec" }}{{ if not $cs }}{{ $cs = true }}
          order crowdsec first
          crowdsec {
            api_url http://{{ .Address }}:{{ .Port }}
            api_key {env.CROWDSEC_API_KEY}
            ticker_interval 15s
          }
        {{- end }}{{ end }}{{ end }}
        {{- $storage = .STORAGE.Value }}{{ $wild = .WILDCARDS.Value }}{{ $zones = .DNS_ZONES.Value }}{{ $unknown = .UNKNOWN_APP_PAGE.Value }}{{ $status = .STATUS_DOMAINS.Value }}{{ $weights = .CANARY_WEIGHTS.Value }}{{ $sleeping = .SLEEPING.Value }}{{ $adminAllow = .ADMIN_ALLOW.Value }}
        {{- $access = eq .ACCESS_LOG.Value "true" }}
        {{- end }}{{ end }}
        {{- scratch.Set "zones" $zones }}
        {{- /* Uploaded certificates: sites = "<domain>=<slot> ...". */}}
        {{- if nomadVarExists "nomad/jobs/flotila-edge/caddy" }}{{ with nomadVar "nomad/jobs/flotila-edge/caddy" }}
        {{- range .sites.Value | split " " }}{{ if . | regexMatch "^[^=]+=[0-9]+$" }}
        {{- scratch.Set (printf "crt_%s" (. | regexReplaceAll "=.*$" "")) (. | regexReplaceAll "^.*=" "") }}
        {{- end }}{{ end }}{{ end }}{{ end }}
        {{- /* Client certificate authorities (server/clientauth.go): the
               variable nomad/jobs/flotila-edge/caddy/caddy, ca_<hash> =
               base64 DER certificates separated by spaces. */}}
        {{- if nomadVarExists "nomad/jobs/flotila-edge/caddy/caddy" }}{{ range $k, $v := nomadVar "nomad/jobs/flotila-edge/caddy/caddy" }}
        {{- if and ($k | regexMatch "^ca_[0-9a-f]+$") ($v.Value | regexMatch "^[A-Za-z0-9+/=]+( [A-Za-z0-9+/=]+)*$") }}{{ scratch.Set (printf "cader_%s" ($k | regexReplaceAll "^ca_" "")) $v.Value }}{{ end }}
        {{- end }}{{ end }}
        {{- /* The control plane: status pages with their own domain, and the
               waking page of sleeping services (server/sleep.go). */}}
        {{- $cpw := "" }}{{ $cpd := "" }}{{ range service "flotila" }}{{ $cpw = printf "%s%s:%d " $cpw .Address .Port }}
        {{- range .Tags }}{{ if . | regexMatch "^flotila\\.domain=" }}{{ $cpd = . | regexReplaceAll "^flotila\\.domain=" "" }}{{ end }}{{ end }}{{ end }}
        {{- /* HTTP cache (app.Cache, the cache-handler module): only while a
               service has one, so older edge images keep working. One store
               in memory per node (otter) of FLOTILA_CACHE_KIB (the job's
               cache_mb) with responses of at most 1 MiB each
               (app.CacheMaxObject); the least used go first. size (entries)
               is for images before 2.11-8, which do not read max_kib. */}}
        {{- range services }}{{ if .Tags | contains "flotila" }}{{ with service (printf "%s|any" .Name) }}{{ with (index . 0).ServiceMeta.flotila_cache }}{{ if . | regexMatch "^[0-9][0-9hms]* [0-9a-f]{12}$" }}{{ scratch.Set "cache" true }}{{ end }}{{ end }}{{ end }}{{ end }}{{ end }}
        {{- if scratch.Key "cache" }}{{ $ce := env "FLOTILA_CACHE_ENTRIES" }}{{ if not ($ce | regexMatch "^[1-9][0-9]{0,6}$") }}{{ $ce = "1024" }}{{ end }}{{ $ck := env "FLOTILA_CACHE_KIB" }}{{ if not ($ck | regexMatch "^[1-9][0-9]{0,8}$") }}{{ $ck = "131072" }}{{ end }}
          cache {
            otter {
              configuration {
                size {{ $ce }}
                max_kib {{ $ck }}
              }
            }
            max_cacheable_body_bytes 1048576
            timeout {
              backend 24h
            }
          }
        {{- end }}
        {{- if $storage }}
          {{ $storage }}
        {{- else }}
          storage consul {
            address "127.0.0.1:8500"
            prefix "flotila/caddytls"
          }
        {{- end }}
        {{- /* TCP and UDP services (tags flotila.tcp=<port> and
               flotila.udp=<port>, caddy-l4): a listener per port on every
               edge node, raw TCP (":<port>") or UDP ("udp/:<port>", a flow
               per client address) to the passing instances. Only when there
               is one, so older edge images keep working. A port claimed
               twice goes to the first service. Unlisted clients (allow_ips)
               get their connection closed (UDP: their packets dropped). */}}
        {{- range services }}{{ if .Tags | contains "flotila" }}{{ range .Tags }}{{ if . | regexMatch "^flotila\\.(tcp|udp)=[0-9]+$" }}{{ scratch.Set "tcp" true }}{{ end }}{{ end }}{{ end }}{{ end }}
        {{- if scratch.Key "tcp" }}
          layer4 {
        {{- range services }}{{ if .Tags | contains "flotila" }}{{ $svc := .Name }}
        {{- range .Tags }}{{ if . | regexMatch "^flotila\\.(tcp|udp)=[0-9]+$" }}
        {{- $proto := . | regexReplaceAll "^flotila\\.(tcp|udp)=.*$" "$1" }}{{ $port := . | regexReplaceAll "^flotila\\.(tcp|udp)=" "" }}
        {{- $net := "" }}{{ if eq $proto "udp" }}{{ $net = "udp/" }}{{ end }}
        {{- if not (scratch.Key (printf "%s_%s" $proto $port)) }}{{ scratch.Set (printf "%s_%s" $proto $port) true }}
        {{- with service $svc }}{{ $m := (index . 0).ServiceMeta }}
            {{ $net }}:{{ $port }} {
        {{- with $m.flotila_allow }}
              @flotila_allowed remote_ip {{ . }}
              route @flotila_allowed {
        {{- else }}
              route {
        {{- end }}
                proxy {{ range . }}{{ $net }}{{ .Address }}:{{ .Port }} {{ end }}
              }
            }
        {{- end }}{{ end }}{{ end }}{{ end }}{{ end }}{{ end }}
          }
        {{- end }}
        }

        # Every site: CrowdSec's bouncer (while CrowdSec is on) and the access
        # log its agents and traffic analytics read (CrowdSec or ACCESS_LOG).
        (flotila_guard) {
        {{- if $cs }}
          crowdsec
        {{- end }}
        {{- if or $cs $access }}
          log
        {{- end }}
        }

        # A host without an app: UNKNOWN_APP_PAGE (the closing marker stays
        # at the start of the line, so the page keeps its own indentation).
        (flotila_unknown) {
        {{- if $unknown }}
          header Content-Type "text/html; charset=utf-8"
          respond <<FLOTILA_PAGE
        {{ $unknown }}
        FLOTILA_PAGE 404
        {{- else }}
          respond "unknown app" 404
        {{- end }}
        }

        :{{ env "NOMAD_PORT_http" }} {
          import flotila_guard
          respond /healthz "ok" 200
          import flotila_unknown
        }

        http://{{ env "NOMAD_IP_metrics" }}:{{ env "NOMAD_PORT_metrics" }} {
          bind {{ env "NOMAD_IP_metrics" }}
          metrics /metrics
        }
        {{- if $wild }}{{ range $wild | split "," }}{{ with . | trimSpace }}

        # Wildcard site: one cert (DNS-01) for every app below it. Unknown
        # subdomains get a 404 instead of a TLS error.
        {{ $d := . }}{{ $d }} {
        {{- template "flotila_tls" $d }}
          import flotila_guard
          import flotila_unknown
        }
        {{- end }}{{ end }}{{ end }}
        {{- /* Sites: every service tagged flotila.domain=<host> joins the
               domain's site at its path (meta flotila_path, a prefix) or as
               the rest of the domain. routes_<domain> is keyed so that the
               longest path comes first and the service without one last; a
               domain and path claimed twice stay the first service's. */}}
        {{- range services }}{{ if .Tags | contains "flotila" }}{{ $svc := .Name }}
        {{- range .Tags }}{{ if . | regexMatch "^flotila\\.domain=" }}{{ $d := . | regexReplaceAll "^flotila\\.domain=" "" }}
        {{- $path := "" }}{{ with service (printf "%s|any" $svc) }}{{ with (index . 0).ServiceMeta.flotila_path }}{{ $path = . }}{{ end }}{{ end }}
        {{- scratch.MapSetX "sites" $d $d }}{{ scratch.MapSetX (printf "routes_%s" $d) (printf "%03d%s" (subtract (len $path) 900) ($path | toLower)) $svc }}
        {{- end }}{{ end }}{{ end }}{{ end }}
        {{- range $d := scratch.MapValues "sites" }}{{ scratch.Set (printf "site_%s" $d) true }}{{ $routes := scratch.MapValues (printf "routes_%s" $d) }}{{ $root := false }}
        {{- /* Client certificates are per TLS site: the first route's
               flotila_mtls ("<require|verify_if_given> <hash>") is the
               site's. A route that differs, or one whose CAs are missing,
               answers 503 rather than going without them (putApp keeps the
               services of a domain in agreement). */}}
        {{- $mt := "" }}{{ range $routes }}{{ with service (printf "%s|any" .) }}{{ with (index . 0).ServiceMeta.flotila_mtls }}{{ if not $mt }}{{ $mt = . }}{{ end }}{{ end }}{{ end }}{{ end }}
        {{- $mbad := false }}
        {{- if $mt }}{{ $mc := "" }}{{ if $mt | regexMatch "^(require|verify_if_given) [0-9a-f]+$" }}{{ $mc = scratch.Get (printf "cader_%s" ($mt | regexReplaceAll "^[a-z_]+ " "")) }}{{ end }}
        {{- if $mc }}{{ scratch.Set (printf "mtlsc_%s" $d) $mc }}
        {{- if $mt | regexMatch "^require " }}{{ scratch.Set (printf "mtlsm_%s" $d) "require_and_verify" }}{{ else }}{{ scratch.Set (printf "mtlsm_%s" $d) "verify_if_given" }}{{ end }}
        {{- else }}{{ $mbad = true }}{{ end }}{{ end }}

        {{ $d }} {
        {{- template "flotila_tls" $d }}
          import flotila_guard
          encode zstd gzip
        {{- /* Error pages: each route sets the variable flotila_route first,
               so the page is the one of the service that failed. */}}
        {{- range "502 503 504" | split " " }}{{ $code := . }}{{ $has := false }}
        {{- range $routes }}{{ with service (printf "%s|any" .) }}{{ if index (index . 0).ServiceMeta (printf "flotila_page_%s" $code) }}{{ $has = true }}{{ end }}{{ end }}{{ end }}
        {{- if $has }}
          handle_errors {{ $code }} {
        {{- range $i, $svc := $routes }}{{ with service (printf "%s|any" $svc) }}{{ with index (index . 0).ServiceMeta (printf "flotila_page_%s" $code) }}
            @flotila_e{{ $i }} vars flotila_route r{{ $i }}
            handle @flotila_e{{ $i }} {
              header Content-Type "text/html; charset=utf-8"
              header Cache-Control no-store
              respond "{{ template "flotila_error_page" . }}" {{ $code }}
            }
        {{- end }}{{ end }}{{ end }}
          }
        {{- end }}{{ end }}
        {{- range $i, $svc := $routes }}
        {{- /* Every instance (|any) for the meta, so the rules and pages
               hold while none is healthy; only passing ones get traffic. */}}
        {{- with service (printf "%s|any" $svc) }}{{ $m := (index . 0).ServiceMeta }}
        {{- /* Passing instances: the version ($up) and the new one waiting
               for promotion ($can, tag flotila.canary) with its weight. */}}
        {{- $up := "" }}{{ $can := "" }}{{ $nup := 0 }}{{ $ncan := 0 }}{{ $w := "0" }}
        {{- range . }}{{ if eq .Status "passing" }}{{ if .Tags | contains "flotila.canary" }}{{ $can = printf "%s%s:%d " $can .Address .Port }}{{ $ncan = add $ncan 1 }}{{ with .ServiceMeta.flotila_weight }}{{ $w = . }}{{ end }}
        {{- else }}{{ $up = printf "%s%s:%d " $up .Address .Port }}{{ $nup = add $nup 1 }}{{ end }}{{ end }}{{ end }}
        {{- range $weights | split " " }}{{ if . | regexMatch (printf "^%s=[0-9]+$" $svc) }}{{ $w = . | regexReplaceAll "^.*=" "" }}{{ end }}{{ end }}
        {{- $wn := $w | parseInt }}{{ $lb := "round_robin" }}
        {{- if and $ncan (or (eq $nup 0) (ge $wn 100)) }}{{ $up = $can }}
        {{- else if and $ncan (gt $wn 0) }}
        {{- /* Each old instance weighs (100-w)*ncan, each new one w*nup: the
               new version gets w % of the requests. Caddy serves an upstream
               its weight's worth of requests in a row, so both are divided
               by their greatest common divisor (Euclid) to interleave them. */}}
        {{- $a := multiply (subtract $wn 100) $ncan }}{{ $b := multiply $wn $nup }}{{ $x := $a }}{{ $y := $b }}
        {{- range $n := loop 40 }}{{ if gt $y 0 }}{{ $r := modulo $y $x }}{{ $x = $y }}{{ $y = $r }}{{ end }}{{ end }}
        {{- $lb = "weighted_round_robin" }}{{ range $n := loop $nup }}{{ $lb = printf "%s %d" $lb (divide $x $a) }}{{ end }}
        {{- range $n := loop $ncan }}{{ $lb = printf "%s %d" $lb (divide $x $b) }}{{ end }}{{ $up = printf "%s%s" $up $can }}
        {{- end }}
        {{- $pfx := $m.flotila_path }}{{ $strip := and $pfx $m.flotila_strip }}
        {{- /* Limits (flotila_limits): "<max_body> <dial> <read> <write>
               <content-length regexp>", "-" for an unset one. */}}
        {{- $lim := "- - - - -" | split " " }}{{ with $m.flotila_limits }}{{ if . | regexMatch "^[^ ]+ [^ ]+ [^ ]+ [^ ]+ [^ ]+$" }}{{ $lim = . | split " " }}{{ end }}{{ end }}
        {{- $dial := "1s" }}{{ if ne (index $lim 1) "-" }}{{ $dial = index $lim 1 }}{{ end }}
        {{- if $pfx }}

          # {{ $svc }}: {{ $pfx }} and below.
          @flotila_p{{ $i }} path {{ $pfx }} {{ $pfx }}/*
          handle @flotila_p{{ $i }} {
        {{- else }}{{ $root = true }}

          # {{ $svc }}: the rest of the domain.
          handle {
        {{- end }}
            # In this order: client certificate headers, response headers,
            # CORS, maintenance, IP allowlist, countries,
            # rate limit, body limit, WAF, sign-in or basic auth, redirects,
            # the cache, rewrites, the proxy.
            route {
              vars flotila_route r{{ $i }}
        {{- if or $mbad (ne (index $m "flotila_mtls") $mt) }}
              # Client certificates: this route's settings differ from the
              # site's, or its CAs are missing; never without them.
              respond "client certificate settings unavailable" 503
        {{- else if $mt }}
              # Client certificates (app.ClientAuth): the verified one's
              # subject, issuer and SHA-256 fingerprint, set by the edge only;
              # what a client sent under these names never reaches the app,
              # nor with underscores (X_Client_Cert_Subject), which CGI-style
              # servers read as the same header (case-insensitive contains).
              request_header -*cert-subject*
              request_header -*cert_subject*
              request_header -*cert-issuer*
              request_header -*cert_issuer*
              request_header -*cert-fingerprint*
              request_header -*cert_fingerprint*
              # Only with a certificate: without one Caddy's fingerprint is
              # the SHA-256 of nothing (e3b0c442...), never a client's.
              @flotila_cc{{ $i }} {
                vars_regexp {http.request.tls.client.fingerprint} ^[0-9a-f]+$
                not vars {http.request.tls.client.fingerprint} e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
              }
              request_header @flotila_cc{{ $i }} X-Client-Cert-Subject "{http.request.tls.client.subject}"
              request_header @flotila_cc{{ $i }} X-Client-Cert-Issuer "{http.request.tls.client.issuer}"
              request_header @flotila_cc{{ $i }} X-Client-Cert-Fingerprint "{http.request.tls.client.fingerprint}"
        {{- end }}
        {{- if or $m.flotila_hdr_0 $m.flotila_hdr_remove }}
              # Response headers (app.Headers; names and values validated by
              # the control plane: no quotes, backslashes or braces). Applied
              # as the response is written, so they replace the app's own.
              header {
                defer
        {{- range $k, $v := $m }}{{ if $k | regexMatch "^flotila_hdr_[0-9]+$" }}
                {{ $v | regexReplaceAll " .*$" "" }} "{{ $v | regexReplaceAll "^[^ ]+ " "" }}"
        {{- end }}{{ end }}
        {{- with $m.flotila_hdr_remove }}{{ range . | split " " }}
                -{{ . }}
        {{- end }}{{ end }}
              }
        {{- end }}
        {{- if $m.flotila_cors }}
        {{- $re := "" }}{{ range $k, $v := $m }}{{ if $k | regexMatch "^flotila_cors_origins_[0-9]+$" }}{{ if $re }}{{ $re = printf "%s|%s" $re $v }}{{ else }}{{ $re = $v }}{{ end }}{{ end }}{{ end }}
        {{- $om := printf "header_regexp Origin `^(?:%s)$`" $re }}{{ if $m.flotila_cors_any }}{{ $om = "header Origin *" }}{{ end }}
              # CORS (app.CORS). The origins are a regular expression the
              # control plane builds from validated names (dots escaped, *.
              # one label): the request's Origin is echoed only when it
              # matches, and the app's own Access-Control-* headers give way.
              # Preflights are answered here and never reach the app.
              @flotila_cors{{ $i }} {{ $om }}
              @flotila_corsx{{ $i }} not {{ $om }}
              header {
                defer
                +Vary Origin
              }
              header @flotila_corsx{{ $i }} {
                defer
                -Access-Control-Allow-Origin
                -Access-Control-Allow-Credentials
                -Access-Control-Expose-Headers
              }
              header @flotila_cors{{ $i }} {
                defer
                Access-Control-Allow-Origin "{{ if $m.flotila_cors_any }}*{{ else }}{http.request.header.Origin}{{ end }}"
        {{- if $m.flotila_cors_credentials }}
                Access-Control-Allow-Credentials "true"
        {{- else }}
                -Access-Control-Allow-Credentials
        {{- end }}
        {{- with $m.flotila_cors_expose }}
                Access-Control-Expose-Headers "{{ . }}"
        {{- else }}
                -Access-Control-Expose-Headers
        {{- end }}
              }
              @flotila_corspf{{ $i }} {
                method OPTIONS
                header Access-Control-Request-Method *
              }
              @flotila_corsok{{ $i }} {
                method OPTIONS
                header Access-Control-Request-Method *
                {{ $om }}
              }
              header @flotila_corsok{{ $i }} {
                Access-Control-Allow-Methods "{{ $m.flotila_cors_methods }}"
                Access-Control-Allow-Headers "{{ with $m.flotila_cors_headers }}{{ . }}{{ else }}{http.request.header.Access-Control-Request-Headers}{{ end }}"
                Access-Control-Max-Age "{{ $m.flotila_cors }}"
              }
              respond @flotila_corspf{{ $i }} 204
        {{- end }}
        {{- with $m.flotila_maint }}
        {{- with $m.flotila_maint_allow }}
              @flotila_maint{{ $i }} not client_ip {{ . }}
        {{- else }}
              @flotila_maint{{ $i }} path *
        {{- end }}
              header @flotila_maint{{ $i }} Content-Type "text/html; charset=utf-8"
              header @flotila_maint{{ $i }} Cache-Control no-store
              header @flotila_maint{{ $i }} Retry-After 300
              respond @flotila_maint{{ $i }} "{{ template "flotila_maint_page" . }}" 503
        {{- end }}
        {{- with $m.flotila_allow }}
              @flotila_denied{{ $i }} not client_ip {{ . }}
              respond @flotila_denied{{ $i }} "forbidden" 403
        {{- end }}
        {{- with $m.flotila_geo }}
              # Countries (app.Geo): the client IP's country (TRUSTED_PROXIES
              # apply) in the database the job's geo_db_url downloads; an
              # unknown address is refused by an allow list. Without the
              # database (task meta flotila_geo) or with a value that is not
              # a list of codes, an allow list refuses everyone.
        {{- if and (eq (env "NOMAD_META_flotila_geo") "1") (. | regexMatch "^(allow|deny)( [A-Z]{2})+$") }}
              @flotila_geo{{ $i }} {
                not {
                  maxmind_geolocation {
                    db_path /local/geo/country.mmdb
                    {{ if . | regexMatch "^allow " }}allow{{ else }}deny{{ end }}_countries {{ . | regexReplaceAll "^(allow|deny) " "" }}
                  }
                }
              }
              respond @flotila_geo{{ $i }} "forbidden" 403
        {{- else if not (. | regexMatch "^deny ") }}
              respond "forbidden" 403
        {{- end }}
        {{- end }}
        {{- if and (eq $svc "flotila") $adminAllow }}
              # flotila's own UI and API (ADMIN_ALLOW, server/hardening.go):
              # only from these addresses. Hooks, pings, badges, status
              # pages, calendar feeds, acknowledgement links and SCIM carry
              # their own secret and stay open. A value that is not a list
              # of addresses (a hand edit) closes the rest to everyone.
              @flotila_admin{{ $i }} {
        {{- if $adminAllow | regexMatch "^(private_ranges|[0-9A-Fa-f:.]+(/[0-9]{1,3})?( [0-9A-Fa-f:.]+(/[0-9]{1,3})?)*)$" }}
                not client_ip {{ $adminAllow }}
        {{- end }}
                not path /hooks/* /ping/* /badge/* /status/* /oncall/ical/* /ack/* /api/scim/* /healthz
              }
              respond @flotila_admin{{ $i }} "forbidden" 403
        {{- end }}
        {{- with $m.flotila_rate }}{{ $rl := . | split " " }}
              # Per client IP (TRUSTED_PROXIES apply), one zone per service;
              # over the limit: 429 with Retry-After.
              rate_limit {
                zone {{ $svc }} {
        {{- with $m.flotila_rate_paths }}
                  match {
                    path {{ . }}
                  }
        {{- end }}
                  key {client_ip}
                  events {{ index $rl 0 }}
                  window {{ index $rl 1 }}
                }
              }
        {{- end }}
        {{- if ne (index $lim 0) "-" }}
              # Request body limit (app.Limits): a Content-Length above it is
              # answered here, before anything reads the body; a body without
              # one (chunked) is cut at the limit, 413 as well.
              @flotila_big{{ $i }} header_regexp Content-Length `{{ index $lim 4 }}`
              respond @flotila_big{{ $i }} "request body too large" 413
              request_body {
                max_size {{ index $lim 0 }}
              }
        {{- end }}
        {{- with $m.flotila_waf }}{{ $wf := . | split " " }}
              # OWASP Core Rule Set (compiled into the image). Detect only logs
              # matches; block answers 403 once the anomaly score is reached.
              # Request bodies over the limit pass with the first part checked
              # (uploads keep working); response bodies are not inspected, so
              # streamed responses stay streamed.
              # The transaction ID carries the domain (the rule lines of the
              # WAF's log have no host); the header goes no further.
              request_header X-Flotila-Waf "{{ $d }}_{http.request.uuid}"
              coraza_waf {
                load_owasp_crs
                tx_id_req_header X-Flotila-Waf
                directives `
                  Include @coraza.conf-recommended
                  SecRuleEngine {{ if eq (index $wf 0) "block" }}On{{ else }}DetectionOnly{{ end }}
                  SecRequestBodyLimitAction ProcessPartial
                  SecResponseBodyAccess Off
                  Include @crs-setup.conf.example
                  SecAction "id:900000,phase:1,pass,t:none,nolog,setvar:tx.blocking_paranoia_level={{ index $wf 1 }}"
                  Include @owasp_crs/*.conf
        {{- with $m.flotila_waf_exclude }}
                  SecRuleRemoveById {{ . }}
        {{- end }}
                `
              }
              request_header -X-Flotila-Waf
        {{- end }}
        {{- if $m.flotila_sso }}
              # flotila's sign-in (server/edgeauth.go): the control plane checks
              # the request's cookie and answers 200 with the user, or a
              # redirect to sign in. Its callback and sign-out paths go to it.
              request_header -X-Flotila-User
        {{- if $cpw }}
              @flotila_sso{{ $i }} path /_flotila/auth/callback /_flotila/auth/logout
              reverse_proxy @flotila_sso{{ $i }} {{ $cpw }}{
                lb_try_duration 5s
                transport http {
                  dial_timeout 1s
                }
              }
              forward_auth {{ $cpw }}{
                uri /_flotila/auth/check
        {{- with $cpd }}
                header_up X-Flotila-Admin {{ . }}
        {{- end }}
                copy_headers X-Flotila-User
                lb_try_duration 5s
                transport http {
                  dial_timeout 1s
                }
              }
        {{- else }}
              respond "sign-in unavailable: the control plane is not running" 503
        {{- end }}
        {{- end }}
        {{- if $m.flotila_auth_0 }}
              basic_auth {
        {{- range $k, $v := $m }}{{ if $k | regexMatch "^flotila_auth_[0-9]+$" }}
                {{ $v }}
        {{- end }}{{ end }}
              }
        {{- end }}
        {{- range $k, $v := $m }}{{ if $k | regexMatch "^flotila_redir_[0-9]+$" }}{{ range $v | split " " }}{{ $r := . | split ">" }}{{ $n := printf "rd%d_%s" $i (index $r 0) }}
              # Redirect (app.EdgeRedirect; validated by the control plane: no
              # quotes, backslashes, spaces, braces only as {path}). The first
              # matching one answers; {path} is the rest its prefix matched.
              @flotila_{{ $n }} path_regexp {{ $n }} `{{ index $r 2 }}`
              redir @flotila_{{ $n }} "{{ index $r 3 | replaceAll "{path}" (printf "{re.%s.1}" $n) }}" {{ index $r 1 }}
        {{- end }}{{ end }}{{ end }}
        {{- $cache := "" }}{{ with $m.flotila_cache }}{{ if and (scratch.Key "cache") (. | regexMatch "^[0-9][0-9hms]* [0-9a-f]{12}$") }}{{ $cache = . }}{{ end }}{{ end }}
        {{- $cex := $m.flotila_cache_exclude }}{{ if and $cex (not ($cex | regexMatch "^[A-Za-z0-9._~!$&'()+,;=:@%/*-]+( [A-Za-z0-9._~!$&'()+,;=:@%/*-]+)*$")) }}{{ $cache = "" }}{{ end }}
        {{- if and $cache $up (not $can) }}{{ $cp := $cache | split " " }}
              # HTTP cache (app.Cache): GET and HEAD without a cookie,
              # credentials, a range or an upgrade, outside the excluded
              # paths; never while a canary runs. The key carries the
              # deploy's version, so a deploy starts empty. Responses with
              # Set-Cookie are marked private before the cache sees them;
              # X-Flotila-Cache says HIT, MISS or BYPASS (the app's own is
              # dropped).
              @flotila_cache{{ $i }} {
                method GET HEAD
                not header Cookie *
                not header Authorization *
                not header Range *
                not header Upgrade *
                not header Accept *text/event-stream*
        {{- with $cex }}
                not path {{ . }}
        {{- end }}
              }
              @flotila_nocache{{ $i }} {
                not {
                  method GET HEAD
                  not header Cookie *
                  not header Authorization *
                  not header Range *
                  not header Upgrade *
                  not header Accept *text/event-stream*
        {{- with $cex }}
                  not path {{ . }}
        {{- end }}
                }
              }
              header @flotila_nocache{{ $i }} >X-Flotila-Cache BYPASS
              header @flotila_cache{{ $i }} {
                match {
                  header Cache-Status "*; hit*"
                }
                X-Flotila-Cache HIT
              }
              header @flotila_cache{{ $i }} {
                match {
                  header Cache-Status "*fwd=bypass*"
                }
                X-Flotila-Cache BYPASS
              }
              header @flotila_cache{{ $i }} {
                match {
                  header Cache-Status "*fwd=*"
                }
                X-Flotila-Cache MISS
              }
              header @flotila_cache{{ $i }} -Souin-Cache-Control
              # Headers the key leaves out must not change the response:
              # URL overrides some frameworks read, and Accept-Encoding (the
              # edge compresses what it serves).
              request_header @flotila_cache{{ $i }} -X-Original-URL
              request_header @flotila_cache{{ $i }} -X-Rewrite-URL
              request_header @flotila_cache{{ $i }} -X-HTTP-Method-Override
              request_header @flotila_cache{{ $i }} -X-Forwarded-Prefix
              request_header @flotila_cache{{ $i }} -X-Forwarded-Port
              request_header @flotila_cache{{ $i }} -X-Forwarded-Server
              request_header @flotila_cache{{ $i }} -Accept-Encoding
              cache @flotila_cache{{ $i }} {
                ttl {{ index $cp 0 }}
                key {
                  template {http.request.method}-{http.request.host}-{http.request.uri}-{{ index $cp 1 }}
                  hide
                }
              }
              header @flotila_cache{{ $i }} {
                match {
                  header Set-Cookie *
                }
                Souin-Cache-Control "private, no-store"
              }
              header @flotila_cache{{ $i }} -X-Flotila-Cache
        {{- end }}
        {{- range $k, $v := $m }}{{ if $k | regexMatch "^flotila_rw_[0-9]+$" }}{{ range $v | split " " }}{{ $r := . | split ">" }}{{ $n := printf "rw%d_%s" $i (index $r 0) }}
              # Rewrite (app.EdgeRewrite): in order, each on the path the ones
              # before it left; the query string stays.
              @flotila_{{ $n }} path_regexp {{ $n }} `{{ index $r 1 }}`
              rewrite @flotila_{{ $n }} "{{ index $r 2 | replaceAll "{path}" (printf "{re.%s.1}" $n) }}"
        {{- end }}{{ end }}{{ end }}
        {{- if and $strip $up }}
              # The service gets the path without its prefix (/ for the
              # prefix itself) and the prefix in X-Forwarded-Prefix.
              uri strip_prefix {{ $pfx }}
        {{- end }}
        {{- if $can }}
              # The new version on request (canary header or cookie).
              @flotila_canary{{ $i }} expression `{http.request.header.X-Flotila-Canary} == "1" || {http.request.cookie.flotila_canary} == "1"`
              reverse_proxy @flotila_canary{{ $i }} {{ $can }}{
                lb_policy round_robin
                fail_duration 30s
                lb_try_duration 5s
                lb_try_interval 100ms
                flush_interval -1
                stream_close_delay 24h
        {{- if $strip }}
                header_up X-Forwarded-Prefix {{ $pfx }}
        {{- end }}
                transport http {
                  dial_timeout {{ $dial }}
        {{- if ne (index $lim 2) "-" }}
                  read_timeout {{ index $lim 2 }}
        {{- end }}
        {{- if ne (index $lim 3) "-" }}
                  write_timeout {{ index $lim 3 }}
        {{- end }}
                }
              }
        {{- end }}
        {{- if $up }}
              reverse_proxy {{ $up }}{
                lb_policy {{ $lb }}
                # A dead node black-holes TCP; fail the dial fast, retry on another
                # upstream within the same request and sideline the dead one for 30s.
                # (Retries happen only for GETs or when the dial itself failed.)
                fail_duration 30s
                lb_try_duration 5s
                lb_try_interval 100ms
                # Stream responses as they come (live logs, SSE) instead of buffering.
                flush_interval -1
                # A reload (any app's deploy, sleep or wake) would close every
                # open websocket; let them end by themselves.
                stream_close_delay 24h
        {{- if $strip }}
                header_up X-Forwarded-Prefix {{ $pfx }}
        {{- end }}
                transport http {
                  dial_timeout {{ $dial }}
        {{- if ne (index $lim 2) "-" }}
                  read_timeout {{ index $lim 2 }}
        {{- end }}
        {{- if ne (index $lim 3) "-" }}
                  write_timeout {{ index $lim 3 }}
        {{- end }}
                }
              }
        {{- else if and $m.flotila_sleep $cpw }}
              # Waking up (no instance passes yet): the control plane's page.
              rewrite * /wake/_domain{path}
              reverse_proxy {{ $cpw }}{
                lb_try_duration 5s
                transport http {
                  dial_timeout 1s
                }
              }
        {{- else if $m.flotila_page_503 }}
              header Content-Type "text/html; charset=utf-8"
              header Cache-Control no-store
              respond "{{ template "flotila_error_page" $m.flotila_page_503 }}" 503
        {{- else }}
              respond "no healthy instance" 503
        {{- end }}
            }
          }
        {{- end }}{{ end }}
        {{- if not $root }}
        {{- /* No service takes the rest of the domain: the waking page while
               the one that does sleeps (SLEEPING), else the unknown app page. */}}
        {{- $asleep := false }}{{ range $sleeping | split " " }}{{ if eq (. | regexReplaceAll "=.*$" "" | trimSpace) $d }}{{ $asleep = true }}{{ end }}{{ end }}

          handle {
        {{- if and $asleep $cpw }}
            rewrite * /wake/_domain{path}
            reverse_proxy {{ $cpw }}{
              lb_try_duration 5s
              transport http {
                dial_timeout 1s
              }
            }
        {{- else }}
            import flotila_unknown
        {{- end }}
          }
        {{- end }}
        }
        {{- end }}
        {{- /* Redirect sites (redirect_from): a domain that is not a site. */}}
        {{- range services }}{{ if .Tags | contains "flotila" }}
        {{- range .Tags }}{{ if . | regexMatch "^flotila\\.redirect=[^ ]+ [^ ]+$" }}
        {{- $r := . | regexReplaceAll "^flotila\\.redirect=" "" | split " " }}{{ $d := index $r 0 }}{{ if not (scratch.Key (printf "site_%s" $d)) }}{{ scratch.Set (printf "site_%s" $d) true }}

        {{ $d }} {
        {{- template "flotila_tls" $d }}
          import flotila_guard
          redir https://{{ index $r 1 }}{uri} 308
        }
        {{- end }}{{ end }}{{ end }}{{ end }}{{ end }}
        {{- /* Sleeping services (server/sleep.go, SLEEPING: domain=app/service):
               their domains keep a site that sends every request to the
               control plane, which wakes the service and answers with a page
               that reloads itself. Once the service registers again, its own
               site above wins. */}}
        {{- range $sleeping | split " " }}{{ $d := . | regexReplaceAll "=.*$" "" | trimSpace }}{{ if and $d (not (scratch.Key (printf "site_%s" $d))) }}{{ scratch.Set (printf "site_%s" $d) true }}

        {{ $d }} {
        {{- template "flotila_tls" $d }}
          import flotila_guard
        {{- if $cpw }}
          rewrite * /wake/_domain{path}
          reverse_proxy {{ $cpw }}{
            lb_try_duration 5s
            transport http {
              dial_timeout 1s
            }
          }
        {{- else }}
          respond "asleep; the control plane is not running" 503
        {{- end }}
        }
        {{- end }}{{ end }}
        {{- /* Status pages with their own domain (server/statuspages.go): every
               path goes to the control plane's /status/_domain/..., which
               picks the page by the host. A domain an app already serves
               keeps the app. */}}
        {{- range $status | split " " }}{{ $d := . | trimSpace }}{{ if and $d (not (scratch.Key (printf "site_%s" $d))) }}{{ scratch.Set (printf "site_%s" $d) true }}

        {{ $d }} {
        {{- template "flotila_tls" $d }}
          import flotila_guard
          encode zstd gzip
        {{- $cp := "" }}{{ range service "flotila" }}{{ $cp = printf "%s%s:%d " $cp .Address .Port }}{{ end }}
        {{- if $cp }}
          rewrite * /status/_domain{path}
          reverse_proxy {{ $cp }}{
        {{- with $cpd }}
            header_up X-Flotila-Admin {{ . }}
        {{- end }}
            lb_try_duration 5s
            transport http {
              dial_timeout 1s
            }
          }
        {{- else }}
          respond "status page unavailable" 503
        {{- end }}
        }
        {{- end }}{{ end }}
        EOT
      }

      # Uploaded certificates (server/certs.go): slot <n> of the variable
      # nomad/jobs/flotila-edge/caddy, only this group's tasks read it (not
      # even the probe), chain and key in one file the Caddyfile's sites
      # load with "tls <file> <file>". The Caddyfile may stay the same when
      # a certificate is replaced, so a change reloads Caddy with --force.
      # The number of slots is store.EdgeCertSlots.
      dynamic "template" {
        for_each = range(16)
        content {
          destination = "secrets/certs/${template.value}.pem"
          perms       = "0600"
          change_mode = "script"
          change_script {
            command       = "/usr/bin/caddy"
            args          = ["reload", "--force", "--config", "/local/Caddyfile", "--adapter", "caddyfile"]
            timeout       = "20s"
            fail_on_error = false
          }
          data = <<-EOT
          {{- if nomadVarExists "nomad/jobs/flotila-edge/caddy" }}{{ with nomadVar "nomad/jobs/flotila-edge/caddy" }}{{ .cert_${template.value}.Value }}{{ end }}{{ end }}
          EOT
        }
      }

      resources {
        cpu    = 300
        memory = 256 + var.cache_mb
      }
    }
  }

  # Uptime checks from this node (server/edgechecks.go). A group of its own:
  # a failing probe never touches Caddy.
  group "probe" {
    network {
      mode = "host"
    }

    task "probe" {
      driver = "docker"

      # A Consul token for the template's service lookup when ACLs are on.
      consul {}

      config {
        image        = var.probe_image
        network_mode = "host"
        entrypoint   = ["/bin/sh", "/local/probe.sh"]
      }

      env {
        FLOTILA_NODE = "${node.unique.name}"
      }

      template {
        destination = "secrets/probe.env"
        env         = true
        change_mode = "restart"
        data        = <<-EOT
        {{- if nomadVarExists "nomad/jobs/flotila-edge/probe" }}{{ with nomadVar "nomad/jobs/flotila-edge/probe" }}
        FLOTILA_PROBE_TOKEN={{ .FLOTILA_PROBE_TOKEN.Value | toJSON }}
        FLOTILA_CONTROL_PLANE={{ .FLOTILA_CONTROL_PLANE.Value | toJSON }}
        {{- end }}{{ end }}
        {{- $cp := "" }}{{ range service "flotila" }}{{ $cp = printf "%s%s:%d " $cp .Address .Port }}{{ end }}
        FLOTILA_CP={{ $cp | toJSON }}
        EOT
      }

      # probe.sh begin (internal/server/edgechecks_test.go runs it)
      template {
        destination = "local/probe.sh"
        change_mode = "restart"
        data        = <<-EOT
        # The checks of this node: every 60 s from the control plane, one
        # line each: <id> <type> <interval> <timeout> <keyword base64|-> <target>
        # (type http-insecure: accept any certificate).
        # Each due check runs in the background; the results go back in one
        # request per round: <id> <curl exit> <status> <connect s> <total s>
        # <keyword 1|0|-> <error>. The control plane judges them.
        st=$FLOTILA_PROBE_DIR
        [ -n "$st" ] || st=/tmp/flotila-probe
        mkdir -p "$st/last"
        addrs=$FLOTILA_CONTROL_PLANE
        [ -n "$addrs" ] || addrs=$FLOTILA_CP
        fmt='%%{http_code} %%{time_connect} %%{time_total}'

        # ctl PATH CURL-ARGS...: to the first control plane that answers.
        ctl() {
          p=$1
          shift
          for a in $addrs; do
            case $a in *://*) ;; *) a=http://$a ;; esac
            if curl -fsS --max-time 15 -H "X-Flotila-Probe-Token: $FLOTILA_PROBE_TOKEN" \
              -H "X-Flotila-Node: $FLOTILA_NODE" "$@" "$a$p"; then
              return 0
            fi
          done
          return 1
        }

        # run ID TYPE TIMEOUT KEYWORD TARGET: one run, its line into results.
        run() {
          b=$st/body.$1
          e=$st/err.$1
          k=-
          if [ "$2" = tcp ]; then
            w=$(curl -sS --max-time "$3" -o /dev/null -w "$fmt" "telnet://$5" </dev/null 2>"$e")
            rc=$?
          else
            ins=
            [ "$2" != http-insecure ] || ins=-k
            w=$(curl -sS $ins -L --max-redirs 10 --max-time "$3" -A flotila-uptime -o "$b" -w "$fmt" "$5" 2>"$e")
            rc=$?
            if [ "$4" != - ]; then
              if grep -qF -- "$(printf %s "$4" | base64 -d)" "$b" 2>/dev/null; then k=1; else k=0; fi
            fi
          fi
          [ -n "$w" ] || w="000 0 0"
          msg=$(head -n 1 "$e" 2>/dev/null | tr -d '\r')
          rm -f "$b" "$e"
          echo "$1 $rc $w $k $msg" >>"$st/results"
        }

        fetched=0
        while :; do
          if [ -z "$FLOTILA_PROBE_TOKEN" ] || [ -z "$addrs" ]; then
            sleep 60
            continue
          fi
          now=$(date +%s)
          if [ $((now - fetched)) -ge 60 ] && ctl /_flotila/probe/checks >"$st/list.new"; then
            mv "$st/list.new" "$st/list"
            fetched=$now
          fi
          : >"$st/results"
          if [ -f "$st/list" ]; then
            while read -r id type every timeout kw target; do
              [ -n "$target" ] || continue
              last=$(cat "$st/last/$id" 2>/dev/null || echo 0)
              [ $((now - last)) -ge "$every" ] || continue
              echo "$now" >"$st/last/$id"
              run "$id" "$type" "$timeout" "$kw" "$target" &
            done <"$st/list"
            wait
          fi
          if [ -s "$st/results" ]; then
            ctl /_flotila/probe/results -H "Content-Type: text/plain" --data-binary "@$st/results" >/dev/null ||
              echo "probe: results not delivered" >&2
          fi
          [ -z "$FLOTILA_PROBE_ONCE" ] || exit 0
          sleep 10
        done
        EOT
      }
      # probe.sh end

      resources {
        cpu    = 50
        memory = 32
      }
    }
  }
}
