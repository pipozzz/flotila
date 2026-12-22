data "flotila_project" "shop" {
  name = "shop"
}

output "environments" {
  value = data.flotila_project.shop.environments
}
