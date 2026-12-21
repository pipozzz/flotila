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
| `mode` | `deny` (default): a save that breaks it is refused with 422; `warn`: the save goes through and the response lists `warnings` |
| `registries` | an app's image starts with one of these prefixes (`ghcr.io/acme/`); images flotila builds from git are not checked |
| `no_latest` | an image names a tag other than `latest` (or a digest) |
| `digest` | images are pinned by digest (`name@sha256:…`) |
| `min_instances` | services with a port run at least this many instances (with [autoscaling](/guide/app-autoscaling): the minimum) |
| `verify` | services with domains [verify their deploys](/guide/verification) |
| `max_cpu`, `max_memory_mb` | per instance, for app services and databases |
| `max_memory_max_mb` | what an app service's instance may use: its [`memory_max_mb`](/guide/concepts#memory-above-the-reservation), or `memory_mb` without one (`max_memory_mb` caps the reservation alone) |
| `backups` | databases that can be backed up, and services with volumes, have a backup schedule |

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
of the project, so a deployer cannot lift the rule that limits them.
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
```

See the [API reference](/reference/api).
