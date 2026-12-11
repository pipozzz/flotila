resource "flotila_database" "db" {
  project     = flotila_project.shop.name
  environment = "production"
  name        = "db"
  kind        = "postgres"
  backup      = { schedule = "0 3 * * *" }
}
