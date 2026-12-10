# Development

## Layout

```
cmd/flotila/          control plane binary
internal/app          App model + validation
internal/auth         users, sessions, tokens, TOTP
internal/compose      docker-compose -> flotila.yaml
internal/store        Nomad Variables persistence
internal/render       App -> Nomad job (service + backup)
internal/server       HTTP API + embedded UI
deploy/jobs           edge (Caddy), control plane, registry, snapshot jobs
deploy/acl            workload-identity policy for the control plane
deploy/caddy          Caddy image with shared cert storage (multi-edge TLS)
deploy/install.sh     one-time install on an existing cluster
deploy/bootstrap.sh   bare server -> Docker, Nomad, Consul, flotila
web/                  Svelte UI (built into the binary)
docs/                 this site (VitePress)
terraform-provider-flotila/  Terraform provider
test/integration      the API against a real Nomad + Consul
test/ha               3-node HA test cluster (docker-in-docker) + results
test/bootstrap        systemd "VPS" containers for bootstrap.sh
```

## Local dev

```sh
nomad agent -dev            # on Apple Silicon also set client.cpu_total_compute
go build -o bin/flotila ./cmd/flotila
NOMAD_ADDR=http://127.0.0.1:4646 FLOTILA_TOKEN=dev ./bin/flotila
nomad job run -var http_port=8081 -var https_port=8443 deploy/jobs/edge.nomad.hcl
```

Builds: set `FLOTILA_REGISTRY` (and `FLOTILA_REGISTRY_INSECURE=true` for a
plain-HTTP registry on a private network, plus `FLOTILA_BUILD_HOST_NETWORK=true`
when it is on localhost). `deploy/install.sh` passes both registry settings on.

Edge nodes need client meta `flotila_edge = "true"`. Volume backups need the
docker plugin option `volumes { enabled = true }`.

## Tests

```sh
go test ./...                  # unit tests
test/integration/run.sh        # the API against a real Nomad + Consul + Docker
test/ha/up.sh                  # three-node HA cluster for failure scenarios (manual)
```

`test/integration/run.sh` starts throwaway dev agents (Nomad on port 34646,
Consul on 18500, so a local cluster on the default ports is untouched), runs
`TestIntegration` and stops them (`KEEP=1` leaves them running). The test goes
through the API like a user: project, Redis, an app with two services linked to
it (healthy deployments), PATCH, export → plan → apply, roles and project
limits, templates, an image watch against a fake registry, a rollout, copying an
environment, and deleting everything. CI (`.github/workflows/ci.yml`) runs gofmt,
vet, the unit tests with `-race`, the integration test, the UI build and the
Docker image build on every push and pull request.

The UI alone with fake data: `cd web && npm run dev` and open it with `?mock`. Notes for coding agents: [CLAUDE.md](https://github.com/pipozzz/flotila/blob/main/CLAUDE.md).
