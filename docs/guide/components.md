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
| Tracing | `flotila-traces` (flotila-system) | [trace search](/guide/tracing) and the waterfall view |
| Trace collector | `flotila-trace-collector` (flotila-system) | apps' spans; while it runs, deploys set the `OTEL_*` env |
| Continuous profiling | `flotila-profiles` (flotila-system) | [flame graphs](/guide/profiling) per app and service; while it runs, deploys set the `PYROSCOPE_*` env |
| Autoscaler and metrics | `flotila-autoscaler` (flotila-system) | app autoscaling, metrics history, `error_rate`, `latency_high` and [SLO](/guide/slo) alerts |
| Raft snapshots | `flotila-snapshot` (flotila-ops) | [disaster recovery](/guide/disaster-recovery); installed by `bootstrap.sh`, not from this page |
| Shared storage | `flotila-storage-csi` (flotila-system) | [volumes not tied to a node](/guide/shared-storage) (preview; managed on the Shared storage page) |
| CrowdSec | `flotila-crowdsec` (flotila-system) | blocking attackers at the edge (managed on the Edge page) |

Each card shows the health:
- **Healthy**: every instance of the current job version runs.
- **Degraded**: fewer run than wanted, the last run of a periodic job
  failed, or the job runs where an older release put it (the card says
  what to do).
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

The Raft snapshot job runs in the namespace `flotila-ops`, where the
control plane may read jobs but not change them: the page shows its
schedule and runs, and `bootstrap.sh` (through `install.sh`) installs,
updates and removes it. Its identity may save a snapshot of the whole
cluster, so it stays out of the control plane's reach; see
[Disaster recovery](/guide/disaster-recovery#the-snapshot-job).

## Install and settings

**Install** (on a missing component) and **Settings** (on an installed
one) open the variables of its job file, `deploy/jobs/<name>.nomad.hcl`
of the release the control plane runs (the files are built into the
binary), with their defaults: images, retention, ports. **Preview changes** asks Nomad for a plan and lists what would
change (`retention: 7d → 14d`, an image tag), and groups that cannot be
placed now (no edge node marked, not enough memory). **Install** or
**Apply** then registers the job. The values are kept in
`flotila/components/<key>`, so the next change starts from them. A
component installed by hand (`install.sh`, `nomad job run -var …`) starts
from the variables Nomad kept with its job, else from the file's
defaults; the preview shows where they differ from what runs. flotila
registers the job with its source and variables too, as `nomad job run`
does.

## Updates

A new flotila release brings new job files: newer images in their
defaults (the edge's image follows `deploy/caddy/VERSION`) and fixed images
in the files. A component whose job runs other
images than this release's file would is marked **Update available**, with
`running → release` per image. **Update** opens the same form with this
release's values, and the preview shows the whole change before **Apply**.

An image variable moves to the new default only when it followed the
default of the release that installed it (for one installed by hand: the
same repository with another tag). An image you set yourself stays, and
your other values (ports, retention) are kept. Updates roll out
like any job change: the job's `update` block (one at a time, auto revert
for services).

The control plane itself is upgraded on the [Cluster page](/guide/cluster#upgrades)
page, node by node.

Credentials stay out of the form: a component that needs them reads its
variable, which `install.sh` or `nomad var put` writes, and the form says
so.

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
GET    /api/components           every component with its state (admin); "update":
                                 {"variables":[{variable,from,to}],"images":["running → release"]}
                                 when this release's job file runs other images; "warning":
                                 what to fix outside flotila (a job in its old namespace)
GET    /api/components/{key}     one: control-plane, edge, registry, logs,
                                 log-collector, traces, trace-collector, profiles, autoscaler,
                                 snapshots, crowdsec
DELETE /api/components/{key}     stop and purge an optional component's job → 204;
                                 409 for the control plane, CrowdSec and snapshots
                                 ("installer": "bootstrap.sh": installed only there;
                                 install, plan and PUT answer 409 too)
GET    /api/components/{key}/install  the job file's variables with defaults and
                                 current values, notes
POST   /api/components/{key}/plan     {"variables":{name: value}} → {"type": Added|Edited|None,
                                 "changes", "failed_placements", "warnings"}
PUT    /api/components/{key}     {"variables":{…}}: install, change or update (omitted values:
                                 the form's, with this release's images) → {"eval_id","component"}
GET    /api/registry             the build registry's settings: domain, username, endpoint,
                                 region, bucket, access_key_set, secret_key_set,
                                 env_registry, active, component
PUT    /api/registry             {"domain","endpoint","region","bucket","access_key","secret_key"}
                                 (omitted keys kept; no bucket: the node's disk)
POST   /api/registry/test        the same body: write and delete an object in the bucket
```
