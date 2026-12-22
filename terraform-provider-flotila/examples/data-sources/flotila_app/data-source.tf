data "flotila_app" "api" {
  project     = "shop"
  environment = "production"
  name        = "api"
}

# Another app of the stack points at the api's first domain.
resource "flotila_app" "frontend" {
  project     = "shop"
  environment = "production"
  name        = "frontend"
  image       = "ghcr.io/acme/frontend:1.4.0"
  env         = { API_URL = "https://${data.flotila_app.api.domains[0]}" }
  services    = [{ name = "web", port = 3000, domains = ["shop.example.com"] }]
}
