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

The control plane refuses to start without `FLOTILA_TOKEN`. For a
throwaway local setup without one, set `FLOTILA_DEV=true`: until the first
user exists every request is an admin (never in production; see
[Hardening](/guide/hardening)). A token shorter than 32 characters only
logs a warning.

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
environment, and deleting everything. CI runs it in four parts in parallel
(`FLOTILA_IT_PART=1/4` to `4/4`, each on its own agents; all run the
setup steps and the final delete). CI (`.github/workflows/ci.yml`) runs gofmt,
vet, the unit tests with `-race`, the integration test, the UI build and the
Docker image build on every push and pull request.

The UI alone with fake data: `cd web && npm run dev` and open it with `?mock`; `npm run demo-site` builds the [live demo](https://flotila.dev/demo/). Notes for coding agents: [CLAUDE.md](https://github.com/pipozzz/flotila/blob/main/CLAUDE.md).

## Releasing the Terraform provider

The provider (`terraform-provider-flotila/`) has its own version. The
Terraform Registry only reads releases from a repository named
`terraform-provider-<name>`, so a tag `terraform-provider/vX.Y.Z` runs
`.github/workflows/terraform-provider.yml`, which:

1. pushes the provider's directory (`git subtree split`) to
   `pipozzz/terraform-provider-flotila` (branch `main`, tag `vX.Y.Z`);
2. builds it there with GoReleaser (`.goreleaser.yml`): a zip per platform,
   `SHA256SUMS` signed with GPG and the registry manifest
   (`terraform-registry-manifest.json`, protocol 6).

Change the provider here, never in that repository: the next release
overwrites its `main`.

The Registry docs (`terraform-provider-flotila/docs/`) are generated from
the schema descriptions, `templates/` and `examples/`: run
`go generate ./...` in `terraform-provider-flotila` after changing them
(CI fails when they are out of date).

```sh
git tag terraform-provider/v0.1.0 && git push origin terraform-provider/v0.1.0
```

One-time setup (the owner):

- Create the public repository `pipozzz/terraform-provider-flotila`
  (empty: no README, the first release fills it).
- A GPG key for signing (RSA, no expiry or a long one; the Registry does
  not take ECC keys):
  `gpg --full-generate-key`, then `gpg --armor --export-secret-keys <id>`.
- In `pipozzz/flotila` → Settings → Secrets and variables → Actions:
  - `TF_PROVIDER_REPO_TOKEN`: a fine-grained token for
    `pipozzz/terraform-provider-flotila` only, with Contents read and write;
  - `TF_PROVIDER_GPG_PRIVATE_KEY`: the armored private key;
  - `TF_PROVIDER_GPG_PASSPHRASE`: its passphrase.
- After the first release: sign in at [registry.terraform.io](https://registry.terraform.io)
  with GitHub, add the public key (`gpg --armor --export <id>`) under
  User Settings → Signing Keys, then Publish → Provider →
  `pipozzz/terraform-provider-flotila`. The Registry picks up later
  releases by itself (a webhook on the repository).
