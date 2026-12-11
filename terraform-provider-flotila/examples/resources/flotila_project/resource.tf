resource "flotila_project" "shop" {
  name         = "shop"
  description  = "Managed by Terraform"
  environments = ["production", "staging"]
}
