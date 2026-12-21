resource "flotila_database" "db" {
  project       = flotila_project.shop.name
  environment   = "production"
  name          = "db"
  kind          = "postgres"
  backup        = { schedule = "0 3 * * *" }
  rotate        = { every = "90d" } # password rotation
  pg_extensions = ["pg_trgm", "citext"]
}
