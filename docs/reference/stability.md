# Stability

flotila is at **0.x**. It is used in production, but its interfaces can
still change between minor releases. This page says what that means, what
is kept stable, and how changes that need your attention are announced.

## Versions

flotila follows [semantic versioning](https://semver.org/) with the 0.x
rules:

- **0.MINOR.0** (for example 0.22.0 → 0.23.0) adds features and may
  contain breaking changes. Each one is listed in the release's
  **Breaking / action needed** section.
- **0.MINOR.PATCH** (for example 0.23.0 → 0.23.1) contains fixes only and
  no breaking changes.
- **1.0** will mean the interfaces below change incompatibly only in a new
  major version.

Security fixes go into the latest minor release only; see the
[security policy](https://github.com/pipozzz/flotila/blob/main/SECURITY.md).

## What is treated as stable

Within 0.x these are kept compatible wherever possible, and any
incompatible change is announced as breaking:

- **The HTTP API**: the paths, methods and JSON fields in the
  [API reference](/reference/api) and the [OpenAPI description](/reference/api#openapi).
  New fields and routes are added without notice; clients should ignore
  fields they do not know. Removing or renaming a path or field, or
  changing what a field means, is a breaking change.
- **`flotila.yaml`**: the format of [export, plan and apply](/guide/as-code)
  and [GitOps](/guide/gitops). A file that applied on one release applies
  on the next with the same result, or the release notes say otherwise.
- **The Terraform provider's resources and data sources**: their
  attributes and behaviour. The provider has its own version and is
  released separately; see [Projects as code](/guide/as-code).
- **Stored state**: everything flotila keeps in Nomad Variables. A newer
  release migrates it on its first start (numbered, append-only
  migrations, after a backup under `flotila/backup/`), and older records
  keep working without a migration. You never edit stored state by hand
  to upgrade.
- **The CLI's commands and flags** that the docs describe, and the output
  of its `-json` flags.

Not covered: the web UI's layout, Go packages under `internal/`, the
exact Nomad job specs flotila renders (they can change in any release and
are applied at an app's next deploy or by
[re-rendering platform jobs](/guide/upgrading#platform-jobs)), log
messages, and anything marked experimental in the docs.

## How breaking changes are announced

- The release notes on
  [GitHub Releases](https://github.com/pipozzz/flotila/releases) say what
  changed and give the upgrade steps.
- [CHANGELOG.md](https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md)
  lists every release with a **Breaking / action needed** section first
  ("None" when a release needs nothing beyond the usual upgrade), then the
  features with their issue numbers.
- A behaviour change that existing setups can notice (for example a delete
  that now goes to the trash, or a check that now fails on an invalid
  certificate) is listed there even when no API field changed.

## Upgrading

Upgrade one release at a time or straight to the latest; follow
[Upgrading](/guide/upgrading) and the **Breaking / action needed** items of
every release in between. Going back to an older release is described
under [Going back](/guide/upgrading#going-back).

## What is tested before a release

- Every change runs the unit tests and the integration test against a real
  Nomad, Consul and Docker in CI ([Development](/reference/development)).
- Before each minor release the HA failure scenarios (killed nodes, lost
  quorum, edges, rolling control-plane updates) are re-run on the
  three-node test cluster, and the results are recorded in
  [`test/ha/README.md`](https://github.com/pipozzz/flotila/blob/main/test/ha/README.md).
