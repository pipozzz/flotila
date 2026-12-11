terraform {
  required_providers {
    flotila = { source = "pipozzz/flotila" }
  }
}

# url and token default to FLOTILA_URL and FLOTILA_TOKEN (an API token).
provider "flotila" {
  url = "https://admin.example.com"
}
