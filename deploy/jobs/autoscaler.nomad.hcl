# flotila app autoscaling: the Nomad Autoscaler, and the Prometheus it asks
# for requests per second.
#
# Apps with "autoscale" on a service get a scaling block (internal/render/
# scaling.go). The autoscaler reads CPU and memory of their allocations
# from Nomad (nomad-apm) and requests per second from this Prometheus, which
# scrapes only what that needs:
#  - the edge (Caddy, service flotila-edge-metrics): requests per host;
#  - the Nomad clients: one memory series per allocation, to count a
#    service's running instances (requests / instances = per instance);
#    with the allocated memory and the hosts' disk use, for the control
#    plane's alerts (memory_high, disk_high; internal/server/alerts.go),
#    which finds this Prometheus as Nomad service flotila-prometheus.
# It also keeps the metrics history the UI charts (internal/server/
# history.go): per node CPU, memory and disk; per allocation CPU, memory and
# restarts; per host at the edge requests, latency, status codes and bytes;
# and the apps' own metrics (a service's "metrics", internal/server/
# appmetrics.go).
# And the control plane itself (GET /metrics on each replica of Consul
# service "flotila", internal/server/cpmetrics.go) with the scrape token
# the control plane writes into nomad/jobs/flotila-autoscaler/autoscaler/
# prometheus (FLOTILA_METRICS_TOKEN); without that variable, not scraped.
# Targets come from the Consul catalog through templates: no Consul access
# from Prometheus itself. History is kept for var.retention (at most
# var.retention_size on disk) on a sticky ephemeral disk: it survives job
# updates and restarts, not the loss of its node.
#
# Cost: the edge histograms are the bulk, about 100 series per domain and
# status code; a cluster with 50 domains stays under 10k series, around
# 150 MB of memory and 500 MB of disk for 15 days.
#
# Optional variable nomad/jobs/flotila-autoscaler (namespace flotila-system):
#   NOMAD_CA   PEM of the Nomad CA: scrape the clients over HTTPS (install.sh
#              stores NOMAD_CACERT here)
#
# ACL: acl/flotila-autoscaler.hcl, applied to this job by install.sh.

variable "autoscaler_image" {
  type    = string
  default = "hashicorp/nomad-autoscaler:0.6.0"
}

variable "retention" {
  type    = string
  default = "15d"
}

variable "retention_size" {
  type    = string
  default = "1GB"
}

variable "prometheus_image" {
  type    = string
  default = "prom/prometheus:v3.16.0"
}

job "flotila-autoscaler" {
  priority = 55 # above apps, below databases (render/priority.go)
  namespace   = "flotila-system"
  datacenters = ["*"]
  meta = { flotila = "autoscaler" }

  group "autoscaler" {
    count = 1

    # The metrics history: kept across updates (sticky), moved along when
    # the allocation moves to another node (migrate).
    ephemeral_disk {
      sticky  = true
      migrate = true
      size    = 1500
    }

    network {
      port "prom" { to = 9090 }
    }

    # For the control plane's alerts (Nomad service discovery: the control
    # plane reads services, it has no Consul access).
    service {
      name     = "flotila-prometheus"
      provider = "nomad"
      port     = "prom"
    }

    task "prometheus" {
      driver = "docker"

      # A Consul token for the catalog reads below when Consul ACLs are on.
      consul {}

      config {
        image = var.prometheus_image
        ports = ["prom"]
        args = [
          "--config.file=/local/prometheus.yml",
          "--storage.tsdb.path=/alloc/data/prometheus",
          "--storage.tsdb.retention.time=${var.retention}",
          "--storage.tsdb.retention.size=${var.retention_size}",
          "--web.listen-address=:9090",
        ]
      }

      template {
        destination = "secrets/nomad-ca.pem"
        change_mode = "restart"
        data        = <<-EOT
        {{- if nomadVarExists "nomad/jobs/flotila-autoscaler" }}{{ with nomadVar "nomad/jobs/flotila-autoscaler" }}{{ .NOMAD_CA.Value }}{{ end }}{{ end }}
        EOT
      }

      # The control plane's scrape token; Prometheus reads the file at each
      # scrape, so a new token needs no restart. It runs as nobody, so the
      # file is readable to all inside the task (only its secrets/ has it).
      template {
        destination = "secrets/flotila-metrics-token"
        change_mode = "noop"
        perms       = "0444"
        data        = <<-EOT
        {{- if nomadVarExists "nomad/jobs/flotila-autoscaler/autoscaler/prometheus" }}{{ with nomadVar "nomad/jobs/flotila-autoscaler/autoscaler/prometheus" }}{{ .FLOTILA_METRICS_TOKEN.Value }}{{ end }}{{ end }}
        EOT
      }

      template {
        destination = "local/prometheus.yml"
        change_mode = "restart"
        data        = <<-EOT
        {{- $tls := false }}{{ if nomadVarExists "nomad/jobs/flotila-autoscaler" }}{{ with nomadVar "nomad/jobs/flotila-autoscaler" }}{{ if .NOMAD_CA.Value }}{{ $tls = true }}{{ end }}{{ end }}{{ end }}
        {{- $cp := false }}{{ if nomadVarExists "nomad/jobs/flotila-autoscaler/autoscaler/prometheus" }}{{ with nomadVar "nomad/jobs/flotila-autoscaler/autoscaler/prometheus" }}{{ if .FLOTILA_METRICS_TOKEN.Value }}{{ $cp = true }}{{ end }}{{ end }}{{ end }}
        global:
          scrape_interval: 15s
        scrape_configs:
          - job_name: edge
            file_sd_configs: [{files: [/local/edge.yml]}]
            metric_relabel_configs:
              # requests (scaling, charts), latency and status codes, bytes
              - {source_labels: [__name__], regex: "caddy_http_(requests_total|request_duration_seconds_(bucket|count)|re(quest|sponse)_size_bytes_sum)", action: keep}
        {{- range $kind, $name := (parseJSON `{"nomad-server": "server.global.nomad", "nomad-client": "client.global.nomad"}`) }}
          # Nomad agents ({{ $kind }}): per-allocation memory (instances,
          # memory_high), CPU and restarts; host CPU, memory and disk use
          # (disk_high).
          - job_name: {{ $kind }}
            metrics_path: /v1/metrics
            params: {format: [prometheus]}
            honor_labels: true
            file_sd_configs: [{files: [/local/{{ $kind }}.yml]}]
        {{- if $tls }}
            scheme: https
            tls_config: {ca_file: /secrets/nomad-ca.pem, server_name: {{ $name }}}
        {{- end }}
            metric_relabel_configs:
              - {source_labels: [__name__], regex: "nomad_client_allocs_(memory_(usage|allocated)|cpu_(total_ticks|allocated)|restart)|nomad_client_host_(disk_used_percent|cpu_total_percent|memory_(used|total))", action: keep}
        {{- end }}
          # Apps' own metrics (a service's "metrics"; internal/app/metrics.go):
          # the labels flotila_app, flotila_project, flotila_environment and
          # flotila_service come from the target; honor_labels stays off, so
          # an app's own labels of those names become exported_*. The limits
          # keep one app from filling this Prometheus.
          - job_name: apps
            file_sd_configs: [{files: [/local/apps.yml]}]
            sample_limit: 5000
            label_limit: 30
        {{- if $cp }}
          # The control plane's replicas (flotila_* metrics).
          - job_name: flotila
            authorization: {credentials_file: /secrets/flotila-metrics-token}
            file_sd_configs: [{files: [/local/flotila.yml]}]
            scrape_interval: 30s
        {{- end }}
        EOT
      }

      # Targets; Prometheus picks up changes on its own.
      template {
        destination = "local/edge.yml"
        change_mode = "noop"
        data        = <<-EOT
        - targets: [{{ range $i, $s := service "flotila-edge-metrics" }}{{ if $i }}, {{ end }}"{{ .Address }}:{{ .Port }}"{{ end }}]
        EOT
      }

      # Services with metrics (tag flotila.metrics, internal/render/
      # metrics.go): path, interval and labels from their meta.
      template {
        destination = "local/apps.yml"
        change_mode = "noop"
        data        = <<-EOT
        - targets: []
        {{- range services }}{{ if .Tags | contains "flotila.metrics" }}{{ range service .Name }}{{ if .Tags | contains "flotila.metrics" }}
        - targets: ["{{ .Address }}:{{ .Port }}"]
          labels:
            __metrics_path__: {{ or .ServiceMeta.flotila_metrics_path "/metrics" | toJSON }}
            __scrape_interval__: {{ or .ServiceMeta.flotila_metrics_interval "30s" | toJSON }}
            flotila_app: {{ .ServiceMeta.flotila_app | toJSON }}
            flotila_project: {{ .ServiceMeta.flotila_project | toJSON }}
            flotila_environment: {{ .ServiceMeta.flotila_environment | toJSON }}
            flotila_service: {{ .ServiceMeta.flotila_service | toJSON }}
        {{- end }}{{ end }}{{ end }}{{ end }}
        EOT
      }

      # The control plane's replicas (healthy instances of service flotila).
      template {
        destination = "local/flotila.yml"
        change_mode = "noop"
        data        = <<-EOT
        - targets: [{{ range $i, $s := service "flotila" }}{{ if $i }}, {{ end }}"{{ .Address }}:{{ .Port }}"{{ end }}]
        EOT
      }

      # A node that is a server and a client answers with the server
      # certificate: list it under the servers only.
      template {
        destination = "local/nomad-server.yml"
        change_mode = "noop"
        data        = <<-EOT
        - targets: [{{ range $i, $s := service "http.nomad" }}{{ if $i }}, {{ end }}"{{ .Address }}:{{ .Port }}"{{ end }}]
        EOT
      }

      template {
        destination = "local/nomad-client.yml"
        change_mode = "noop"
        data        = <<-EOT
        {{- $servers := " " }}{{ range service "http.nomad" }}{{ $servers = printf "%s%s:%d " $servers .Address .Port }}{{ end }}
        - targets: [{{ $n := 0 }}{{ range service "http.nomad-client" }}{{ $a := printf "%s:%d" .Address .Port }}
        {{- if not ($servers | regexMatch (printf " %s " ($a | replaceAll "." "\\."))) }}{{ if $n }}, {{ end }}"{{ $a }}"{{ $n = 1 }}{{ end }}{{ end }}]
        EOT
      }

      resources {
        cpu    = 200
        memory = 384
      }
    }

    task "autoscaler" {
      driver = "docker"

      config {
        image   = var.autoscaler_image
        command = "nomad-autoscaler"
        args    = ["agent", "-config", "/local/autoscaler.hcl"]
      }

      # Talks to Nomad through the task API socket with this job's workload
      # identity (policy acl/flotila-autoscaler.hcl).
      identity {
        env = true
      }

      env {
        NOMAD_ADDR = "unix://${NOMAD_SECRETS_DIR}/api.sock"
      }

      template {
        destination = "local/autoscaler.hcl"
        change_mode = "restart"
        data        = <<-EOT
        log_level = "info"

        nomad {
          namespace = "default"
        }

        apm "prometheus" {
          driver = "prometheus"
          config = {
            address = "http://{{ env "NOMAD_ADDR_prom" }}"
          }
        }

        policy {
          default_cooldown            = "2m"
          default_evaluation_interval = "30s"
        }
        EOT
      }

      resources {
        cpu    = 100
        memory = 64
      }
    }
  }
}
