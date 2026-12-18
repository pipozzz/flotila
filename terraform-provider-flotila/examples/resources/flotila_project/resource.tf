resource "flotila_project" "shop" {
  name         = "shop"
  description  = "Managed by Terraform"
  environments = ["production", "staging"]

  # Deployers' changes to production wait for an approval.
  protected = [{ environment = "production", approvers = "release" }]
}
