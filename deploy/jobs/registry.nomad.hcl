# Image registry for git builds. Stateless with S3 storage, so it runs HA.
# Exposed through the edge (TLS) at var.domain, so nodes pull over HTTPS.
#
# Variable nomad/jobs/flotila-registry (namespace default):
#   REGISTRY_HTTP_SECRET            same on all replicas (required for count > 1)
#   REGISTRY_STORAGE_S3_BUCKET / _REGION / _REGIONENDPOINT / _ACCESSKEY / _SECRETKEY
#   HTPASSWD                        bcrypt htpasswd line(s); enables auth
# Then set REGISTRY_AUTH (base64 user:pass) in nomad/jobs of flotila-system
# for pushes, and docker auth on nodes for pulls.

variable "domain" {
  type = string
}

variable "count" {
  type    = number
  default = 2
}

job "flotila-registry" {
  datacenters = ["*"]
  meta = { flotila = "registry" }

  group "registry" {
    count = var.count

    spread {
      attribute = "${node.unique.id}"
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
      check {
        type     = "http"
        path     = "/"
        interval = "10s"
        timeout  = "2s"
      }
    }

    task "registry" {
      driver = "docker"

      config {
        image = "registry:2.8.3"
        ports = ["http"]
      }

      env {
        REGISTRY_STORAGE                 = "s3"
        REGISTRY_STORAGE_DELETE_ENABLED  = "true"
      }

      template {
        destination = "secrets/registry.env"
        env         = true
        data        = <<-EOT
        {{ with nomadVar "nomad/jobs/flotila-registry" }}{{ range .Tuples }}{{ if ne .K "HTPASSWD" }}{{ .K }}={{ .V | toJSON }}
        {{ end }}{{ end }}{{ range .Tuples }}{{ if eq .K "HTPASSWD" }}REGISTRY_AUTH=htpasswd
        REGISTRY_AUTH_HTPASSWD_REALM=flotila
        REGISTRY_AUTH_HTPASSWD_PATH=/secrets/htpasswd
        {{ end }}{{ end }}{{ end }}
        EOT
      }

      template {
        destination = "secrets/htpasswd"
        data        = <<-EOT
        {{ with nomadVar "nomad/jobs/flotila-registry" }}{{ range .Tuples }}{{ if eq .K "HTPASSWD" }}{{ .V }}{{ end }}{{ end }}{{ end }}
        EOT
      }

      resources {
        cpu    = 200
        memory = 256
      }
    }
  }
}
