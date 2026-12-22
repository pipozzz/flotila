data "flotila_environment" "staging" {
  project = "shop"
  name    = "staging"
}

output "staging_apps" {
  value = data.flotila_environment.staging.apps
}
