# Workload-identity policy for the task "save" of the Raft snapshot job
# (flotila-snapshot in the namespace flotila-ops, which the control plane
# cannot write in). Nomad 2.0 or newer: saving a snapshot needs only this
# capability, not a management token. A snapshot holds all of Nomad's
# state, so keep this policy bound to that one task.
operator {
  capabilities = ["snapshot-save"]
}
