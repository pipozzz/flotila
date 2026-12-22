# Terraform provider for flotila

Manages projects, databases, apps and image watches through the flotila
API. Each change goes through the same handlers as the UI (validation,
roles, audit log), and by default waits until the change is deployed and
healthy.

```hcl
terraform {
  required_providers {
    flotila = { source = "pipozzz/flotila" }
  }
}

provider "flotila" {}   # FLOTILA_URL, FLOTILA_TOKEN (an API token)
```

See [examples/main.tf](examples/main.tf): a project with two environments,
a Redis database with backups, an app with a web service and a worker, a
secret from a variable, and a watch.

## Resources

| Resource | ID | Notes |
|---|---|---|
| `flotila_project` | name | `environments` can lose an entry only when it is empty; `previews` for PR previews. Destroy needs it empty. |
| `flotila_database` | `<project>--<env>--<name>` | `kind` postgres / mysql / mariadb / mongodb / libsql / redis / clickhouse, or a service: s3 / meilisearch / nats / rabbitmq / qdrant / redpanda. Destroy keeps the data on disk unless `purge_data_on_destroy = true`. |
| `flotila_app` | `<project>--<env>--<name>` | `image` or `source` (git build); `services` (web with `port`, workers without); `databases` links by database ID, with optional `env_parts`. |
| `flotila_watch` | name | `labels`, `policy` patch / minor / major, `action` notify / rollout. |
| `flotila_cloud_account` | name | API token of a Hetzner Cloud project: `token` (write-only, checked with Hetzner), `provider_name` (hetzner). |
| `flotila_autoscaling_group` | name | Cluster autoscaling on Hetzner Cloud: `cloud`, `min`, `max`, `server_types`, `location`, `network` (checked against the project). Leaves `desired` to the autoscaler; destroy needs the group without servers (min = max = 0 first). |

All support `terraform import <address> <id>`.

- `env` is sensitive and write-only on the server: a refresh notices keys
  added or removed outside Terraform, not changed values.
- `wait_for_healthy` (default true): apply waits up to 15 minutes for the
  Nomad deployment of the new version. A failed deployment (Nomad's
  progress deadline is 10 minutes) fails the apply; a new resource is then
  tainted and replaced by the next apply.
- Fields with server defaults (`count`, `cpu`, `memory_mb`, `health_path`,
  `version`) are computed when left out.

## Data sources

Read what exists in flotila (made in the UI, by `flotila.yaml` or by
another Terraform state) without managing it:

| Data source | Arguments | Attributes |
|---|---|---|
| `flotila_project` | `name` | `environments`, `protected_environments`, apps and databases per environment |
| `flotila_environment` | `project`, `name` | `apps`, `databases` (names), `protected`, `frozen`, `expires` |
| `flotila_app` | `id`, or `project` + `environment` + `name` | `image`, `git_repo`, `domains`, `services`, `status`, `version`, `env_keys` (never values), `labels` |
| `flotila_apps` | `project`, optional `environment` | `ids`, `apps` (id, name, environment, image, domains, status, count, running) |
| `flotila_database` | `id`, or `project` + `environment` + `name` | `kind`, `version`, `status`, `linked_apps`; `host`, `port` and the sensitive `url` from the credentials endpoint |

`flotila_database` reads `host`, `port` and `url` only when the token may
read the database's credentials (deployer in the project, and the `db`
scope for a token limited to scopes); otherwise they are null and
the read warns. `credentials = false` skips them.

## Build and use locally

```bash
cd terraform-provider-flotila
go build -o ~/.terraform.d/flotila-dev/terraform-provider-flotila .
cat > ~/.terraformrc <<'RC'
provider_installation {
  dev_overrides { "registry.terraform.io/pipozzz/flotila" = "/Users/<you>/.terraform.d/flotila-dev" }
  direct {}
}
RC
```

With `dev_overrides` skip `terraform init`.

## Releases

The source lives in [pipozzz/flotila](https://github.com/pipozzz/flotila)
(`terraform-provider-flotila/`); send changes there. A tag
`terraform-provider/vX.Y.Z` mirrors this directory to
[pipozzz/terraform-provider-flotila](https://github.com/pipozzz/terraform-provider-flotila)
and releases it for the Terraform Registry (GoReleaser, signed
`SHA256SUMS`). The Registry docs in `docs/` are generated:
`go generate ./...`. Details: [Releasing the Terraform provider](https://flotila.dev/reference/development#releasing-the-terraform-provider).
