# flotila tracing: VictoriaTraces, the store the trace collector
# (jobs/trace-collector.nomad.hcl, an OpenTelemetry Collector on every
# node) sends the apps' spans to, and the control plane searches
# (internal/server/traces.go).
#
# Why VictoriaTraces: the same small single binary and disk format as
# VictoriaLogs (jobs/logs.nomad.hcl), spans are fields queried with LogsQL,
# retention by time and by disk use; Jaeger or Tempo need more parts
# (Cassandra/Elasticsearch, or object storage and several components).
#
# History lives on a sticky ephemeral disk: it survives job updates and
# restarts and moves with the allocation, but not the loss of its node.
# It is found by the control plane and the collectors as Nomad service
# flotila-traces.

variable "image" {
  type    = string
  default = "victoriametrics/victoria-traces:v0.13.0"
}

variable "retention" {
  type    = string
  default = "7d"
}

# Oldest days are dropped beyond this much disk.
variable "max_disk_mb" {
  type    = number
  default = 4000
}

job "flotila-traces" {
  priority = 55 # above apps, below databases (render/priority.go)
  namespace   = "flotila-system"
  datacenters = ["*"]
  meta = { flotila = "traces" }

  group "store" {
    count = 1

    ephemeral_disk {
      sticky  = true
      migrate = true
      size    = var.max_disk_mb + 500
    }

    network {
      port "http" { to = 10428 }
    }

    service {
      name     = "flotila-traces"
      provider = "nomad"
      port     = "http"

      check {
        type     = "http"
        path     = "/health"
        interval = "10s"
        timeout  = "3s"
      }
    }

    task "victoriatraces" {
      driver = "docker"

      config {
        image = var.image
        ports = ["http"]
        args = [
          "-storageDataPath=/alloc/data/victoriatraces",
          "-retentionPeriod=${var.retention}",
          "-retention.maxDiskSpaceUsageBytes=${var.max_disk_mb}MiB",
          "-httpListenAddr=:10428",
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
