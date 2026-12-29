# flotila tracing: the collector, an OpenTelemetry Collector on every
# node. Apps send OTLP to it (flotila sets OTEL_EXPORTER_OTLP_ENDPOINT
# in every service while this job runs); it forwards the spans to the
# store (jobs/traces.nomad.hcl, Nomad service flotila-traces).
#
# It listens on the node's Docker bridge address (attribute
# driver.docker.bridge_ip, usually 172.17.0.1), ports 4318 (OTLP/HTTP)
# and 4317 (OTLP/gRPC): reachable from the containers on that node, not
# from other machines. A host firewall must let containers reach those
# ports on the bridge (Docker's own rules do; a default-deny INPUT
# policy needs a rule for docker0).
#
# Delivery: spans wait in a memory queue while the store is away
# (restarts, moves) and are retried; beyond the queue they are dropped.

variable "image" {
  type    = string
  default = "otel/opentelemetry-collector:0.167.0"
}

job "flotila-trace-collector" {
  priority = 55 # above apps, below databases (render/priority.go)
  namespace   = "flotila-system"
  datacenters = ["*"]
  type        = "system"
  meta = { flotila = "trace-collector" }

  group "collector" {
    task "otelcol" {
      driver = "docker"

      config {
        image        = var.image
        network_mode = "host"
        args         = ["--config", "/local/otelcol.yaml"]
      }

      env {
        OTLP_HOST = "${attr.driver.docker.bridge_ip}"
      }

      template {
        destination = "local/otelcol.yaml"
        change_mode = "restart"
        # The store's address ({{ }} is Nomad's template; ${env:...} the
        # collector's own).
        data = <<-EOT
        receivers:
          otlp:
            protocols:
              http: {endpoint: "$${env:OTLP_HOST}:4318"}
              grpc: {endpoint: "$${env:OTLP_HOST}:4317"}
        processors:
          memory_limiter: {check_interval: 1s, limit_mib: 100, spike_limit_mib: 25}
        exporters:
          otlphttp:
        {{- $addr := "127.0.0.1:1" }}{{ range $i, $s := nomadService "flotila-traces" }}{{ if eq $i 0 }}{{ $addr = printf "%s:%d" .Address .Port }}{{ end }}{{ end }}
            endpoint: "http://{{ $addr }}/insert/opentelemetry"
            sending_queue: {enabled: true, queue_size: 2000}
            retry_on_failure: {enabled: true, max_elapsed_time: 5m}
        service:
          telemetry:
            logs: {level: warn}
          pipelines:
            traces: {receivers: [otlp], processors: [memory_limiter], exporters: [otlphttp]}
        EOT
      }

      resources {
        cpu    = 100
        memory = 128
      }
    }
  }
}
