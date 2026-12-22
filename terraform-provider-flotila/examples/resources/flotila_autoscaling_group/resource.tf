resource "flotila_autoscaling_group" "workers" {
  name         = "workers"
  cloud        = flotila_cloud_account.hetzner.name
  server_types = ["cx32", "cpx31"]
  location     = "fsn1"
  network      = "flotila"
  min          = 1
  max          = 5
}

# DigitalOcean: a cloud account with provider_name = "digitalocean".
resource "flotila_autoscaling_group" "do_workers" {
  name  = "do-workers"
  cloud = flotila_cloud_account.digitalocean.name
  digitalocean = {
    sizes  = ["s-4vcpu-8gb", "s-8vcpu-16gb"]
    region = "fra1"
    vpc    = "5a4e1b2c-0000-4000-8000-000000000001"
    tags   = ["cluster-nodes"] # e.g. a cloud firewall's tag
  }
  min = 0
  max = 4
}
