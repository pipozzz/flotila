variable "hcloud_token" {
  type      = string
  sensitive = true
}

resource "flotila_cloud_account" "hetzner" {
  name  = "hetzner"
  token = var.hcloud_token
}
