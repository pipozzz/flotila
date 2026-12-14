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

Components that are not installed show the command to run their job file
from `deploy/jobs/` (with its variables, see each guide); `bootstrap.sh`
installs them on a new cluster. Installing, configuring and upgrading
components from this page is planned.

```
GET    /api/components           every component with its state (admin)
GET    /api/components/{key}     one: control-plane, edge, registry, logs,
                                 log-collector, autoscaler, snapshots, crowdsec
DELETE /api/components/{key}     stop and purge an optional component's job → 204;
                                 409 for the control plane and CrowdSec
```
