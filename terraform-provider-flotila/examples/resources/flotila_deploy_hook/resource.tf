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
