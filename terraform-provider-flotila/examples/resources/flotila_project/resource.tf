resource "flotila_project" "shop" {
  name         = "shop"
  description  = "Managed by Terraform"
  environments = ["production", "staging"]

  # Deployers' changes to production wait for an approval.
  protected = [{ environment = "production", approvers = "release" }]

  # No deploys to production over the weekend, none anywhere over the holidays.
  freezes = [
    { environments = ["production"], cron = "0 16 * * 5", duration = "64h", time_zone = "Europe/Bratislava", reason = "weekend" },
    { from = "2026-12-23T00:00:00Z", until = "2027-01-02T00:00:00Z", reason = "holidays" },
  ]

  # Admin here on request, for up to 8 hours, approved by the release team.
  access = { max_hours = 8, approvers = "release" }
}
