resource "flotila_watch" "api" {
  name    = "shop-api"
  labels  = { tier = "api" }
  project = flotila_project.shop.name
  policy  = "minor"
  action  = "notify"
}
