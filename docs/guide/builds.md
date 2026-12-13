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

## From a local directory

`flotila deploy -dir .` builds what is in a directory, uncommitted changes
included, without a push: the [CLI](/guide/cli) packs it as a tar.gz and
uploads it, and the build runs like one from the repository (the app's
builder, `source.context` and `source.dockerfile` inside the directory),
then deploys. Run it from the repository's root.

- Packed are the files git would commit (tracked and untracked files
  that `.gitignore` does not exclude) when the directory is in a git work
  tree, else every file; then without what the directory's
  `.dockerignore` excludes, and never `.git`. At most 100 MiB compressed.
- The build shows as **local upload** (ref `upload:<sha256 prefix>`) and
  stays in the history for a rollback like any build. The next push builds
  from the repository again.
- The upload stays on the control-plane replica that took it, and the
  build downloads it from there once (a one-time token in the build job;
  unused uploads are removed after 30 minutes). The build therefore needs
  to reach that replica at its address in the cluster (the job's `http`
  port; `FLOTILA_SOURCE_URL` sets another). If the replica restarts before
  the build has it, run the deploy again.
- Only git apps: an image app deploys with `flotila deploy -image`.

## Monorepos

`source.context` is the directory inside the repository to build (for both
builders); `source.dockerfile` is relative to it.
