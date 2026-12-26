resource "flotila_project" "shop" {
  name         = "shop"
  description  = "Managed by Terraform"
  environments = ["production", "staging"]

  # Deployers' changes to production wait for an approval.
  protected = [{ environment = "production", approvers = "release", required = 2 }]

  # No deploys to production over the weekend, none anywhere over the holidays.
  freezes = [
    { environments = ["production"], cron = "0 16 * * 5", duration = "64h", time_zone = "Europe/Bratislava", reason = "weekend" },
    { from = "2026-12-23T00:00:00Z", until = "2027-01-02T00:00:00Z", reason = "holidays" },
  ]

  # Production: our registry, two web instances, verified deploys, backups.
  policies = [
    { name = "production", environments = ["production"], registries = ["ghcr.io/acme/"], min_instances = 2, verify = true, backups = true },
    { name = "small", mode = "warn", max_memory_mb = 2048 },
  ]
  # Admin here on request, for up to 8 hours, approved by the release team.
  access = { max_hours = 8, approvers = "release" }

  # 500 a month for the project, 350 of it for production; alerts at 80% and 100%.
  budget = { monthly = 500, environments = { production = 350 } }
  # No terminal into these apps unless it is recorded.
  terminal = { require_recording = true, require_reason = true }
  # Remind about API keys, tokens and passwords not rotated in 90 days;
  # session secrets get a new generated value every 30 days.
  secrets = {
    max_age_days = 90
    auto_rotate  = [{ patterns = ["SESSION_*"], every_days = 30 }]
  }
  # Images move to production after a day without alerts in staging.
  pipeline = { stages = [{ environment = "staging", soak = "1d" }, { environment = "production" }] }
  # At most 50 apps, and 500 GB of measured volume sizes (set by a global admin).
  quota = { apps = 50, volume_gb = 500 }
}
