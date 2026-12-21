# Jobs of acme/web on main deploy to the shop project without a stored token.
resource "flotila_ci_trust" "web_main" {
  project = "shop"
  name    = "web-main"
  issuer  = "github"
  claims = {
    repository = "acme/web"
    ref        = "refs/heads/main"
  }
  role        = "deployer"
  ttl_minutes = 15
  # Optional: only from the self-hosted runners' network.
  allow_ips = ["203.0.113.0/24"]
}
