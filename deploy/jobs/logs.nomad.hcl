# flotila central logs: VictoriaLogs, the store the log collector
# (jobs/log-collector.nomad.hcl, Vector on every node) sends the containers'
# output to, and the control plane searches (internal/server/logsearch.go).
#
# Why VictoriaLogs: one small binary with its own disk format, retention by
# time and by disk use, full-text search, filters on fields and a live tail
# API; it runs in a few hundred MB of memory, unlike Loki (several
# components, object storage) or Elasticsearch/OpenSearch (JVM, GBs).
#
# History lives on a sticky ephemeral disk: it survives job updates and
# restarts and moves with the allocation, but not the loss of its node.
# It is found by the control plane and the collectors as Nomad service
# flotila-logs.

variable "image" {
  type    = string
  default = "victoriametrics/victoria-logs:v1.55.0"
}

variable "retention" {
  type    = string
  default = "7d"
}

# Oldest days are dropped beyond this much disk.
variable "max_disk_mb" {
  type    = number
  default = 8000
}

job "flotila-logs" {
  priority = 55 # above apps, below databases (render/priority.go)
  namespace   = "flotila-system"
  datacenters = ["*"]
  meta = { flotila = "logs" }

  group "store" {
    count = 1

    ephemeral_disk {
      sticky  = true
      migrate = true
      size    = var.max_disk_mb + 500
    }

    network {
      port "http" { to = 9428 }
    }

    service {
      name     = "flotila-logs"
      provider = "nomad"
      port     = "http"

      check {
        type     = "http"
        path     = "/health"
        interval = "10s"
        timeout  = "3s"
      }
    }

    task "victorialogs" {
      driver = "docker"

      config {
        image = var.image
        ports = ["http"]
        args = [
          "-storageDataPath=/alloc/data/victorialogs",
          "-retentionPeriod=${var.retention}",
          "-retention.maxDiskSpaceUsageBytes=${var.max_disk_mb}MiB",
          "-httpListenAddr=:9428",
          "-loggerLevel=WARN",
        ]
      }

      resources {
        cpu    = 300
        memory = 512
      }
    }
  }
}
