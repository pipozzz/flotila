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
  # aliases of service volumes for their backups, restores and volume
  # usage (plugin flotila-alias, render/volumealias.go); the job of shared
  # storage's CSI plugin (render/sharedstorage.go)
  capabilities = ["host-volume-create", "host-volume-delete", "host-volume-read", "csi-register-plugin"]
  variables {
    path "nomad/jobs/flotila-backup-*" { capabilities = ["read", "write", "list", "destroy"] }
    path "nomad/jobs/flotila-build-*"  { capabilities = ["read", "write", "list", "destroy"] }
    path "nomad/jobs/flotila-restore-*" { capabilities = ["read", "write", "list", "destroy"] }
    # listing the second backup repository: its keys for one job (server/backupcopy.go)
    path "nomad/jobs/flotila-snapshots-*" { capabilities = ["read", "write", "list", "destroy"] }
    # point-in-time recovery: the WAL stream job's secrets, and the
    # repository credentials (nomad/jobs) a restore copies (server/pitr.go)
    path "nomad/jobs/flotila-wal-*"     { capabilities = ["read", "write", "list", "destroy"] }
    # and the new password of a key rotation (server/backuprepos.go)
    path "nomad/jobs"                   { capabilities = ["read", "write", "destroy"] }
    # backup repository checks and key rotation: the second repository's
    # keys and the rotation's passwords for one job (server/backuprepos.go)
    path "nomad/jobs/flotila-repocheck-*" { capabilities = ["read", "write", "list", "destroy"] }
    path "nomad/jobs/flotila-repokey-*"   { capabilities = ["read", "write", "list", "destroy"] }
    # the copy of shared storage's files: both buckets' keys for its jobs
    # (server/storagecopy.go)
    path "nomad/jobs/flotila-storage-copy*" { capabilities = ["read", "write", "list", "destroy"] }
    # restore drills: a copy of the database's secrets (server/drills.go)
    path "nomad/jobs/flotila-drill-*"   { capabilities = ["read", "write", "list", "destroy"] }
    # image scans: registry credentials for one scan job (server/scans.go)
    path "nomad/jobs/flotila-scan-*"    { capabilities = ["read", "write", "list", "destroy"] }
    # one-off database jobs: dumps, imports of external databases, major
    # version upgrades and pinning backups (server/dumps.go, dbimport.go,
    # dbupgrade.go, backuppins.go)
    path "nomad/jobs/flotila-dump-*"    { capabilities = ["read", "write", "list", "destroy"] }
    path "nomad/jobs/flotila-import-*"  { capabilities = ["read", "write", "list", "destroy"] }
    path "nomad/jobs/flotila-upgrade-*" { capabilities = ["read", "write", "list", "destroy"] }
    path "nomad/jobs/flotila-pin-*"     { capabilities = ["read", "write", "list", "destroy"] }
    # log drains and exclusion filters: the collector's config
    # (server/logdrains.go, logexclusions.go)
    path "nomad/jobs/flotila-log-collector" { capabilities = ["read", "write", "list", "destroy"] }
    # CrowdSec's Local API and agents (server/crowdsec.go)
    path "nomad/jobs/flotila-crowdsec*" { capabilities = ["read", "write", "list", "destroy"] }
    # the scrape token of /metrics for the autoscaler's Prometheus
    # (server/cpmetrics.go)
    path "nomad/jobs/flotila-autoscaler/*" { capabilities = ["read", "write"] }
  }
}

# Operator jobs (the Raft snapshot job): their state for the Components
# page and the key rotation's wait for running restic tasks. No write, no
# exec, no logs and no variables: that namespace is out of flotila's reach.
namespace "flotila-ops" {
  capabilities = ["list-jobs", "read-job"]
}

# cluster autoscaling: introduction tokens for new nodes, drain and purge;
# the Cluster page's node meta (/v1/client/metadata, server/nodemeta.go)
node {
  policy = "write"
}

# cluster page: Raft servers and their health (autopilot)
operator {
  policy = "read"
}

# databases mount their data volume (<db>-data; postgres replicas
# <db>-data-1, <db>-data-2)
host_volume "*-data" {
  policy = "write"
}
host_volume "*-data-*" {
  policy = "write"
}

# Platform jobs in flotila-system: aliases of the services' volumes
# (flotila-vol-<volume ID>, read-only for backups and read-write for a
# restore) and of each node's volumes directory (flotila-volumes-<node>,
# volume usage), made by the flotila-alias plugin; the Docker socket for
# the log collector and CrowdSec agents (bootstrap.sh's host volume).
host_volume "flotila-vol-*" {
  policy = "write"
}
host_volume "flotila-volumes-*" {
  policy = "write"
}
host_volume "flotila-docker" {
  policy = "read"
}
# Shared storage: the socket of the node's storage daemon for the CSI plugin
# job, and which nodes the plugin answers on (server/sharedstorage.go).
host_volume "flotila-storage" {
  policy = "write"
}
plugin {
  policy = "read"
}
