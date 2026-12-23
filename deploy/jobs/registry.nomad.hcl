# Image registry for git builds: zot (https://zotregistry.dev), one
# instance. Storage is S3-compatible (AWS S3, Cloudflare R2, Backblaze B2,
# MinIO, ...) or, without a bucket, the allocation's sticky disk (a single
# node, tests). Which build images stay is flotila's choice (build image
# retention: the newest per app plus those in use, deleted by digest
# through the API); zot keeps every tag, drops untagged manifests and
# garbage-collects the blobs nothing points to while it serves. One
# instance because zot's replicas on one bucket need its scale-out cluster
# (fixed members, a shared cache); a restart pauses builds and new pulls
# for a moment, running apps are not affected.
#
# Reached at var.address, a private IP:port of a node (bootstrap.sh: the
# first node's private address, port 5000): the job runs on the node with
# that IP and binds the port there, plain HTTP inside the cluster's private
# network (the host firewall keeps it off the public interface; every
# node's Docker lists it in insecure-registries). And/or through the edge
# (TLS) at var.domain. Builds push to the address when there is one.
#
# Variable nomad/jobs/flotila-registry (namespace default), set by flotila
# (the Components page's Storage settings, or its setup after install.sh)
# or by hand:
#   REGISTRY_STORAGE_S3_BUCKET / _REGION / _REGIONENDPOINT / _ACCESSKEY / _SECRETKEY
#   HTPASSWD                        bcrypt htpasswd lines; enables auth.
#   ACCESS_CONTROL                  zot's accessControl as JSON, written by
#                                   flotila: the shared "flotila" login does
#                                   everything, "flotila-pull" reads, each
#                                   project's logins only its repositories
#                                   (<project>--*). Without it "flotila"
#                                   pushes and every other user reads.
#
# zot reloads its config and htpasswd files when they change, so new
# project logins and access rules apply without a restart; a change of
# anything else (storage, auth on or off) restarts the task (the
# restart.env template).

variable "domain" {
  type        = string
  default     = ""
  description = "Domain the edge serves the registry on (TLS); empty: not through the edge."
}

variable "address" {
  type        = string
  default     = ""
  description = "Private IP:port of a node: the registry runs there and builds push to it over plain HTTP (bootstrap.sh sets the first node's)."
}

variable "disk_mb" {
  type        = number
  default     = 2000
  description = "Disk reserved for the images on the node without S3 storage (MB; Nomad's accounting, not a limit: retention keeps it in check)."
}

variable "image" {
  type    = string
  default = "ghcr.io/project-zot/zot:v2.1.24"
}

job "flotila-registry" {
  datacenters = ["*"]
  meta = { flotila = "registry" }

  group "registry" {
    count = 1

    # The node whose private address builds push to.
    dynamic "constraint" {
      for_each = var.address != "" ? [split(":", var.address)[0]] : []
      content {
        attribute = "$${attr.unique.network.ip-address}"
        value     = constraint.value
      }
    }

    # Without S3 the images live here; sticky keeps them across updates.
    ephemeral_disk {
      sticky  = true
      migrate = true
      size    = var.disk_mb
    }

    update {
      max_parallel = 1
      auto_revert  = true
    }

    network {
      # A static port on the address, else a dynamic one (the edge's).
      dynamic "port" {
        for_each = var.address != "" ? [split(":", var.address)[1]] : []
        labels   = ["http"]
        content {
          static = port.value
          to     = 5000
        }
      }
      dynamic "port" {
        for_each = var.address != "" ? [] : [5000]
        labels   = ["http"]
        content {
          to = port.value
        }
      }
    }

    service {
      name     = "flotila-registry"
      provider = "consul"
      port     = "http"
      tags     = concat(["flotila"], var.domain != "" ? ["flotila.domain=${var.domain}"] : [])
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
        change_mode = "noop" # zot reloads it; restart.env restarts on the rest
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
                "keepTags": [{ "patterns": [".*"] }]
              }]
            }
          },
          "http": {
            "address": "0.0.0.0",
            "port": "5000",
            "realm": "flotila",
            {{- if scratch.Key "HTPASSWD" }}
            "auth": { "htpasswd": { "path": "/secrets/htpasswd" } },
            {{- if scratch.Key "ACCESS_CONTROL" }}
            "accessControl": {{ scratch.Get "ACCESS_CONTROL" }},
            {{- else }}
            "accessControl": { "repositories": { "**": {
              "policies": [{ "users": ["flotila"], "actions": ["read", "create", "update", "delete"] }],
              "defaultPolicy": ["read"]
            } } },
            {{- end }}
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
        change_mode = "noop" # zot watches it
        data        = <<-EOT
        {{ if nomadVarExists "nomad/jobs/flotila-registry" }}{{ with nomadVar "nomad/jobs/flotila-registry" }}{{ range .Tuples }}{{ if eq .K "HTPASSWD" }}{{ .V }}{{ end }}{{ end }}{{ end }}{{ end }}
        EOT
      }

      # What zot does not reload: the storage settings (hashed) and
      # whether auth is on. A change here restarts the task, which then
      # reads the config.json rendered with it.
      template {
        destination = "secrets/restart.env"
        change_mode = "restart"
        data        = <<-EOT
        {{ if nomadVarExists "nomad/jobs/flotila-registry" }}{{ with nomadVar "nomad/jobs/flotila-registry" }}{{ range .Tuples }}{{ if eq .K "HTPASSWD" }}AUTH=on
        {{ else if ne .K "ACCESS_CONTROL" }}{{ .K }}={{ .V | sha256Hex }}
        {{ end }}{{ end }}{{ end }}{{ end }}
        EOT
      }

      resources {
        cpu    = 300
        memory = 384
      }
    }
  }
}
