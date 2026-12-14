# Components

**Components** in the UI (admins) lists flotila's own Nomad jobs: what each
one is, whether it runs and on which nodes, and which features stop
working without it.

| Component | Job (namespace) | Needed for |
|---|---|---|
| Control plane | `flotila` (default) | every change: deploys, builds, users, settings |
| Edge | `flotila-edge` (default) | domains of apps, status page domains, TCP services |
| Build registry | `flotila-registry` (default) | git builds, deploys from a directory, previews |
| Central logs | `flotila-logs` (flotila-system) | log search and live tail across apps |
| Log collector | `flotila-log-collector` (flotila-system) | the same: ships every task's output |
| Autoscaler and metrics | `flotila-autoscaler` (flotila-system) | app autoscaling, metrics history, `error_rate` and `latency_high` alerts |
| Raft snapshots | `flotila-snapshot` (flotila-system) | [disaster recovery](/guide/disaster-recovery) |
| CrowdSec | `flotila-crowdsec` (flotila-system) | blocking attackers at the edge (managed on the Edge page) |

Each card shows the health:
- **Healthy**: every instance of the current job version runs.
- **Degraded**: fewer run than wanted, or the last run of a periodic job failed.
- **Down**: none runs, or the job is stopped.
- **Scheduled**: a periodic job, with its schedule, next run and last run.
- **Not installed**.

It also shows the image and its version, the job version and when it last
changed.

**Remove** stops and purges an optional component's job, after you type
its job name. Its variable (`nomad/jobs/<job>`, with its settings and
credentials) stays, so installing it again picks them up. The control
plane cannot be removed here. CrowdSec is turned on and off on the
[Edge page](/guide/edge#crowdsec).

## Install and settings

**Install** (on a missing component) and **Settings** (on an installed
one) open the variables of its job file, `deploy/jobs/<name>.nomad.hcl`
of the release the control plane runs (the files are built into the
binary), with their defaults: images, retention, ports, the snapshot
schedule. **Preview changes** asks Nomad for a plan and lists what would
change (`schedule: + 0 4 * * *`, an image tag), and groups that cannot be
placed now (no edge node marked, not enough memory). **Install** or
**Apply** then registers the job. The values are kept in
`flotila/components/<key>`, so the next change starts from them; a
component installed by `install.sh` starts from the file's defaults, and
the preview shows where they differ from what runs.

Credentials stay out of the form: a component that needs them reads its
variable, which `install.sh` or `nomad var put` writes, and the form says
so.

- **Snapshots** need the restic repository, S3 keys and a Nomad
  management token in `flotila-system`; flotila never handles that token.
- **The autoscaler**, with Nomad ACLs, needs the policy
  `flotila-autoscaler` bound to its job (applied by `install.sh`, and kept
  when the job is removed).
- **The edge** runs on nodes with client meta `flotila_edge=true` and,
  with Consul ACLs, reads its token from `nomad/jobs/flotila-edge`.
- **The build registry** is set up first with **Storage and login** on its
  card (domain, S3 bucket or the node's disk, a generated login; see
  [the build registry](/guide/builds#the-build-registry)); the install form
  takes the domain from there.

A missing component also shows the `nomad job run` command, for
installing by hand.

```
GET    /api/components           every component with its state (admin)
GET    /api/components/{key}     one: control-plane, edge, registry, logs,
                                 log-collector, autoscaler, snapshots, crowdsec
DELETE /api/components/{key}     stop and purge an optional component's job → 204;
                                 409 for the control plane and CrowdSec
GET    /api/components/{key}/install  the job file's variables with defaults and
                                 current values, notes
POST   /api/components/{key}/plan     {"variables":{name: value}} → {"type": Added|Edited|None,
                                 "changes", "failed_placements", "warnings"}
PUT    /api/components/{key}     {"variables":{…}}: install or change → {"eval_id","component"}
GET    /api/registry             the build registry's settings: domain, username, endpoint,
                                 region, bucket, access_key_set, secret_key_set,
                                 env_registry, active, component
PUT    /api/registry             {"domain","endpoint","region","bucket","access_key","secret_key"}
                                 (omitted keys kept; no bucket: the node's disk)
POST   /api/registry/test        the same body: write and delete an object in the bucket
```
