data "flotila_database" "db" {
  project     = "shop"
  environment = "production"
  name        = "db"
}

# url (sensitive) needs a deployer token of the project; otherwise it is
# null and the read warns. Set credentials = false to skip it.
output "db_url" {
  value     = data.flotila_database.db.url
  sensitive = true
}
