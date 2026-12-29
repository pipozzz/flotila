# flotila control plane: stateless, run >= 2 replicas.
# Talks to Nomad through the task API socket with its workload identity, so
# no long-lived token. Bind the ACL policy first (see deploy/install.sh):
#   nomad acl policy apply -namespace default -job flotila flotila-cp deploy/acl/flotila-cp.hcl
#
# Variable nomad/jobs/flotila: FLOTILA_TOKEN (the root API token; required:
# the control plane refuses to start without it; bootstrap.sh --rotate-token
# replaces it, and this template restarts the replicas with it), optional
# FLOTILA_METRICS_TOKEN (the scrape token of /metrics; else generated),
# optional FLOTILA_TRUSTED_PROXIES (more proxies trusted to set
# X-Forwarded-For for token IP allowlists, CIDRs space separated).

variable "image" {
  type = string
}

# Registry git builds push to, e.g. registry.example.com. Empty disables builds.
variable "registry_insecure" {
  type        = bool
  default     = false
  description = "Push builds over plain HTTP (a registry on a private network)."
}

variable "registry" {
  type    = string
  default = ""
}

# Admin UI/API hostname routed through the edge. Empty: not exposed.
variable "domain" {
  type    = string
  default = ""
}

job "flotila" {
  priority = 55 # above apps, below databases (render/priority.go)
  datacenters = ["*"]
  meta = { flotila = "control-plane" }

  group "api" {
    count = 2

    spread {
      attribute = "${node.unique.id}"
    }

    # One replica at a time. The first new replica migrates the data (with
    # a backup first); until it is healthy the old ones keep serving, and
    # once the data is migrated they only read (writes: 503, Retry-After).
    update {
      max_parallel      = 1
      health_check      = "checks"
      min_healthy_time  = "10s"
      healthy_deadline  = "15m"
      progress_deadline = "20m"
      auto_revert       = true
    }

    network {
      port "http" { to = 8080 }
    }

    service {
      name     = "flotila"
      provider = "consul"
      port     = "http"
      tags     = concat(["flotila"], var.domain == "" ? [] : ["flotila.domain=${var.domain}"])
      check {
        type     = "http"
        path     = "/healthz"
        interval = "10s"
        timeout  = "2s"
      }
    }

    task "flotila" {
      driver = "docker"

      config {
        image = var.image
        ports = ["http"]
      }

      identity {
        env = true
      }

      env {
        NOMAD_ADDR       = "unix://${NOMAD_SECRETS_DIR}/api.sock"
        FLOTILA_REGISTRY          = var.registry
        FLOTILA_REGISTRY_INSECURE = var.registry_insecure
        # The trace collector listens here (the control plane's own traces).
        FLOTILA_OTEL_HOST = "${attr.driver.docker.bridge_ip}"
      }

      template {
        destination = "secrets/flotila.env"
        env         = true
        data        = <<-EOT
        {{ with nomadVar "nomad/jobs/flotila" }}FLOTILA_TOKEN={{ .FLOTILA_TOKEN | toJSON }}
        {{ if .FLOTILA_METRICS_TOKEN.Value }}FLOTILA_METRICS_TOKEN={{ .FLOTILA_METRICS_TOKEN | toJSON }}{{ end }}
        {{ if .FLOTILA_TRUSTED_PROXIES.Value }}FLOTILA_TRUSTED_PROXIES={{ .FLOTILA_TRUSTED_PROXIES | toJSON }}{{ end }}{{ end }}
        EOT
      }

      resources {
        cpu    = 200
        memory = 128
      }
    }
  }
}
