# Periodic Nomad Raft snapshot -> restic -> S3. This is the backup of the whole
# platform: jobs, Nomad Variables (= every flotila app record and env).
#
# Variables (namespace flotila-system):
#   nomad/jobs                    RESTIC_REPOSITORY, RESTIC_PASSWORD,
#                                 AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY
#   nomad/jobs/flotila-snapshot   NOMAD_ADDR, NOMAD_TOKEN (management token,
#                                 snapshots require it)

variable "schedule" {
  type    = string
  default = "15 * * * *"
}

job "flotila-snapshot" {
  namespace   = "flotila-system"
  type        = "batch"
  datacenters = ["*"]
  meta = { flotila = "snapshot" }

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
        args       = ["nomad operator snapshot save /alloc/data/nomad.snap"]
      }
      template {
        destination = "secrets/nomad.env"
        env         = true
        data        = <<-EOT
        {{ with nomadVar "nomad/jobs/flotila-snapshot" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
        {{ end }}{{ end }}
        EOT
      }
      resources {
        cpu    = 200
        memory = 256
      }
    }

    task "restic" {
      driver = "docker"
      config {
        image      = "restic/restic:0.17.3"
        entrypoint = ["/bin/sh", "-c"]
        args = [<<-EOT
          set -e
          restic cat config >/dev/null 2>&1 || restic init
          restic backup --host flotila --tag nomad-snapshot /alloc/data/nomad.snap
          restic forget --host flotila --tag nomad-snapshot --keep-hourly 48 --keep-daily 30 --prune
        EOT
        ]
      }
      template {
        destination = "secrets/restic.env"
        env         = true
        data        = <<-EOT
        {{ with nomadVar "nomad/jobs" }}{{ range .Tuples }}{{ .K }}={{ .V | toJSON }}
        {{ end }}{{ end }}
        EOT
      }
      resources {
        cpu    = 200
        memory = 512
      }
    }
  }
}
