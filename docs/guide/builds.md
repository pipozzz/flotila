# Git builds

An app can run an image you build elsewhere, or flotila builds it from a git
repository: the first save builds and deploys, every push to the branch (via
the app's webhook or a [GitHub connection](/guide/github)) builds that commit
and deploys it, and each build stays in the app's history for a rollback.
The [deploy button](/guide/deploy-button) (`#/new?repo=<url>`) sets such an
app up from a repository's address, with the stack and database detected.

Builds run as one-shot jobs in the `flotila-system` namespace with rootless
BuildKit and push to the build registry: the one flotila manages (below),
or your own registry in `FLOTILA_REGISTRY` of the control plane, which wins
when set.

## The build registry

flotila runs [zot](https://zotregistry.dev) as the component
`flotila-registry` (one instance). [bootstrap.sh](/guide/install) installs
it on the first node, so `git push` builds work on a fresh cluster:

- It listens on the first node's **private address, port 5000** (one
  server: the dummy `10.250.0.1:5000`), plain HTTP inside the cluster's
  private network. Builds push there and every node's Docker pulls from
  there; it needs no DNS record and nothing faces the internet. The host
  firewall admits only the private network and the node's own containers,
  as for every task port.
- Docker on each node lists that address in `insecure-registries`
  (`/etc/docker/daemon.json`, reloaded without stopping containers); nodes
  that join get the address with the join bundle (`--registry-address` sets
  it by hand, e.g. on nodes joined before this release).
- Images are kept on that node's disk. To keep building when that node
  fails, see [Surviving a machine failure](#surviving-a-machine-failure).
- `--no-registry` leaves it out (no git builds until you install it on the
  Components page); `--registry` on a later run installs it again. It is
  never put on a public address: with `--allow-public` set it up with a
  domain instead.

install.sh asks for it (`REGISTRY_ADDRESS` writes the address to
`flotila/registry/managed`); the control plane then generates the logins
and installs the job once, so a removal on the Components page sticks.
When the address changes (a single node moved to a private network with
`--private-ip`), the job is installed again there; apps built before still
name the old address, so build them again.

Without bootstrap.sh, or to reach the registry from outside the cluster
too, set it up on **Components → Build registry → Storage and login**:

1. Pick a **domain** for it (`registry.example.com`) and point it at the
   edge like an app's domain; the edge serves it with TLS, nodes pull over
   HTTPS. With a private address the domain is optional and builds keep
   pushing to the address.
2. Pick where images are kept: **the backups' bucket**
   ([below](#one-bucket-for-backups-and-images)), another **S3 bucket** (Cloudflare R2, AWS S3,
   Backblaze B2, MinIO: endpoint, bucket, region, access and secret key;
   **Test bucket** writes and deletes one object) or the **node's disk**
   (the allocation's sticky disk: one node, a trial).
3. **Install** the component (the form takes the domain and the address
   from the settings; the address is the one builds push to, so the form
   refuses another one, and without an address it needs the domain).

Two shared logins are generated once, each a random password, and written
as bcrypt htpasswd lines with the storage settings into the registry's
variable `nomad/jobs/flotila-registry`:

- `flotila` pushes, overwrites and deletes in every repository. Only the
  control plane uses it: [image retention](#build-images),
  [signatures](/guide/signatures) and the registry's catalog.
- `flotila-pull` reads every repository. It is the registry's entry in
  [Registries](/guide/registries); image scans pull with it.

### Surviving a machine failure

bootstrap.sh binds the registry to the first node: its disk keeps the
images and its private address is in every image's name. While that node is
down nothing builds, and an app built here starts on another machine only if
that machine pulled the image before.

With more than one machine, turn on **Components → Build registry → Storage
and login → Survive a machine failure**. It needs:

- **an S3 bucket**, outside these machines. The registry's files must not
  depend on a machine of the cluster. With backups set up it is already
  there: flotila offers [their bucket](#one-bucket-for-backups-and-images);
- **a domain**, which replaces the address in the images' names. Point it at
  every edge node ([Edge DNS](/guide/edge#edge-dns) keeps such a record): a
  record of one machine fails with it.

The registry is still one instance. When its machine fails, Nomad starts it
on another one, which takes about two minutes; a build that cannot push
waits up to five and pushes again, pulls wait too, running apps do not
notice.

flotila makes the switch in the background and the Components page shows how
far it is:

1. The registry restarts on its machine, copies the images from the disk to
   the bucket and serves the domain. Builds and pulls pause meanwhile.
2. Once the domain answers and no build runs, builds push to the domain and
   the registry is no longer bound to the machine.
3. Apps built here are deployed again one at a time with the image's new
   name: the same image, without a new build and without running the
   [release command](/guide/concepts#release-command) again. The deploy is a rolling one
   even for a service with a canary or blue-green strategy.

If the domain does not answer, it stays at the first step and says why;
builds keep the address. If the registry's machine is already lost, the
switch does not wait for it, but only images that were in the bucket are
there. Turning it off binds the registry to its address again, with the
images still in the bucket.

### One bucket for backups and images

The registry can keep its images in the bucket of the [backup
repository](/guide/database-backups#the-backup-repository), so an S3 bucket
and its keys are entered once. The images go under `zot/`; the backups stay
where they are. When you change the backups' keys, the registry gets the new
ones (it restarts, a few seconds without pulls and builds). When you move the
backups to another bucket, the registry stays with its images in the old one,
with the keys it has.

One key then opens both. Backups are encrypted, so it does not read them, but
it can delete them, and images can be built again while backups cannot.
Therefore keep [a second copy](/guide/database-backups#backup-retention-and-a-second-repository)
of the backups in another bucket, best at another provider; the to-do list
reminds you until there is one.

### Logins per project

Each project gets two logins of its own, and zot's access control limits
them to the project's repositories. Build images are named after the app's
ID, `<project>--<environment>--<name>`, so the project's repositories are
`<project>--*`: its apps, previews, environment copies and apps that deploy
another app's builds (`source.from_app`, always in the same project).

| Login | Used by | May |
| --- | --- | --- |
| `prj-<project>-push` | the project's builds (the build task's own variable `nomad/jobs/flotila-build-<app>/build/build`) | read and push the project's repositories |
| `prj-<project>-pull` | the project's apps, cron entries, release commands and runs (copied to each task's own variable) | read the project's repositories |

A build of one project cannot push to another project's repositories, and
an app cannot pull another project's build images. An app whose image
names another project's repository saves with a warning, and its pull is
refused. The logins are made when a project first builds or deploys from
the registry, or by the control plane within a minute of the project's
creation, and removed with the project. The passwords live in
`flotila/registry/projects/<project>`, which only the control plane reads;
the API never returns them.

The project page's **Build registry logins** card shows the two user names
and when their passwords were set. A project admin rotates them there (or
`POST /api/projects/{project}/registry/rotate`): the apps get the new pull
password at once, used at their next image pull; a build running at that
moment cannot push and has to run again.

zot reloads its htpasswd and access-control files when flotila changes
them, so a new project or a rotation does not restart the registry; a
change of the storage settings does. Without a valid login zot answers 401,
with a login outside its project 403.

**Upgrading from a release before logins per project.** The control plane
registers this release's registry job once (same settings; the registry
restarts once), creates the logins of every existing project and moves the
apps' pull credentials to their project's login without a redeploy. Builds
use the project's push login from their next start. Until the new job runs,
everything keeps the shared logins; the Components page shows **Project
logins: off** with the reason, and **Settings → Install** on the
registry's card registers the job by hand if the automatic step failed. Apps of a registry
from before project IDs (named without `--`) get their exact repository
name in their project's rules.

When builds have nowhere to push, saving a git app answers 422 `builds are
off: no build registry …` and the app form says so with a link to the
Components page.

Which images stay is decided by flotila ([Build images](#build-images)):
zot keeps every tag, drops untagged manifests (an overwritten build cache)
and garbage-collects the layers nothing points to any more.

One instance, because zot's replicas on one bucket need its scale-out
cluster (fixed members and a shared cache). While it restarts, builds and
new pulls wait for a moment; running apps are not affected.

::: tip From registry:2
Earlier releases ran `registry:2`. zot keeps images in its own layout, so
point the new registry at an empty prefix or bucket, copy what running
apps use (`skopeo sync --src docker --dest docker old/app new/` or
`regctl image copy`), or simply build the apps again.
:::

## Build images

Each build pushes `<registry>/<app>:<build id>` (a tag like
`20261221-101500-a1b2c3`). Every hour one control-plane replica goes over
the apps' repositories and keeps:

- the **newest** `source.keep_images` build images of the app (1-1000;
  without it the cluster default, 20, set under **Components → Build
  registry → Image retention**);
- every image **in use**: the image of the app's record (and of any other
  app that runs it, such as a preview or an environment copy), the images
  of its deploy records (the rollback window the Deploys tab and the
  rollback dialog offer), what its running allocations run (during a
  deployment the old version's too), and builds newer than the one it
  deployed (waiting for an approval or a freeze);
- the **build cache** (`<app>:buildcache`) and any tag that is not a build
  ID (one you pushed by hand), and every image such a tag shares.

The others are deleted through the registry API: the tag is resolved to its
manifest digest and the manifest is deleted (with every tag pointing to it,
so a digest a kept tag shares is never deleted; cosign signatures stored as
`sha256-<digest>.sig` tags go with their image). The registry frees the
layers at its next garbage collection (zot: within hours). Repositories of
deleted apps lose all their build images except those another app still
runs (their build cache stays).

The **Images** card on an app's Builds tab lists its build images, newest
first, with digest, size, age and why each one is kept, or that the next
run deletes it. A project admin can delete one at once (not one in use;
`DELETE /api/apps/{id}/images/{tag}`): its build can then no longer be
deployed. **Image retention** under Components shows what the last run
deleted, turns the hourly run off, and has **Run now**.

With `FLOTILA_REGISTRY` the same happens against that registry when it
allows deletes (`registry:2` needs `REGISTRY_STORAGE_DELETE_ENABLED=true`
and its own garbage collection); use a registry, or a prefix of one, that
holds only flotila's builds.

## Build cache

Each build exports its BuildKit cache (every layer, `mode=max`) to the
build registry as the tag `<app>:buildcache` and imports it at the start of
the next one, so steps whose inputs did not change (a base image, an
`npm ci` with the same lock file) are reused instead of run again. The
build log says how the cache was used (`flotila: build cache ...`), and the
steps BuildKit took from it show as `CACHED`. The cache lives in the
registry, not on a node, so it works whichever node runs the build. A
failure to export it never fails the build.

- **Previews** also import the cache of the app they were copied from, so
  the first build of a [preview](/guide/previews) is not a build from
  nothing.
- **Rebuild without the cache**: the *New build* dialog on the Builds tab
  has a checkbox, `flotila deploy -no-cache` and the API's
  `{"no_cache": true}` do the same. Every step runs again and the new
  layers replace the stored cache: use it when a cached step hides a change
  (a package that changed under the same version, a `curl` of a moving URL).
  The build shows *Rebuilt without the cache*.
- **Turn it off** for an app with `source.cache: false` (the *Reuse the
  build cache* checkbox under *Build settings* in the app form, `cache = false` in Terraform):
  builds then neither import nor export it. The tag stays in the registry
  (retention never deletes it).

## Build arguments and secrets

`source.build_args` are plain build arguments (name and value), and
`source.build_secrets` names keys of the app's own env that the build gets
as [BuildKit secrets](https://docs.docker.com/build/building/secrets/):

```yaml
apps:
  web:
    source:
      repo: https://github.com/acme/web
      build_args:
        NODE_VERSION: "22"
        APP_VERSION: 2.4.1
      build_secrets: [NPM_TOKEN]   # a key of env (or of an env group)
    env:
      NPM_TOKEN: npm_...
```

```dockerfile
ARG NODE_VERSION=20
FROM node:${NODE_VERSION}-alpine
ARG APP_VERSION
RUN --mount=type=secret,id=NPM_TOKEN,env=NPM_TOKEN npm ci
# or as a file: RUN --mount=type=secret,id=NPM_TOKEN cat /run/secrets/NPM_TOKEN
```

- **Build arguments** go to BuildKit as `--build-arg NAME=value`: the
  Dockerfile reads them with `ARG NAME`. They are part of the app's record
  (GET returns them, the [deploy diff](/guide/concepts#deploy-history) shows a changed
  one), so keep credentials out of them. Names like env names, values up
  to 4 KiB, at most 50.
- **Build secrets** are only names: the values stay in the app's env
  (`env` or env groups, references resolved), are never returned by the
  API, and BuildKit mounts them only for the `RUN` step that asks for one:
  they are not in the image's layers, its history or the build log. Each
  build copies the current values into the build job's own variable, since
  the build job cannot read the app's. A name missing from the env is
  refused when the app is saved (422) and fails a build that starts
  without it.
- **Railpack** (no Dockerfile) takes both as variables of its build plan:
  the build steps see them as environment variables, and they steer its
  detection (`RAILPACK_*`, `NODE_ENV`, ...).
- The build cache does not notice a secret's new value: after rotating one
  that a cached step used, rebuild [without the cache](#build-cache).
- The build log names them (`flotila: build arguments ...`,
  `flotila: build secrets ...`), never their values.

Set them in the app form under *Build settings* → *Build arguments* and *Build secrets*, in
`flotila.yaml`, or in Terraform (`source.build_args`, `source.build_secrets`).
`GIT_AUTH_TOKEN` is the clone token's secret (see
[private repositories](#private-repositories)) and cannot be a build
secret.

## Base image updates

A git app's image is only as fresh as the images its Dockerfile starts
from: a patched `node:22-alpine` or `debian:bookworm-slim` reaches the app
only when it is built again. `source.base_updates` watches them:

```yaml
source:
  repo: https://github.com/acme/web
  base_updates: rebuild   # off (default), notify or rebuild; a new app in the UI starts with notify
```

- Every build prints its Dockerfile into the build log, and BuildKit
  prints the digest of each `FROM` it pulled. flotila records, for the
  app's newest successful build, every external image the Dockerfile builds
  from: each stage's `FROM` (not `scratch`, not an earlier stage) and
  `COPY --from=<image>`, with global `ARG` defaults and the app's
  [build arguments](#build-arguments-and-secrets) substituted
  (`FROM node:${NODE_VERSION}-alpine`). An image that keeps a variable
  without a value, and one pinned by digest (`image@sha256:...`, which never
  changes), is listed but not checked.
- [Railpack](#without-a-dockerfile-railpack) builds record the images its
  build plan names (its builder and runtime images); a plan that names none
  is shown as not checked. [Static sites](#static-sites) record the
  generated Dockerfile's Caddy image.
- Every 6 hours a loop on one control-plane replica looks up the digest
  each recorded tag points to now, once per image however many apps use it
  (with the credentials of [private registries](/guide/registries)). Apps with `off` are not checked.
- A newer digest is an update. `notify` raises `base_image_updated` (once
  per set of updates) to the project's notification channels and the event
  log. `rebuild` does the same and starts a build of `source.ref`, at most
  once a day per app: not while a build runs, the app is paused or a
  [deploy freeze](/guide/freezes) holds its environment (it is retried when
  that ends). The build is deployed like a pushed one: a
  [protected environment](/guide/approvals) asks for an approval, image
  signatures and policies apply. Apps built
  [from a local directory](#from-a-local-directory) can only `notify`.
- The **Builds** tab's *Base images* card lists the images, the stages that
  use them, the digest the build used, when they were checked and which
  have an *update available*; *Check now* looks them up at once
  (`POST /api/apps/{id}/base-images/check`, deployer). Builds from before
  this feature have no Dockerfile in their log: build once to record them.

The setting is under *Build settings* in the app form, in `flotila.yaml`
and in Terraform (`source.base_updates`). Apps that
[deploy another app's builds](#apps-that-deploy-another-app-s-builds) show
their source's base images and follow its setting.

## Multi-platform builds

A cluster with nodes of more than one CPU architecture (say x86 servers and
cheaper ARM ones) needs images for each. `source.platforms` makes every
build produce one image index with an image per platform:

```yaml
apps:
  web:
    source:
      repo: https://github.com/acme/web
      platforms: [linux/amd64, linux/arm64]
```

- **Platforms**: at most 4 of `linux/amd64`, `linux/arm64`, `linux/arm/v7`,
  `linux/arm/v6`, `linux/386`, `linux/ppc64le`, `linux/s390x` and
  `linux/riscv64`. Without `platforms` a build makes an image for the
  build node's own architecture, and the app runs on nodes of that one: see
  [below](#one-architecture-in-a-mixed-cluster).
- **Placement**: the app's services (and its cron jobs, release command and
  one-off runs) run only on nodes whose architecture is one of the
  platforms' (Nomad's `${attr.cpu.arch}`: `amd64`, `arm64`, `arm`, ...).
  Saving the app is refused (422) when a service's pool has nodes but none
  of a listed architecture; a pool served by an
  [autoscaling group](/guide/cluster) is not checked, since its servers'
  architecture shows only once they join. The Cluster page shows each
  node's architecture, and the app form lists the architectures per pool.
- **The build node needs QEMU** for every platform it does not run
  natively: BuildKit runs those build steps under emulation through the
  kernel's binfmt handlers. Register them once on each node that runs
  builds (they last until a reboot; run it from a boot unit to keep them):

  ```sh
  docker run --privileged --rm tonistiigi/binfmt --install all
  ```

  Each build first asks BuildKit which platforms it can build
  (`buildctl debug workers`) and fails at once with a message naming the
  missing platform and the node when one is not available, rather than
  midway through the build. Emulated steps are slow (a compile can take
  several times longer); a native build node per architecture is not
  needed.
- **Builders**: the Dockerfile and static-site builders build each platform
  from the same Dockerfile (base images must exist for each platform, as
  the official ones do; `ARG TARGETPLATFORM`/`TARGETARCH` tell a step which
  one it builds). Railpack gets the same platform option through its
  BuildKit frontend.
- **Registry, retention and signatures**: the build registry stores the
  index and the platforms' images; the [Images](#build-images) card lists
  an index's platforms and counts its size over all of them, and retention
  deletes an index (the registry's garbage collection then frees its
  platforms' images) together with the signatures of the index and of its
  images. A project that [signs builds](/guide/signatures) signs the index
  and each platform's image (`cosign sign --recursive`); deploys verify and
  pin the index's digest, and Docker on each node pulls its own platform.
- **Provenance**: the [SLSA provenance](/guide/signatures#build-provenance)
  of a multi-platform build is about the index's digest and lists its
  platforms.
- An app that [deploys another app's builds](#apps-that-deploy-another-app-s-builds)
  takes no `platforms` of its own: it runs on nodes of the architectures
  its source app's image was built for.

Set them in the app form under *Build settings* → *Platforms*, in `flotila.yaml`, or in
Terraform (`source.platforms`). Changing them takes effect with the next
build: until then the running image is the earlier one.

### One architecture in a mixed cluster

An app without `platforms` works in a cluster of x86 and ARM machines too;
it just uses the machines of one kind:

- **The app** runs only on nodes of the architecture its image was built
  for. flotila reads it from the image at each deploy. An app deployed by
  an earlier release gets this with its next deploy, so redeploy your apps
  before you add the first machine of another architecture.
- **The build** runs where the app can: on the architecture of its volumes
  and of its [node pool](/guide/placement). When both would do, it prefers
  the one most of the app's nodes have, so the app has the most machines to
  move to when one fails.
- A build is refused when no node that builds has the architecture the app
  needs, with the platform to set.

Images from other registries are treated the same way once the cluster has
more than one architecture: an image without a version for ARM stays on the
x86 nodes. Set `platforms` when the app should run on every machine.

## Build provenance

Every git build records where its image came from: a
[SLSA v1 provenance](/guide/signatures#build-provenance) statement (the
repository, ref and commit, the builder and the digest of its Dockerfile or
Railpack plan, the names of the build arguments and secrets, the platforms,
the times) attached to the image as a cosign attestation, signed with the
project's key when the project [signs its builds](/guide/signatures). The
**Builds** tab shows it per build (*Provenance*), and
`signatures.require_provenance` makes deploys refuse images without a
trusted one.

## Secret scanning

Keys committed to a repository end up in the images flotila builds and
runs. Every git build (and every upload) therefore scans the checked-out
tree for credentials before BuildKit starts, in the build job itself:

- **What it reads**: the text files of the tree (binary files are left
  out, files over 1 MiB are skipped and counted, at most 10,000 files).
  Git submodules are not scanned. After a build whose scan was clean, the
  next build reads only the files changed since that build's commit (for
  apps with a GitHub, GitLab or Gitea connection, whose builds record the
  commit); after findings, a failed scan, a changed ignore list or new
  rules, or with *Rebuild without cache*, it reads every file again, so
  findings keep showing until they are fixed or ignored.
- **What it looks for**: AWS access key IDs, Google Cloud API keys, Azure
  storage account keys and client secrets, GitHub and GitLab tokens, Slack
  tokens and webhook URLs, Stripe live keys, private keys (PEM headers),
  JSON Web Tokens, and long random-looking values assigned to names like
  `*_KEY`, `*_SECRET`, `*_TOKEN` or `password` (at least 16 characters,
  letters and digits, 3.5 bits of entropy per character).
- **What it keeps**: a finding is a file, a line, the rule, the first 16
  hex digits of the value's SHA-256 and at most its first 4 characters. The
  value never leaves the build job: it is not printed, stored or returned.

`source.secret_scan` sets what happens:

```yaml
source:
  repo: https://github.com/acme/shop.git
  secret_scan:
    mode: block            # warn (default), block or off
    ignore:
      - testdata/          # a directory's files
      - "*.example.env"    # a name without / matches in any directory
      - docs/**/*.md       # ** spans directories
      - 3f2a9c1e0b7d4a55   # a finding's hash: a false positive
```

- `warn` (the default): the build goes on; the findings are on the build in
  the **Builds** tab (a *N secrets* chip; the list above the build's log
  with a copy button for each hash), in the `secrets_found` event and
  notification, and in the app's [security checklist](/guide/security-checklist)
  (`secret_scan`: fails while the newest scan has findings).
- `block`: a finding not on the ignore list fails the build before it
  builds (the failure's kind is `secrets`). A scan that cannot run, or a
  file it cannot open (a name with a line break), fails a blocking build
  too.
- `off`: no scan (the checklist warns).

A finding in the repository is in its history too: remove it **and rotate
the credential**. A [guardrail policy](/guide/policies)'s `secret_scan:
warn|block` makes a project's git apps scan at least that way.

`flotila builds findings -a APP [BUILD]` prints the newest (or that) build's
findings (`-all` with the ignored ones), and
`GET /api/apps/{id}/secret-scans` answers them for the newest 20 builds.

## Memory of a build

A build reserves 2 GiB of memory and 1000 MHz. Where no node has that much
free (a 4 GB server has about 1 GB beside the platform), it reserves what
the emptiest node has, at least 256 MB, and may still use up to 2 GiB while
the node has it. A build no node has room for stays *queued* and the Builds
tab and `flotila builds` say what it waits for; it starts by itself once
something is scaled down or a node joins.

## Builds at once

By default every build starts as soon as a node has room for it. **Cluster →
Node pools → Builds run in … at most** limits how many run at the same time in the
whole cluster (`PUT /api/cluster/builds {"max_running": 2}`, admin; 0: no
limit).

The others wait in the order their apps asked. A waiting build is `queued` on the
Builds tab and in `flotila deploy`, with the reason: *waiting for its turn:
2 of at most 2 builds at once are running*.

- An app builds one commit at a time. A newer build replaces the app's
  waiting one, which the Builds tab keeps as *skipped*, and has its
  place in the line.
- The line is stored in the cluster, so it survives an upgrade or the loss of a
  control-plane replica. An
  [uploaded directory](#from-a-local-directory) is the exception: it lies on the replica that took it,
  and its build fails when that replica is gone. Run `flotila deploy` again.
- During a [lockdown](/guide/hardening#lockdown) waiting builds stay where
  they are.

To keep builds off the nodes your apps run on, give them
[a node pool](/guide/placement#a-pool-for-builds).

## When a build fails

A failed build says why at the top of its log on the app's **Builds** tab:
flotila reads the end of the build's log and the build task's events, puts
the failure into one of the kinds below and gives a hint with a link to the
part of this guide that helps. The log lines that matched are shown with it
(at most 20, secrets masked like the build log; they need the `logs` token
scope).

| Kind | What happened | What to change |
|---|---|---|
| `secrets` | the [secret scan](#secret-scanning) found credentials and `source.secret_scan` is `block` | remove (and rotate) them, or ignore a false positive's hash or path |
| `git` | the repository could not be cloned: private (no access), gone, the ref does not exist, or the git host is unreachable | the repository connection or git token ([private repositories](#private-repositories)), `source.repo`, `source.ref` |
| `dockerfile_missing` | the Dockerfile is not at `source.dockerfile` (relative to `source.context`) | the path, or the builder `auto` ([builders](#builders)) |
| `stack_unknown` | no Dockerfile and Railpack found no stack it knows | a Dockerfile, `source.context` in a monorepo, a committed `package.json`/`go.mod`/... ([Railpack](#without-a-dockerfile-railpack)) |
| `platform` | the build node cannot build a platform of `source.platforms` | QEMU binfmt handlers on the build nodes ([multi-platform builds](#multi-platform-builds)) |
| `build_secret` | a secret or argument the Dockerfile asks for is missing | `source.build_secrets`/`build_args` ([build arguments and secrets](#build-arguments-and-secrets)) |
| `disk_full` | the build node ran out of disk | free disk on the node, a `.dockerignore` |
| `oom` | the build ran out of memory: it may use 2 GiB, or less when its node has less left (exit code 137, or an out of memory error) | fewer parallel jobs, `NODE_OPTIONS=--max-old-space-size=1536` as a build argument, or build in CI |
| `push` | the image could not be pushed to the build registry | the registry's address and login on the Components page ([the build registry](#the-build-registry)) |
| `base_image` | a `FROM` image does not exist, needs a login or was rate-limited | the image and tag, credentials for its host under [Registries](/guide/registries) |
| `dependencies` | installing dependencies failed (npm, pnpm, yarn, pip, poetry, Go modules, Bundler, Composer, Cargo, apt) | the lock file, the package versions, a private package's token as a build secret |
| `compile` | the code did not compile (TypeScript, Go, Rust, Java, a bundler) | the error in the matching lines |
| `timeout` | a download timed out | the build nodes' network and DNS, then build again |
| `repo_config` | built, but the [config file in the repository](#config-in-the-repository) was refused | the file |
| `start`, `lost` | the build could not start on its node, or the node went away | build again |
| `unknown` | none of the above: the summary is the last error line of the log | read the log |

The same explanation is in the `build_failed` notification (one line), in
`flotila deploy -wait` when the build fails, in `flotila builds -a APP`
(failed builds with why; `flotila builds -a APP BUILD` for one with its
hint and lines), in the MCP tool `build_explain` and at
`GET /api/apps/{id}/builds/{build}/explain`.

## Builders

`source.builder` picks how the image is made:

| Builder | What it does |
|---|---|
| `auto` (default) | the Dockerfile when the context has one, Railpack otherwise |
| `dockerfile` | always the Dockerfile (`source.dockerfile`, default `Dockerfile`) |
| `railpack` | always [Railpack](https://railpack.com): no Dockerfile needed |
| `static` | a [static site](#static-sites): files served by Caddy |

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

### Static sites

For sites that are only files (Vite, Astro, Hugo, Docusaurus, plain HTML),
`source.static` builds a small image with [Caddy](https://caddyserver.com)
serving them. There is no server code to run, so the service needs no
command.

```yaml
apps:
  site:
    source:
      repo: https://github.com/acme/site
      static:                        # sets builder: static
        command: npm ci && npm run build   # optional; without it the files are served as they are
        image: node:22-alpine        # where the command runs (default)
        dir: dist                    # the files to serve (default: the context)
        spa: true                    # unknown paths get /index.html
        redirects:
          - {from: /old-page, to: /new-page}            # 301
          - {from: /blog/*, to: https://blog.example.com/, code: 302}
    services:
      web:
        port: 8080
        domains: [www.example.com]
```

- **Caching**: files whose name has a content hash (`app.1a2b3c4d.js`,
  `index-BXk2.css`) are cached for a year (`immutable`); everything else is
  revalidated (`no-cache`), so a deploy shows at once.
- **Unknown paths**: with `spa`, `/index.html` (client-side routing);
  without it, the site's `/404.html` with status 404 when it has one.
  `/about` serves `about.html` or `about/index.html`.
- **Compression**: zstd and gzip.
- **Other generators**: set `image` to one with the tool, e.g.
  `hugomods/hugo:exts` with `command: hugo --minify` and `dir: public`.

Caddy listens on `$PORT`, like other builds. Static sites work well with
[sleeping](/guide/sleeping) for rarely visited pages.

## Config in the repository

With `source.config_path` (for example `flotila.yaml`) part of the app's
config lives next to its code and ships with it: each build reads the file
at that path in the build context's repository, and deploying the build
first applies it, so a commit that adds a worker or a cron job deploys it
together with the code (PR previews included).

```yaml
# flotila.yaml in the repository
services:
  - name: web
    port: 3000
    health_path: /healthz
  - name: worker
    command: [bin/worker]
    cpu: 200
    memory_mb: 256
cron:
  - name: cleanup
    schedule: "0 3 * * *"
    command: [bin/cleanup]
release:
  command: [bin/migrate]
env:
  LOG_FORMAT: json
  DATABASE_URL:       # declared: the value comes from flotila
```

- `services` are merged by name, field by field; services the file does
  not name stay as they are. A new service without `count` gets the
  default. `domains`, `path`, `tcp_port`, `udp_port` and `redirect_from` belong to the
  environment (and to each preview) and are refused in the file: set them
  in flotila.
- `cron` and `release` replace the app's cron jobs and release command.
- `env`: a plain value sets the variable (numbers and true/false are kept
  as written); a key without a value only declares it, and the app's
  Config tab lists declared keys flotila has no value for. Secrets stay in
  flotila.
- Anything else is an error. An invalid file fails the build: it is listed
  as failed with the reason, `build_failed` is notified, and the version
  running stays. A build without the file deploys as it is.
- The changes go through the same checks as a save in the UI (validation,
  quotas, env history, as `build:<id>`). Deploying an older build by hand
  applies that build's file.

## Private repositories

Give `source.token` (a read-only token; it is write-only in the API and
stored in the build job's own variable) or use a
[GitHub connection](/guide/github), which hands each build a short-lived
token for just that repository. The same token reaches the Dockerfile as
the BuildKit secret `GIT_AUTH_TOKEN`. Other git hosts: [git over SSH](#git-over-ssh)
with a deploy key.

### Git over SSH

Repositories outside a GitHub, GitLab or Gitea connection (Bitbucket,
Azure DevOps, a self-hosted git server) can be cloned over SSH with a
**deploy key**: set `source.repo` to an SSH address,
`git@bitbucket.org:team/app.git` or `ssh://git@git.example.com:2222/srv/app.git`.

- flotila generates an **ed25519 key per app** when the app is saved. Its
  private half lives only in the build job's own variable
  (`nomad/jobs/flotila-build-<app>/build`), which the build reads through
  its workload identity; the API, the UI, exports and logs never show it.
  The public half is on the app's **Builds** tab (*Deploy key* card), from
  `flotila apps deploy-key` and in `GET /api/apps/{id}/deploy-key`.
- Add the public key to the repository with **read access**:
  GitHub, Gitea and Forgejo: *Settings → Deploy keys*; GitLab: *Settings →
  Repository → Deploy keys*; Bitbucket: *Repository settings → Access keys*;
  Azure DevOps: *User settings → SSH public keys*; a plain git server: the
  git user's `~/.ssh/authorized_keys`.
- A new app with an SSH repository does not build on its first save (the
  key is not on the git host yet): add the key, then press **Deploy**.
- **Host keys are checked strictly** (`StrictHostKeyChecking=yes`, never
  `no`). Give the host's keys in `source.known_hosts` (lines as
  `ssh-keyscan git.example.com` prints them; `[host]:port` for another
  port), or leave it empty: the first fetch then pins the key the host
  presents (*trust on first use*) and the card shows its SHA256
  fingerprint: compare it with the one your git host publishes. The
  control plane makes that first connection; a git host on a private
  network needs a cluster admin to allow `gitops` under
  [outbound requests](/guide/hardening#outbound-requests), or the keys
  given in `source.known_hosts`.
- When the host's key changes later, builds **fail** with "the git host's
  SSH key is not the pinned one". If the change is real, pin it again
  (*Pin again* on the card, `flotila apps deploy-key -pin`) or update
  `source.known_hosts`.
- *Rotate* (`flotila apps deploy-key -rotate`) makes a new key at once:
  add the new public key to the git host before the next build, then
  remove the old one there.
- The source form's branch picker lists the repository's branches over SSH
  with the deploy key (`GET /api/apps/{id}/deploy-key/branches`) once the
  app is saved and the host key pinned.
- Pushes build through the app's webhook (`/hooks/<app>` with its secret):
  GitHub, Gitea and Forgejo style (`X-Hub-Signature-256`), Bitbucket Cloud
  (`X-Hub-Signature`, *repo:push*) and GitLab (`X-Gitlab-Token`).
- A copy of the app (environment copies, clones, branch previews) gets its
  own key, which the git host does not know yet: add it too, or build the
  copy from an image.
- Terraform: `source.known_hosts` and the computed `deploy_key` attribute
  of `flotila_app` (e.g. into a `github_repository_deploy_key`).

## From a local directory

`flotila deploy -dir .` builds what is in a directory, uncommitted changes
included, without a push: the [CLI](/guide/cli) packs it as a tar.gz and
uploads it, and the build runs like one from the repository (the app's
builder, `source.context` and `source.dockerfile` inside the directory),
then deploys. Run it from the repository's root.

- Packed are the files git would commit (tracked and untracked files
  that `.gitignore` does not exclude) when the directory is in a git work
  tree, else every file that its own `.gitignore` does not exclude; then
  without what the directory's
  `.dockerignore` or `.flotilaignore` excludes (the same syntax;
  `.flotilaignore` is for what only the upload should leave out, and its
  `!` lines never bring back what `.dockerignore` excludes), and never
  `.git`. At most 100 MiB compressed.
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
- An app can have no repository at all: `"source": {"upload": true}`
  (what [`flotila init`](/guide/cli#set-up-an-app) creates without a git
  remote; *Local directory* in the UI). Saving it builds nothing
  (`{"waiting": "upload"}`); each `flotila deploy -dir` builds and
  deploys. Builds from a ref, pushes and previews do not apply to it.
- `flotila deploy -dir . -watch` builds and deploys again after every
  change; see [Watch mode](/guide/cli#watch-mode).

## Apps that deploy another app's builds

A worker that runs the web app's image with another command, or a
production app that should run exactly what staging built: build once and
let other apps deploy the result. An app whose source is only `from_app`
follows a git app of the same project (any environment):

```yaml
# flotila.yaml
environments:
  production:
    apps:
      web:
        source: {from_app: shop--staging--web}
        services:
          - {name: web, port: 3000, domains: [shop.example.com]}
```

- Each successful build of the source app is deployed to its followers
  too, through the path a pushed build takes in the follower's own
  environment: a [deploy freeze](/guide/freezes) holds it until the
  window ends, a [protected environment](/guide/approvals) makes it wait
  for an approval (requested by `build of <app>`), image signatures and
  the scan policy apply. A source with a
  [config file in the repository](#config-in-the-repository) applies the
  file first: a build whose file was refused is deployed nowhere.
- A new follower starts from the source's current image (when it has none
  yet, the save answers `{"waiting": "build"}` and the first build
  deploys there too).
- A follower has no repository, builds, webhook or previews of its own:
  *New build* and `POST /api/apps/{id}/build` answer 409. Its **Builds**
  tab lists the source's builds; deploying an older one rolls the follower
  back (or forward) without touching the source. Its deploy hooks only
  redeploy. The source's Builds tab names its followers.
- No chains: a follower's source builds its own image, and an app that
  others follow stays a git app (saving it as an image app or a follower
  answers 422).
- Deleting the source detaches its followers: they become image apps that
  keep the image they run (and `PORT` in their env when their services
  share one port, which flotila sets only for git apps); the delete
  answers 200 with a warning naming them. Image retention keeps the
  images followers run or can roll back to.
- [Environment copies](/guide/concepts#ephemeral-environments) and [previews](/guide/previews) re-point a follower
  to the copy of its source when that is copied too.

In the UI: *Deploy from* → *Another app's builds*. Terraform:
`source { from_app = "shop--staging--web" }`.

## Monorepos

`source.context` is the directory inside the repository to build (for both
builders); `source.dockerfile` is relative to it.

### Watch paths

In a monorepo every push reaches every app built from it. `source.watch_paths`
lists glob patterns, relative to the repository root, that a push's changed
files must match to start a build:

```yaml
source:
  repo: https://github.com/acme/monorepo
  context: services/api
  watch_paths:
    - services/api/**
    - libs/**
    - "!**/*.md"
```

- `*`, `?` and `[...]` match within one path segment; `**` matches any
  number of directories (none included), so `**/*.go` also matches `main.go`
  at the root.
- A pattern that matches a directory covers everything under it:
  `services/api` is the same as `services/api/**`.
- `!` in front excludes. A file counts when it matches an include pattern and
  no exclude pattern; with only excludes, every other file counts.
- Up to 50 patterns. Empty (the default): every push builds.

The changed files come from the push payload (GitHub, GitLab and Gitea list
added, modified and removed files per commit). When the payload is cut short
(GitLab and Gitea list only the newest commits of a large push) or lists no
files, flotila asks the repository's [GitHub App](/guide/github) or
[GitLab/Gitea connection](/guide/gitlab) for the comparison between the
push's `before` and `after` commits. When the changed files stay unknown
(a new branch, a plain webhook without a connection, the API failing or
cutting the list short), the push builds: a missed build is worse than an
extra one.

A push whose files match none of the patterns starts no build. It shows on
the **Builds** tab as *skipped* with the reason and some of its files (the
newest 20 skipped pushes per app are kept), the event log gets a
`build_skipped` event, and the webhook answers `{"status": "skipped",
"reason": ...}` (connection webhooks: `"skipped: <reason>"` per app).
Manual builds (**Deploy** on a git app's page, `POST /api/apps/{id}/build`), [deploy
hooks](/guide/ci#deploy-hooks), uploads and pull request previews
always build.
