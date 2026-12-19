# The shop project follows shop/flotila.yaml in acme/infra: each push to
# main is applied; changes in protected environments wait for approvals.
resource "flotila_gitops" "shop" {
  project = "shop"
  repo    = "https://github.com/acme/infra"
  github  = "acme"
  branch  = "main"
  path    = "shop/flotila.yaml"
  mode    = "apply"
}
