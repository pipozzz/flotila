data "flotila_apps" "production" {
  project     = "shop"
  environment = "production"
}

output "app_status" {
  value = { for a in data.flotila_apps.production.apps : a.name => a.status }
}
