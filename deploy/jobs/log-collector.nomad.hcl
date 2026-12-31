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
# Reading the Docker API needs the Docker socket: the host volume
# flotila-docker on nodes bootstrap.sh sets up (meta flotila_docker_volume,
# group collector-docker-volume), a read-only bind mount on older ones
# (group collector; their docker plugin allows bind mounts). Each node runs
# one of the two. The socket gives this task control of Docker on its node,
# like the Nomad client itself has.
#
# Delivery: lines wait in memory while the store is away (restarts,
# moves); beyond the buffer the newest are dropped. Vector remembers what
# it read per container (/alloc/data), so a restart of the collector does
# not resend.
#
# Log drains: the control plane renders the projects' drains (more sinks
# with filters by project, environment and app; credentials inline) into
# this job's variable nomad/jobs/flotila-log-collector, item "drains",
# which becomes local/drains.json; a change restarts Vector. Each drain's
# counters (events sent, errors, dropped) and errors from Vector's own log
# go to the store as stream drain-metrics / drain-errors of this job, where
# the control plane reads a drain's status.
#
# Log exclusions: the same item holds the projects' exclusion filters, a
# chain of filter/sample transforms from "shape" to "logs_kept", which the
# store and every drain read (a pass-through "logs_kept" while the variable
# is empty). Each rule's dropped-line counter goes to the store as stream
# exclude-metrics.

variable "image" {
  type    = string
  default = "timberio/vector:0.63.0-alpine"
}

job "flotila-log-collector" {
  priority = 55 # above apps, below databases (render/priority.go)
  namespace   = "flotila-system"
  datacenters = ["*"]
  type        = "system"
  meta = { flotila = "log-collector" }

  dynamic "group" {
    for_each = {
      "collector"               = { volume = false, socket = "/var/run/docker.sock" }
      "collector-docker-volume" = { volume = true, socket = "/run/flotila-docker/docker.sock" }
    }
    labels   = [g.key]
    iterator = g

    content {
    constraint {
      attribute = "${meta.flotila_docker_volume}"
      operator  = g.value.volume ? "=" : "is_not_set"
      value     = g.value.volume ? "true" : ""
    }

    dynamic "volume" {
      for_each = g.value.volume ? ["docker"] : []
      labels   = [volume.value]
      content {
        type        = "host"
        source      = "flotila-docker"
        read_only   = true
      }
    }

    task "vector" {
      driver = "docker"

      config {
        image        = var.image
        network_mode = "host"
        args         = ["--config", "/local/vector.yaml", "--config", "/local/drains.json"]
        volumes      = g.value.volume ? [] : ["/var/run/docker.sock:/var/run/docker.sock:ro"]
      }

      dynamic "volume_mount" {
        for_each = g.value.volume ? ["docker"] : []
        content {
          volume      = volume_mount.value
          destination = "/run/flotila-docker"
          read_only   = true
        }
      }

      env {
        VECTOR_LOG = "warn"
        NODE_NAME  = "${node.unique.name}"
      }

      template {
        destination = "local/drains.json"
        change_mode = "restart"
        data        = <<-EOT
        {{- $d := `{"transforms": {"logs_kept": {"type": "filter", "inputs": ["shape"], "condition": "true"}}}` }}{{ if nomadVarExists "nomad/jobs/flotila-log-collector" }}{{ with nomadVar "nomad/jobs/flotila-log-collector" }}{{ range .Tuples }}{{ if eq .K "drains" }}{{ $d = .V }}{{ end }}{{ end }}{{ end }}{{ end }}{{ $d }}
        EOT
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
            docker_host: unix://${g.value.socket}
            include_labels: ["com.hashicorp.nomad.job_name"]
          vector_metrics:
            type: internal_metrics
            scrape_interval_secs: 30
          vector_logs:
            type: internal_logs
        transforms:
          drain_metrics_log:
            type: metric_to_log
            inputs: [vector_metrics]
          drain_status:
            type: remap
            inputs: [drain_metrics_log, vector_logs]
            drop_on_abort: true
            source: |
              node = get_env_var("NODE_NAME") ?? ""
              base = {"namespace": "flotila-system", "job": "flotila-log-collector", "node": node, "timestamp": now()}
              if exists(.counter) && starts_with(string(.tags.component_id) ?? "", "exclude__") {
                if .tags.component_kind != "transform" || .name != "component_discarded_events_total" { abort }
                v = .counter.value
                . = merge(base, {"stream": "exclude-metrics", "rule": .tags.component_id, "value": v, "message": "dropped " + (to_string(v) ?? "")})
              } else if exists(.counter) {
                id = string(.tags.component_id) ?? ""
                if !starts_with(id, "drain__") || .tags.component_kind != "sink" { abort }
                if !includes(["component_sent_events_total", "component_errors_total", "component_discarded_events_total"], .name) { abort }
                v = .counter.value
                . = merge(base, {"stream": "drain-metrics", "drain": id, "metric": .name, "value": v, "message": (string(.name) ?? "") + " " + (to_string(v) ?? "")})
              } else {
                id = string(.vector.component_id) ?? ""
                if !starts_with(id, "drain__") || .metadata.level != "ERROR" { abort }
                if ends_with(id, "__in") { id = slice!(id, 0, length(id) - 4) }
                msg = string(.message) ?? ""
                e = string(.error) ?? ""
                if e != "" { msg = msg + " " + e }
                . = merge(base, {"stream": "drain-errors", "drain": id, "level": "error", "message": msg})
              }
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
                head = strip_ansi_escape_codes(slice(msg, 0, 120) ?? msg)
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
            inputs: [logs_kept, drain_status]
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
}
