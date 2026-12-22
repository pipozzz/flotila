variable "hcloud_token" {
  type      = string
  sensitive = true
}

resource "flotila_cloud_account" "hetzner" {
  name  = "hetzner"
  token = var.hcloud_token
}

variable "do_token" {
  type      = string
  sensitive = true
}

resource "flotila_cloud_account" "digitalocean" {
  name          = "digitalocean"
  provider_name = "digitalocean"
  token         = var.do_token
}
