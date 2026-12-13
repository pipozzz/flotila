variable "smtp_password" {
  type      = string
  sensitive = true
}

# Every environment of the project.
resource "flotila_env_group" "mail" {
  project     = flotila_project.shop.name
  name        = "mail"
  description = "Outgoing mail"
  env = {
    SMTP_HOST     = "smtp.example.com"
    SMTP_PASSWORD = var.smtp_password
  }
}

# Staging's own group of the same name wins over the project-wide one.
resource "flotila_env_group" "mail_staging" {
  project     = flotila_project.shop.name
  environment = "staging"
  name        = "mail"
  env         = { SMTP_HOST = "mailpit" }
}

# Apps take groups by name (env_groups in flotila_app).
