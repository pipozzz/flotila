# A read-only user for a BI tool, limited to the reporting schema;
# change rotate_when to get a new password.
resource "flotila_database_user" "metabase" {
  database    = "shop--prod--pg"
  name        = "metabase"
  role        = "readonly"
  schema      = "reporting"
  rotate_when = "2027-01"
}

output "metabase_db_password" {
  value     = flotila_database_user.metabase.password
  sensitive = true
}
