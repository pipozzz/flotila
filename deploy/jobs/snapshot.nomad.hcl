# Periodic Nomad Raft snapshot -> restic -> S3. This is the backup of the whole
# platform: jobs, Nomad Variables (= every flotila app record and env).
#
# It runs in the namespace flotila-ops, where the control plane may read
# jobs but not register them, exec into them or read their variables: the
# job that may save a snapshot (which holds the cluster's whole state)
# stays out of the control plane's reach. install.sh installs it.
#
# Nomad access: the task save's workload identity with the ACL policy
# flotila-snapshot (acl/flotila-snapshot.hcl: operator snapshot-save only);
# the task restic's with flotila-snapshot-repo (a read of the backup
# settings). No management token is stored. Only on Nomad older
# than 2.0 (where saving a snapshot needs a management token) install.sh
# keeps one in nomad/jobs/flotila-snapshot of flotila-ops.
#
# The backup repository: RESTIC_REPOSITORY, RESTIC_PASSWORD and AWS_* from
# nomad/jobs in flotila-system (set in flotila's UI or by install.sh).
#
# Encryption: a snapshot holds Nomad's ACL tokens, and the control plane
# holds the backup repository's password. With a recipient (an age X25519
# public key, age1..., made by bootstrap.sh or the operator's own) each
# snapshot is encrypted to it before restic stores it; only the identity
# (the private key, kept outside the cluster) opens it. The recipient lives
# in this job (var and meta), which the control plane may read but not
# change. The task "age" copies the flotila binary (it does the
# encryption, standard age format) into the alloc directory for restic.

variable "schedule" {
  type    = string
  default = "15 * * * *"
}

# How the job reaches Nomad: its task API socket, or an agent's HTTP
# address on clusters without TLS.
variable "nomad_addr" {
  type    = string
  default = "unix:///secrets/api.sock"
}

# The age recipient (age1...) the snapshots are encrypted to; empty: stored
# unencrypted (flotila's health checks warn).
variable "recipient" {
  type    = string
  default = ""
}

# The flotila image whose binary encrypts (the control plane's).
variable "flotila_image" {
  type    = string
  default = "ghcr.io/pipozzz/flotila:latest"
}

job "flotila-snapshot" {
  priority = 55 # above apps, below databases (render/priority.go)
  namespace   = "flotila-ops"
  type        = "batch"
  datacenters = ["*"]
  meta = {
    flotila              = "snapshot"
    "flotila.encryption" = var.recipient != "" ? "age" : "none"
    "flotila.recipient"  = var.recipient
  }

  periodic {
    crons            = [var.schedule]
    prohibit_overlap = true
  }

  group "snapshot" {
    restart {
      attempts = 2
      mode     = "fail"
    }
    reschedule {
      attempts  = 0
      unlimited = false
    }

    task "save" {
      driver = "docker"
      lifecycle {
        hook = "prestart"
      }
      config {
        image      = "hashicorp/nomad:2.1" # the CLI of the version bootstrap.sh installs
        entrypoint = ["/bin/sh", "-c"]
        # The stored token (Nomad < 2.0), else the workload identity's. No
        # "${" here: Nomad interpolates the task config again at start.
        args = ["t=$SNAPSHOT_TOKEN; [ -n \"$t\" ] || t=$(cat /secrets/nomad_token); NOMAD_TOKEN=$t nomad operator snapshot save /alloc/data/nomad.snap"]
      }
      env {
        NOMAD_ADDR = var.nomad_addr
      }
      # The default workload identity as secrets/nomad_token (the policy
      # flotila-snapshot is bound to this task).
      identity {
        file = true
      }
      template {
        destination = "secrets/token.env"
        env         = true
        data        = <<-EOT
        {{ if nomadVarExists "nomad/jobs/flotila-snapshot" }}{{ with nomadVar "nomad/jobs/flotila-snapshot" }}{{ range .Tuples }}{{ if eq .K "NOMAD_TOKEN" }}SNAPSHOT_TOKEN={{ .V | toJSON }}
        {{ end }}{{ end }}{{ end }}{{ end }}
        EOT
      }
      resources {
        cpu    = 200
        memory = 256
      }
    }

    # The encrypting binary for restic's task (the flotila image has no shell).
    dynamic "task" {
      for_each = var.recipient != "" ? ["age"] : []
      labels   = ["age"]
      content {
        driver = "docker"
        user   = "0"
        lifecycle {
          hook = "prestart"
        }
        config {
          image      = var.flotila_image
          entrypoint = ["/flotila"]
          args       = ["snapshot", "copy-binary", "/alloc/data/flotila"]
        }
        resources {
          cpu    = 100
          memory = 64
        }
      }
    }

    task "restic" {
      driver = "docker"
      config {
        image             = "restic/restic:0.17.3"
        memory_hard_limit = 512
        entrypoint        = ["/bin/sh", "-c"]
        # With a recipient the snapshot is replaced by its age encryption
        # (same path, so a restore finds it where older snapshots are; the
        # age header tells them apart).
        args = [<<-EOT
          set -e
          if [ -n "$SNAPSHOT_RECIPIENT" ]; then
            /alloc/data/flotila snapshot encrypt -r "$SNAPSHOT_RECIPIENT" -o /alloc/data/nomad.snap.age /alloc/data/nomad.snap
            [ "$(/alloc/data/flotila snapshot check /alloc/data/nomad.snap.age)" = encrypted ]
            mv /alloc/data/nomad.snap.age /alloc/data/nomad.snap
            rm -f /alloc/data/flotila
          fi
          # The databases back up into the same repository: wait for them, and
          # remove the lock of a run that was killed.
          restic unlock >/dev/null 2>&1 || true
          restic cat config >/dev/null 2>&1 || restic init
          restic backup --retry-lock 10m --host flotila --tag nomad-snapshot /alloc/data/nomad.snap
          restic forget --retry-lock 10m --host flotila --tag nomad-snapshot --keep-hourly 48 --keep-daily 30 --prune
        EOT
        ]
      }
      env {
        SNAPSHOT_RECIPIENT = var.recipient
      }
      # Only the repository's settings of flotila-system's nomad/jobs (the
      # policy flotila-snapshot-repo is bound to this task). No identity
      # token in this task.
      template {
        destination = "secrets/restic.env"
        env         = true
        data        = <<-EOT
        {{ with nomadVar "nomad/jobs@flotila-system" }}{{ range .Tuples }}{{ if or (eq .K "RESTIC_REPOSITORY") (eq .K "RESTIC_PASSWORD") (eq .K "AWS_ACCESS_KEY_ID") (eq .K "AWS_SECRET_ACCESS_KEY") (eq .K "AWS_DEFAULT_REGION") }}{{ .K }}={{ .V | toJSON }}
        {{ end }}{{ end }}{{ end }}
        EOT
      }
      resources {
        cpu    = 200
        memory = 256 # may use memory_hard_limit
      }
    }
  }
}
