# Git builds

An app can run an image you build elsewhere, or flotila builds it from a git
repository: the first save builds and deploys, every push to the branch (via
the app's webhook or a [GitHub connection](/guide/github)) builds that commit
and deploys it, and each build stays in the app's history for a rollback.

Builds run as one-shot jobs in the `flotila-system` namespace with rootless
BuildKit and push to the build registry (`FLOTILA_REGISTRY` of the control plane).

## Builders

`source.builder` picks how the image is made:

| Builder | What it does |
|---|---|
| `auto` (default) | the Dockerfile when the context has one, Railpack otherwise |
| `dockerfile` | always the Dockerfile (`source.dockerfile`, default `Dockerfile`) |
| `railpack` | always [Railpack](https://railpack.com): no Dockerfile needed |

The build log says which one ran (`flotila: builder railpack`).

### Without a Dockerfile (Railpack)

Railpack looks at the repository and builds an image for it: Node (npm,
pnpm, yarn, bun), Python, Go, Ruby, PHP, Java, Rust, Elixir, static sites
and more. It picks the language version (from `.nvmrc`, `engines`,
`.python-version`, `go.mod`, ...), installs dependencies, runs the build
script and sets the start command (`npm start`, a `Procfile`'s `web`, ...).
To change what it detects, add a `railpack.json` to the repository (see
Railpack's docs).

The app must listen on the port from `$PORT`: flotila sets `PORT` to the
service's port in every app built from git (your own `PORT` in the app's env
wins). This is the usual convention (Heroku, Railway), so most frameworks
need no change.

```yaml
apps:
  web:
    source:
      repo: https://github.com/acme/web
      ref: main
      builder: railpack   # or leave it out: auto picks Railpack without a Dockerfile
    services:
      web:
        port: 3000
        domains: [web.example.com]
```

The Railpack version is pinned in flotila (its release is checksum-verified
by every build).

## Private repositories

Give `source.token` (a read-only token; it is write-only in the API and
stored in the build job's own variable) or use a
[GitHub connection](/guide/github), which hands each build a short-lived
token for just that repository. The same token reaches the Dockerfile as
the BuildKit secret `GIT_AUTH_TOKEN`.

## Monorepos

`source.context` is the directory inside the repository to build (for both
builders); `source.dockerfile` is relative to it.
