datacenter = "dc1"
data_dir   = "/opt/nomad/data"
bind_addr  = "0.0.0.0"

advertise {
  http = "{{ GetPrivateIP }}"
  rpc  = "{{ GetPrivateIP }}"
  serf = "{{ GetPrivateIP }}"
}

server {
  # After a leader election Nomad gives every node this long before marking it
  # down (default 5m). Shorter = faster rescheduling when the leader node dies.
  failover_heartbeat_ttl = "30s"
  enabled          = true
  bootstrap_expect = 3
  server_join {
    retry_join = ["10.77.0.11", "10.77.0.12", "10.77.0.13"]
  }
}

client {
  enabled           = true
  cpu_total_compute = 4000
}

acl {
  enabled = true
}

plugin "docker" {
  config {
    volumes { enabled = true }
  }
}

# Since Nomad 1.10.2 clients only collect per-allocation CPU/memory when this
# is on; flotila's metrics (and `nomad alloc status -stats`) need it.
telemetry {
  publish_allocation_metrics = true
}
