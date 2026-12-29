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
# Surviving a machine: with a bucket and var.domain alone (no address) Nomad
# may start it anywhere ("Survive a machine failure" in its settings,
# internal/server/registry_float.go).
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

variable "copy_image" {
  type        = string
  default     = "rclone/rclone:1.71.2"
  description = "Copies the images from the disk to the bucket when S3 storage is turned on."
}

job "flotila-registry" {
  priority = 55 # above apps, below databases (render/priority.go)
  datacenters = ["*"]
  meta        = { flotila = "registry" }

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

    # Bound to a machine, its images are there: after an outage the same
    # instance starts again with them. Without this Nomad gives it up for
    # lost and starts an empty one on the machine that came back.
    dynamic "disconnect" {
      for_each = var.address != "" ? ["8760h"] : []
      content {
        lost_after = disconnect.value
        replace    = false
        reconcile  = "keep_original"
      }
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

    # Images kept on the disk until S3 storage was turned on: into the
    # bucket (zot keeps the same files in both), then off the disk. Nothing
    # to do on every other start. A failed copy keeps the disk and is tried
    # again.
    task "copy" {
      driver = "docker"

      lifecycle {
        hook = "prestart"
      }

      config {
        image      = var.copy_image
        entrypoint = ["/bin/sh", "-c"]
        args = [<<-EOT
          set -e
          dir=/alloc/data/zot
          [ -n "$BUCKET" ] && [ -d "$dir" ] || exit 0
          [ -n "$(find "$dir" -name index.json | head -n 1)" ] || exit 0
          echo "copying the registry's images from this machine to the bucket $BUCKET"
          touch /tmp/rclone.conf
          rclone --config /tmp/rclone.conf copy "$dir" "s3:$BUCKET/zot/zot" --ignore-existing --exclude '/meta.db*' --transfers 4 --stats 30s --stats-one-line -v
          rm -rf "$dir"
          echo "done"
        EOT
        ]
      }

      template {
        destination = "secrets/s3.env"
        env         = true
        change_mode = "noop"
        data        = <<-EOT
        {{ if nomadVarExists "nomad/jobs/flotila-registry" }}{{ with nomadVar "nomad/jobs/flotila-registry" }}{{ range .Tuples }}{{ scratch.Set .K .V }}{{ end }}{{ end }}{{ end }}
        {{- if scratch.Key "REGISTRY_STORAGE_S3_BUCKET" }}
        BUCKET={{ scratch.Get "REGISTRY_STORAGE_S3_BUCKET" | toJSON }}
        RCLONE_CONFIG_S3_TYPE=s3
        RCLONE_CONFIG_S3_NO_CHECK_BUCKET=true
        RCLONE_CONFIG_S3_REGION={{ if scratch.Key "REGISTRY_STORAGE_S3_REGION" }}{{ scratch.Get "REGISTRY_STORAGE_S3_REGION" | toJSON }}{{ else }}us-east-1{{ end }}
        {{- if scratch.Key "REGISTRY_STORAGE_S3_REGIONENDPOINT" }}
        RCLONE_CONFIG_S3_PROVIDER=Other
        RCLONE_CONFIG_S3_FORCE_PATH_STYLE=true
        RCLONE_CONFIG_S3_ENDPOINT={{ scratch.Get "REGISTRY_STORAGE_S3_REGIONENDPOINT" | toJSON }}
        {{- else }}
        RCLONE_CONFIG_S3_PROVIDER=AWS
        {{- end }}
        {{- if scratch.Key "REGISTRY_STORAGE_S3_ACCESSKEY" }}
        RCLONE_CONFIG_S3_ACCESS_KEY_ID={{ scratch.Get "REGISTRY_STORAGE_S3_ACCESSKEY" | toJSON }}
        RCLONE_CONFIG_S3_SECRET_ACCESS_KEY={{ scratch.Get "REGISTRY_STORAGE_S3_SECRETKEY" | toJSON }}
        {{- else }}
        RCLONE_CONFIG_S3_ENV_AUTH=true
        {{- end }}
        {{- end }}
        EOT
      }

      resources {
        cpu    = 300
        memory = 256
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
