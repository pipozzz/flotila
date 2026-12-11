resource "flotila_autoscaling_group" "workers" {
  name         = "workers"
  cloud        = flotila_cloud_account.hetzner.name
  server_types = ["cx32", "cpx31"]
  location     = "fsn1"
  network      = "flotila"
  min          = 1
  max          = 5
}
