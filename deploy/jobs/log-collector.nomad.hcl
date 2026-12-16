# flotila central logs: the collector, Vector on every node. It reads the
# output of the containers Nomad runs from the Docker API and sends it to
# the store (jobs/logs.nomad.hcl, Nomad service flotila-logs), with fields
# for searching: namespace, job, group, task, alloc, node, stream, level,
# project / environment / app from the job ID (<project>--<env>--<name>),
# and trace_id from JSON lines that carry one (trace_id, traceId, traceID,
# otelTraceID or trace.id: 32 hex digits), linking a line to its trace.
#
# The job, group and task names come from the containers' labels: Nomad
# clients need them in their docker plugin config (bootstrap.sh sets it):
#
#   plugin "docker" {
#     config {
#       extra_labels = ["job_name", "task_group_name", "task_name", "namespace", "node_name"]
#     }
#   }
#
# Containers without them (not started by such a client) are skipped.
# Reading the Docker API needs the Docker socket (read-only bind mount;
# the docker plugin's volumes must be enabled, as bootstrap.sh does): the
# socket gives this task control of Docker on its node, like the Nomad
# client itself has.
#
# Delivery: lines wait in memory while the store is away (restarts,
# moves); beyond the buffer the newest are dropped. Vector remembers what
# it read per container (/alloc/data), so a restart of the collector does
# not resend.

variable "image" {
  type    = string
  default = "timberio/vector:0.63.0-alpine"
}

job "flotila-log-collector" {
  namespace   = "flotila-system"
  datacenters = ["*"]
  type        = "system"
  meta = { flotila = "log-collector" }

  group "collector" {
    task "vector" {
      driver = "docker"

      config {
        image        = var.image
        network_mode = "host"
        args         = ["--config", "/local/vector.yaml"]
        volumes      = ["/var/run/docker.sock:/var/run/docker.sock:ro"]
      }

      env {
        VECTOR_LOG = "warn"
      }

      template {
        destination = "local/vector.yaml"
        change_mode = "restart"
        # The store's address ({{ }} is Nomad's template; Vector's own VRL
        # below has no braces).
        data = <<-EOT
        data_dir: /alloc/data
        sources:
          docker:
            type: docker_logs
            docker_host: unix:///var/run/docker.sock
            include_labels: ["com.hashicorp.nomad.job_name"]
        transforms:
          shape:
            type: remap
            inputs: [docker]
            drop_on_abort: true
            source: |
              job = string(.label."com.hashicorp.nomad.job_name") ?? ""
              if job == "" || starts_with(job, "flotila-log") { abort }
              msg = string(.message) ?? ""
              lvl = ""
              tid = ""
              parsed, err = parse_json(msg)
              if err == null && is_object(parsed) {
                v = parsed.level
                if v == null { v = parsed.lvl }
                if v == null { v = parsed.severity }
                lvl = downcase(string(v) ?? "")
                t = parsed.trace_id
                if t == null { t = parsed.traceId }
                if t == null { t = parsed.traceID }
                if t == null { t = parsed.otelTraceID }
                if t == null { t = get(parsed, ["trace", "id"]) ?? null }
                tid = downcase(string(t) ?? "")
                if !match(tid, r'^[0-9a-f]{32}$') { tid = "" }
              }
              if lvl == "" {
                head = slice(msg, 0, 120) ?? msg
                m, err = parse_regex(head, r'(?i)\b(?P<l>fatal|panic|critical|crit|error|err|warning|warn|info|notice|debug|trace)\b')
                if err == null { lvl = downcase(string(m.l) ?? "") }
              }
              if includes(["fatal", "panic", "critical", "crit", "error", "err", "e"], lvl) { lvl = "error" }
              if includes(["warning", "warn", "w"], lvl) { lvl = "warn" }
              if includes(["notice", "i"], lvl) { lvl = "info" }
              if includes(["trace", "d"], lvl) { lvl = "debug" }
              if !includes(["error", "warn", "info", "debug"], lvl) { lvl = "" }
              parts = split(job, "--")
              out = {
                "timestamp": .timestamp,
                "message": msg,
                "namespace": .label."com.hashicorp.nomad.namespace",
                "job": job,
                "group": .label."com.hashicorp.nomad.task_group_name",
                "task": .label."com.hashicorp.nomad.task_name",
                "alloc": slice(string(.label."com.hashicorp.nomad.alloc_id") ?? "", 0, 8) ?? "",
                "node": .label."com.hashicorp.nomad.node_name",
                "stream": .stream,
                "level": lvl,
              }
              if tid != "" { out.trace_id = tid }
              if length(parts) == 3 {
                out.project = parts[0]
                out.environment = parts[1]
                out.app = parts[2]
              }
              . = out
        sinks:
          store:
            type: http
            inputs: [shape]
        {{- $addr := "127.0.0.1:1" }}{{ range $i, $s := nomadService "flotila-logs" }}{{ if eq $i 0 }}{{ $addr = printf "%s:%d" .Address .Port }}{{ end }}{{ end }}
            uri: "http://{{ $addr }}/insert/jsonline?_stream_fields=namespace,job,group,task&_msg_field=message&_time_field=timestamp"
            encoding: {codec: json}
            framing: {method: newline_delimited}
            request:
              headers: {Content-Type: application/stream+json}
              retry_attempts: 10
            buffer: {type: memory, max_events: 20000, when_full: drop_newest}
            healthcheck: {enabled: false}
        EOT
      }

      resources {
        cpu    = 100
        memory = 128
      }
    }
  }
}
