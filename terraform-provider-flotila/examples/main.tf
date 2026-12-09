terraform {
  required_providers {
    flotila = { source = "pipozzz/flotila" }
  }
}

provider "flotila" {}

variable "api_key" {
  type      = string
  sensitive = true
}

resource "flotila_project" "shop" {
  name         = "shop"
  description  = "Managed by Terraform"
  environments = ["production", "staging"]
}

resource "flotila_database" "cache" {
  project     = flotila_project.shop.name
  environment = "staging"
  name        = "cache"
  kind        = "redis"
  backup      = { schedule = "0 3 * * *" }
}

resource "flotila_app" "api" {
  project     = flotila_project.shop.name
  environment = "staging"
  name        = "api"
  image       = "traefik/whoami:v1.12"
  labels      = { tier = "api" }
  env = {
    API_KEY = var.api_key
  }
  databases = [{ db = flotila_database.cache.id }]
  services = [
    { name = "web", port = 80, domains = ["api.localhost"], count = 2 },
    { name = "worker", command = ["/whoami", "--port", "8081"], count = 1 },
  ]
}

resource "flotila_watch" "api" {
  name    = "shop-api"
  labels  = { tier = "api" }
  project = flotila_project.shop.name
  policy  = "minor"
}
