# Policies

Policies are guardrails that every app and database save must pass:
"production pulls only from our registry", "no `latest` tags", "at least
two web instances", "every deploy is verified", "nothing bigger than 2
GB", "databases have backups". They are checked when something is saved
(the UI, the API, `flotila apply`, Terraform, templates, environment
copies), so the reason shows up where the change is made, not later in a
failed deploy.

There are two lists:

- **global policies** on the **System** page (global admins), for
  every project;
- **project policies** in the project's settings (admins of the
  project), on top of the global ones.

## A policy

| Field | |
|---|---|
| `name` | lowercase letters, digits and dashes; shown in every message |
| `environments` | the environments it covers; empty: all of them |
| `projects` | global policies only: the projects it covers, `!name` to leave one out; empty: all of them |
| `mode` | `deny` (default): a save that breaks it is refused with 422; `warn`: the save goes through and the response lists `warnings` |
| `registries` | an app's image starts with one of these prefixes (`ghcr.io/acme/`); images flotila builds from git are not checked |
| `no_latest` | an image names a tag other than `latest` (or a digest) |
| `digest` | images are pinned by digest (`name@sha256:…`) |
| `min_instances` | services with a port run at least this many instances (with [autoscaling](/guide/app-autoscaling): the minimum) |
| `verify` | services with domains [verify their deploys](/guide/verification) |
| `max_cpu`, `max_memory_mb` | per instance, for app services and databases |
| `max_memory_max_mb` | what an app service's instance may use: its [`memory_max_mb`](/guide/concepts#memory-above-the-reservation), or `memory_mb` without one (`max_memory_mb` caps the reservation alone) |
| `sizes` | every app service and database matches one of these [size presets](/guide/concepts#size-presets) by name: the same CPU and memory, a service's `memory_max_mb` at most the preset's limit |
| `backups` | databases that can be backed up, and services with volumes, have a backup schedule |
| `replicas` | PostgreSQL, MySQL, MariaDB and MongoDB databases have [replicas](/guide/database-replicas), so losing one machine does not stop them; `environments: [production]` limits it to production |
| `licenses` | `allow` and/or `deny` lists of SPDX license identifiers for the packages in an app's image, from its [SBOM](/guide/scanning#licenses); see [Licenses](#licenses) |
| `node_pools` | the [node pools](/guide/placement) the project's services, one-off jobs and databases, and the [pool the project chose for its builds](/guide/placement#a-pool-for-builds), may run in: names or globs (`*`, `?`), `{project}` for the project's name; see [Node pools](#node-pools) |
| `secret_scan` | `warn` or `block`: git apps [scan their builds for committed secrets](/guide/builds#secret-scanning) at least this way (`source.secret_scan.mode`; off counts below warn) |
| `capacity` | the instances of a saved app or database fit the free resources of their node pools' ready nodes (a pool an autoscaling group can grow passes); without the rule this is only a warning; see [Capacity](/guide/cluster#capacity) |
| `container` | [container hardening](/guide/concepts#hardening) of every service and sidecar: `non_root`, `read_only`, `no_new_privileges`, `cap_drop_all`; see [Container hardening](#container-hardening) |

A policy needs at least one rule. Apps and databases are checked as they
would be deployed, with defaults filled in (a service without `memory_mb`
counts with its default).

```yaml
# flotila.yaml
project: shop
environments: [production, staging]
policies:
  - name: production
    environments: [production]
    registries: [ghcr.io/acme/]
    no_latest: true
    min_instances: 2
    verify: true
    backups: true
  - name: small
    mode: warn
    max_memory_mb: 2048
```

## Node pools

Node pools are how projects get nodes of their own
([placement](/guide/placement)). Without a policy any deployer may name
any pool in a service's `placement`, so a pool keeps projects apart only
by convention. A `node_pools` rule lists the pools a project may use:

```yaml
# global policies (System page, PUT /api/policies)
policies:
  - name: own-pools
    projects: ["!ml"]            # every project but ml
    node_pools: [default, "{project}"]
  - name: ml-pools
    projects: [ml]
    node_pools: [default, "gpu-*"]
```

With these, project `shop` runs in `default` and in a pool named `shop`,
and no other project can place anything in `shop`'s pool; `ml` gets the
`gpu-…` pools.

- **What is checked**: every service's pool, a database's pool, and the
  pool of the app's cron jobs, release command and one-off runs (the pool
  all its services require, else `default`).
- **`default`** is Nomad's pool of nodes that name none: everything
  without a `placement` runs there. It is a pool like the others: leave it
  out of the list to make every service and database name an allowed pool.
- **`prefer`** falls back to `default` when the pool is full, so a
  preferred pool needs both the pool and `default` allowed.
- **Globs** match the whole name: `team-*`, `gpu-?`. `{project}` is
  replaced with the project's name before matching, so one global policy
  gives each project its own pool.
- **The global list is the one that isolates.** A project's own policy is
  set by the project's admins and can only narrow what the global ones
  allow: every policy is checked on its own, so `node_pools: ["*"]` in a
  project lifts nothing. Policies only cover a project's saves; a global
  admin decides which pools exist and what runs in them, and platform
  jobs (builds, backups, scans) run where flotila places them.
- **[Autoscaling groups](/guide/autoscaling)** serve a pool for whoever
  may use it: to reserve an autoscaled pool for one project, name it in
  that project's allowed pools only.

## Container hardening

A policy's `container` asks every service and every sidecar for the
[hardening options](/guide/concepts#hardening) of its container:

| Rule | Passes when |
|---|---|
| `non_root` | `container.user` is set (never root), or the image's own user is not root |
| `read_only` | `container.read_only` is on |
| `no_new_privileges` | `container.no_new_privileges` is on (new services get it by default) |
| `cap_drop_all` | `container.cap_drop` is `["ALL"]` |

```yaml
# global policies: hardened containers in production, everywhere but legacy
policies:
  - name: hardened
    projects: ["!legacy"]
    environments: [production]
    container: {non_root: true, no_new_privileges: true, cap_drop_all: true}
  - name: read-only
    mode: warn
    container: {read_only: true}
```

`non_root` reads the image's config from its registry (with the
[registry credentials](/guide/registries) flotila has,
the same read as [What the image says](/guide/concepts#what-the-image-says))
when a container has no `container.user`: an image without a `USER`, or
with `USER root` or `0`, runs as root. The read is cached (5 minutes per
tag, a day per digest). An image that cannot be read (the registry is down,
no credentials, not pushed yet) is only a warning, also under a deny rule:
a save is refused only for an image known to run as root. A git app is
checked once it has a build, when the build deploys. The fix for an image
that runs as root is a user it works with in `container.user`
(`"1000:1000"`, `"node"`).

Messages name the service (and sidecar) and what to set:

```
422 policy: hardened: service web: image nginx:1.27 runs as root; set container.user to a non-root user (uid:gid); hardened: service worker: set container.cap_drop to ["ALL"]
```

## Licenses

A policy's `licenses` checks the packages in an app's image against SPDX
license identifiers, using the SBOM that [image scanning](/guide/scanning)
keeps for the image:

```yaml
policies:
  - name: no-copyleft
    environments: [production]
    licenses:
      deny: [GPL-3.0-only, GPL-3.0-or-later, AGPL-3.0-only, AGPL-3.0-or-later]
  - name: known-licenses
    mode: warn
    licenses:
      allow: [MIT, Apache-2.0, BSD-2-Clause, BSD-3-Clause, ISC, unknown]
      missing: warn
```

| Field | |
|---|---|
| `allow` | only these identifiers pass; empty: anything not denied |
| `deny` | these identifiers never pass (deny wins over allow) |
| `missing` | an image without an SBOM yet: `warn` (default), `deny` or `allow` (say nothing) |

- Identifiers are SPDX ones (`MIT`, `Apache-2.0`, `GPL-2.0+`,
  `LicenseRef-acme`): letters, digits, dots and dashes with an optional
  `+`, at most 100 per list, compared without regard to case. Spellings
  SPDX defines as the same license match each other: `GPL-2.0+` is
  `GPL-2.0-or-later`, and the deprecated bare GNU identifiers (`GPL-3.0`,
  `LGPL-2.1`, `AGPL-3.0`) are the `-only` ones.
- `unknown` stands for a package without license data, or whose license
  text is not an SPDX expression (`BSD 3-Clause`). Put it in `deny`, or
  leave it out of an `allow` list, to refuse such packages.
- A package's license is an SPDX expression: `MIT OR Apache-2.0` passes
  when any alternative passes, `MIT AND Zlib` when every part does,
  `GPL-2.0-only WITH Classpath-exception-2.0` counts as `GPL-2.0-only`.
  A package with several licenses needs all of them to pass.

**When**: license rules are checked when an image is new to an app (a
new app, a changed image, a `PATCH`, `flotila apply`, a rollout, a
build that is about to deploy), not on every save, as only a new image
changes them and a later policy should not block an env change. A deny
policy then refuses with the packages it found (the first ten):

```
422 policy: no-copyleft: image ghcr.io/acme/web:2: 1 package with licenses the policy does not allow: readline 8.2 (GPL-3.0-only)
```

**Without an SBOM**: an image that has not been scanned yet (or with
scanning off) has no package list. By default (`missing: warn`) the
deploy goes through with a warning, so a scan that has not run never
holds a deploy; the image is scanned right after and shows up in the
violations if it breaks the rules. `missing: deny` refuses image apps
until the image has an SBOM: with image scanning on, the refused image is
queued for a scan (Security page) and the same deploy goes through once
it has been scanned. Images flotila builds are deployed before any scan can see them,
so for them `missing: deny` only warns; the scan after the deploy lists
them if they break the rules. Only the app's own image is scanned:
sidecar images are not checked.

Violations show on the project's policy card, in the **Licenses** table
of the Security page (`GET /api/scans/licenses`) and per package on the
app's Security tab, with a CSV download.

## What a save sees

A save that breaks a deny policy fails with the policy's name and what
to change:

```
422 policy: production: service web: 1 instances, at least 2; production: image nginx:latest: give a version tag, not latest
```

A warn policy's findings come back in the response's `warnings` (the UI
shows them as a notice after saving). `flotila plan` lists both for
each change it would make, and `flotila apply` stops at the first change
a deny policy refuses.

Policies apply to saves, not to what already runs: adding a policy does
not stop or change anything. The project's policy card lists what breaks
the policies now (`GET /api/projects/{project}/policies/violations`):
each of those is refused, or warned about, on its next save. Changes held
for a [deploy approval](/guide/approvals) are checked when they are
approved and replayed.

## Who changes them

Global policies need a global admin; a project's policies need an admin
of the project, so a deployer cannot lift the rule that limits them. Only
a global policy may name `projects`: a project's own cover that project.
Leaving `policies` out of a project PUT (or of `flotila.yaml`) keeps
them; an empty list removes them. Removing an environment from the
project removes it from the policies' lists (a policy left with none of
its environments goes away rather than covering all of them).

## API

```
GET  /api/policies                                   global policies
PUT  /api/policies {"policies":[…]}                  replace them (admin)
PUT  /api/projects/{project} {"policies":[…]}        a project's own (admin of the project)
GET  /api/projects/{project}/policies/violations     what breaks them now
GET  /api/apps/{id}/licenses[?format=csv]            an app's licenses and verdicts
GET  /api/scans/licenses                             licenses of every app you can see
```

See the [API reference](/reference/api).
