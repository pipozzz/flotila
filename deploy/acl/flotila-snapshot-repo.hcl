# Workload-identity policy for the task "restic" of the Raft snapshot job:
# the backup repository's settings (RESTIC_*, AWS_*), which flotila keeps
# in nomad/jobs of flotila-system.
namespace "flotila-system" {
  variables {
    path "nomad/jobs" { capabilities = ["read"] }
  }
}
