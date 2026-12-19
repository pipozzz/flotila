# Production logs of the shop project to Grafana Cloud Loki.
resource "flotila_log_drain" "grafana" {
  project      = "shop"
  name         = "grafana"
  kind         = "loki"
  url          = "https://logs-prod-012.grafana.net"
  user         = "884213"
  password     = var.grafana_logs_token
  environments = ["production"]
}

# Warnings and errors of the web app to Datadog (EU).
resource "flotila_log_drain" "datadog" {
  project   = "shop"
  name      = "datadog"
  kind      = "datadog"
  site      = "datadoghq.eu"
  token     = var.datadog_api_key
  apps      = ["web"]
  min_level = "warn"
}
