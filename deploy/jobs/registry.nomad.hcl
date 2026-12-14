# Image registry for git builds: zot (https://zotregistry.dev), one
# instance. Storage is S3-compatible (AWS S3, Cloudflare R2, Backblaze B2,
# MinIO, ...) or, without a bucket, the allocation's sticky disk (a single
# node, tests). Garbage collection and retention run inside zot while it
# serves. One instance because zot's replicas on one bucket need its
# scale-out cluster (fixed members, a shared cache); a restart pauses builds
# and new pulls for a moment, running apps are not affected.
# Exposed through the edge (TLS) at var.domain, so nodes pull over HTTPS.
#
# Variable nomad/jobs/flotila-registry (namespace default), set by the
# Components page (Registry storage) or by hand:
#   REGISTRY_STORAGE_S3_BUCKET / _REGION / _REGIONENDPOINT / _ACCESSKEY / _SECRETKEY
#   HTPASSWD                        bcrypt htpasswd line(s); enables auth

variable "domain" {
  type        = string
  description = "Domain the edge serves the registry on (TLS); builds push and nodes pull there."
}

variable "image" {
  type    = string
  default = "ghcr.io/project-zot/zot:v2.1.24"
}

# Retention: tags kept per repository (the most recently pushed) ...
variable "keep_tags" {
  type    = number
  default = 20
}

# ... plus tags pulled within this many days (images apps still start).
variable "keep_pulled_days" {
  type    = number
  default = 30
}

job "flotila-registry" {
  datacenters = ["*"]
  meta = { flotila = "registry" }

  group "registry" {
    count = 1

    # Without S3 the images live here; sticky keeps them across updates.
    ephemeral_disk {
      sticky  = true
      migrate = true
      size    = 10000
    }

    update {
      max_parallel = 1
      auto_revert  = true
    }

    network {
      port "http" { to = 5000 }
    }

    service {
      name     = "flotila-registry"
      provider = "consul"
      port     = "http"
      tags     = ["flotila", "flotila.domain=${var.domain}"]
      # zot has no health endpoint, and /v2/ answers 401 with auth on.
      check {
        type     = "tcp"
        interval = "10s"
        timeout  = "2s"
      }
    }

    task "registry" {
      driver = "docker"

      config {
        image = var.image
        args  = ["serve", "/local/config.json"]
        ports = ["http"]
      }

      template {
        destination = "local/config.json"
        change_mode = "restart"
        data        = <<-EOT
        {{- if nomadVarExists "nomad/jobs/flotila-registry" }}{{ with nomadVar "nomad/jobs/flotila-registry" }}{{ range .Tuples }}{{ scratch.Set .K .V }}{{ end }}{{ end }}{{ end -}}
        {
          "distSpecVersion": "1.1.0",
          "storage": {
            "rootDirectory": "/alloc/data/zot",
            "dedupe": false,
            "gc": true,
            "gcDelay": "1h",
            "gcInterval": "6h",
            {{- if scratch.Key "REGISTRY_STORAGE_S3_BUCKET" }}
            "storageDriver": {
              "name": "s3",
              "rootdirectory": "/zot",
              "bucket": {{ scratch.Get "REGISTRY_STORAGE_S3_BUCKET" | toJSON }},
              "region": {{ if scratch.Key "REGISTRY_STORAGE_S3_REGION" }}{{ scratch.Get "REGISTRY_STORAGE_S3_REGION" | toJSON }}{{ else }}"us-east-1"{{ end }},
              {{- if scratch.Key "REGISTRY_STORAGE_S3_REGIONENDPOINT" }}
              "regionendpoint": {{ scratch.Get "REGISTRY_STORAGE_S3_REGIONENDPOINT" | toJSON }},
              "forcepathstyle": true,
              {{- end }}
              {{- if scratch.Key "REGISTRY_STORAGE_S3_ACCESSKEY" }}
              "accesskey": {{ scratch.Get "REGISTRY_STORAGE_S3_ACCESSKEY" | toJSON }},
              "secretkey": {{ scratch.Get "REGISTRY_STORAGE_S3_SECRETKEY" | toJSON }},
              {{- end }}
              "secure": true
            },
            {{- end }}
            "retention": {
              "delay": "24h",
              "policies": [{
                "repositories": ["**"],
                "deleteUntagged": true,
                "keepTags": [{
                  "patterns": [".*"],
                  "mostRecentlyPushedCount": ${var.keep_tags},
                  "pulledWithin": "${var.keep_pulled_days * 24}h"
                }]
              }]
            }
          },
          "http": {
            "address": "0.0.0.0",
            "port": "5000",
            "realm": "flotila",
            {{- if scratch.Key "HTPASSWD" }}
            "auth": { "htpasswd": { "path": "/secrets/htpasswd" } },
            "accessControl": { "repositories": { "**": { "defaultPolicy": ["read", "create", "update", "delete"] } } },
            {{- end }}
            "compat": ["docker2s2"]
          },
          "log": { "level": "info" },
          "extensions": { "search": { "enable": true }, "ui": { "enable": false } }
        }
        EOT
      }

      template {
        destination = "secrets/htpasswd"
        change_mode = "restart"
        data        = <<-EOT
        {{ if nomadVarExists "nomad/jobs/flotila-registry" }}{{ with nomadVar "nomad/jobs/flotila-registry" }}{{ range .Tuples }}{{ if eq .K "HTPASSWD" }}{{ .V }}{{ end }}{{ end }}{{ end }}{{ end }}
        EOT
      }

      resources {
        cpu    = 300
        memory = 512
      }
    }
  }
}
