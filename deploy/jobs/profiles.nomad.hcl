# flotila continuous profiling: Pyroscope (single binary), the store the
# apps' Pyroscope SDKs and agents push profiles to and the control plane
# reads flame graphs from (internal/server/profiles.go). While this job
# runs, deploys give every service PYROSCOPE_SERVER_ADDRESS (this node's
# address and the static port below), PYROSCOPE_APPLICATION_NAME
# (<app id>--<service>, the service_name label flotila selects by) and
# PYROSCOPE_LABELS.
#
# Reachability: the port is on the node's address, so the apps on every
# node can push to it; the host firewall bootstrap.sh installs lets in
# only the cluster's private network. It is a Nomad service, never in the
# Consul catalog the edge routes from, so no domain reaches it. Pyroscope
# has no authentication of its own: like central logs and tracing, any
# workload in the cluster can reach it (the UI and the API read it only
# through the control plane, scoped by project).
#
# History lives on a sticky ephemeral disk: it survives job updates and
# restarts and moves with the allocation, but not the loss of its node.
# If the allocation moves to another node, redeploy the apps to give
# them the new address.

variable "image" {
  type    = string
  default = "grafana/pyroscope:2.5.1"
}

variable "retention" {
  type    = string
  default = "7d"
}

# The port apps push to (static, so restarts keep the address).
variable "port" {
  type    = number
  default = 4040
}

# Disk reserved for the profiles.
variable "max_disk_mb" {
  type    = number
  default = 4000
}

job "flotila-profiles" {
  priority = 55 # above apps, below databases (render/priority.go)
  namespace   = "flotila-system"
  datacenters = ["*"]
  meta = { flotila = "profiles" }

  group "store" {
    count = 1

    ephemeral_disk {
      sticky  = true
      migrate = true
      size    = var.max_disk_mb + 500
    }

    network {
      port "http" {
        static = var.port
        to     = 4040
      }
    }

    service {
      name     = "flotila-profiles"
      provider = "nomad"
      port     = "http"

      check {
        type     = "http"
        path     = "/ready"
        interval = "10s"
        timeout  = "3s"
      }
    }

    task "pyroscope" {
      driver = "docker"

      config {
        image = var.image
        ports = ["http"]
        # The data directories are relative (./data, ./data/v2/...): on the
        # sticky disk. /alloc/data is 0777, so the image's non-root user
        # (pyroscope, 10001) can write it.
        work_dir = "/alloc/data"
        args = [
          "-target=all",
          "-server.http-listen-port=4040",
          "-retention-period=${var.retention}",
          "-log.level=warn",
          # No anonymous usage reports to Grafana Labs from the cluster.
          "-usage-stats.enabled=false",
        ]
      }

      resources {
        cpu    = 300
        memory = 768
      }
    }
  }
}
