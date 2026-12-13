variable "api_key" {
  type      = string
  sensitive = true
}

resource "flotila_app" "api" {
  project     = flotila_project.shop.name
  environment = "production"
  name        = "api"
  image       = "traefik/whoami:v1.12"
  labels      = { tier = "api" }
  env         = { API_KEY = var.api_key }
  env_groups  = [flotila_env_group.mail.name]
  databases   = [{ db = flotila_database.db.id }]
  services = [
    {
      name    = "web"
      port    = 80
      domains = ["api.example.com"]
      count   = 2
      # The edge's pages: a maintenance switch and messages for 502/503/504.
      maintenance = { enabled = false, message = "Back in a few minutes.", allow_ips = ["203.0.113.0/24"] }
      error_pages = { "503" = "The API is starting up. Try again in a minute." }
    },
    { name = "worker", command = ["/whoami", "--port", "8081"] },
  ]
}
