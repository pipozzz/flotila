# A URL the registry's CI calls after pushing an image:
#   curl -fsS -X POST "$HOOK_URL?tag=$TAG"
resource "flotila_deploy_hook" "ci" {
  app  = "shop--prod--web"
  name = "ci"
}

output "deploy_hook_url" {
  value     = flotila_deploy_hook.ci.url
  sensitive = true
}

# GHCR: a repository webhook for "Packages" events with this secret;
# release tags only.
variable "ghcr_hook_secret" {
  type      = string
  sensitive = true
}

resource "flotila_deploy_hook" "ghcr" {
  app    = "shop--prod--web"
  name   = "ghcr"
  tags   = ["v*"]
  secret = var.ghcr_hook_secret
}
