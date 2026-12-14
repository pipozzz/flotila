# Workload-identity policy for the flotila control plane job.
# Manages app jobs + variables in "default" and backup jobs in "flotila-system".
namespace "default" {
  policy = "write"
  # databases: dynamic host volumes for their data
  capabilities = ["host-volume-create", "host-volume-delete", "host-volume-read"]
  variables {
    path "flotila/*"   { capabilities = ["read", "write", "list", "destroy"] }
    path "nomad/jobs/*" { capabilities = ["read", "write", "list", "destroy"] }
  }
}

namespace "flotila-system" {
  policy = "write"
  variables {
    path "nomad/jobs/flotila-backup-*" { capabilities = ["read", "write", "list", "destroy"] }
    path "nomad/jobs/flotila-build-*"  { capabilities = ["read", "write", "list", "destroy"] }
    path "nomad/jobs/flotila-restore-*" { capabilities = ["read", "write", "list", "destroy"] }
    # image scans: registry credentials for one scan job (server/scans.go)
    path "nomad/jobs/flotila-scan-*"    { capabilities = ["read", "write", "list", "destroy"] }
    # CrowdSec's Local API and agents (server/crowdsec.go)
    path "nomad/jobs/flotila-crowdsec*" { capabilities = ["read", "write", "list", "destroy"] }
  }
}

# cluster autoscaling: introduction tokens for new nodes, drain and purge
node {
  policy = "write"
}

# cluster page: Raft servers and their health (autopilot)
operator {
  policy = "read"
}

# databases mount their data volume (<db>-data)
host_volume "*-data" {
  policy = "write"
}
