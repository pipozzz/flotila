# Alert runbooks

What to do when an [alert](/guide/notifications#alerts) fires. Each alert
rule without a [runbook of its own](/guide/notifications#runbooks) links to
its section here, so the link in a notification, an incident, the inbox or
the Diagnose tab lands on the right advice.

Give a rule your own runbook when you know more than this page: a page of
your wiki, or a heading of the app's or database's notes
(`"runbook": "notes#on-call"`).

For anything about one app, start with **Diagnose** (the app's Diagnose
tab, or `flotila doctor -a project/environment/app`): it checks instances,
the last deploy, health checks, memory, the edge, databases and more at
once, and shows the firing alert with its runbook. For the cluster,
`flotila doctor` runs the [platform health checks](/guide/cluster#health-checks).

## Node down {#node-down}

A node stopped answering Nomad's heartbeats. Its instances are placed on
other nodes; volumes on it (databases, apps with volumes) stay with it, so
those stay down until it is back.

- Check the machine: is it running, reachable over SSH, out of memory or
  disk? `systemctl status nomad` on it.
- Cluster page: which jobs ran there. Databases without
  [replicas](/guide/database-replicas) wait for the node.
- Planned work? Drain the node first or schedule a [maintenance
  window](/guide/cluster#scheduled-maintenance): drained nodes and nodes
  in a window do not alert.
- Gone for good: [remove the node](/guide/cluster#remove-a-node) and
  restore what lived on its volumes from backups.

## Service down {#service-down}

A service of an app or database runs fewer instances than it should.

- `flotila status -a …`: which instances are missing and why (pending,
  failed). The app page's banner explains a failed deploy.
- No room: placement failures name the missing resource (CPU, memory, a
  node pool, a GPU). Lower the reservation, add a node or widen the
  [placement](/guide/placement).
- Image pull errors: the tag exists? [Registry
  credentials](/guide/registries) for the host?
- Instances start then die: see [crash loop](#crash-loop).

## Crash loop {#crash-loop}

Instances of a service keep exiting (restarts and failed instances in the
last 15 minutes).

- `flotila logs -a … -s <service>`: the last lines before each exit.
- Exit code 137 or "OOM killed": the service needs more memory (see
  [memory high](#memory-high)).
- A failing [health check](/guide/concepts) restarts healthy processes:
  check its path, port and grace.
- It started with a deploy: [roll back](/guide/cli#deploy-and-roll-back)
  to the previous version, then fix it.
- A missing env key or database: the Diagnose tab's env and databases
  checks.

## Memory high {#memory-high}

An instance uses most of its reserved memory (or of `memory_max_mb` when it
bursts). Above 100% it is killed.

- Metrics tab: a steady climb is a leak, a step is a new workload.
- Raise `memory_mb` (or `memory_max_mb`, see [memory above the
  reservation](/guide/concepts#memory-above-the-reservation));
  [right-sizing](/guide/rightsizing) suggests a value from real use.
- Restart the service to buy time while the cause is found.

## Disk high {#disk-high}

A disk of a node is filling up.

- On the node: `df -h`, `du -sh /opt/nomad/* /var/lib/docker`. Docker
  images and build caches are common culprits: `docker image prune`.
- Volumes: the [volume sizes](/guide/volumes) show which app or database
  grows.
- Central logs keep a disk budget (`LOGS_MAX_DISK_MB`); lower it if logs
  are the problem.
- Add disk or move volumes' owners to a node with room.

## Error rate {#error-rate}

A share of a service's requests is answered with 5xx at the edge.

- `flotila logs -a …` and [traffic analytics](/guide/traffic): which
  paths fail, since when.
- 502/503 from the edge itself: no healthy instance (see [service
  down](#service-down)) or a [proxy timeout](/guide/edge).
- Started with a deploy: roll back, or let [deploy
  verification](/guide/verification) do it next time.
- A database behind it: its Health card (connections, long transactions).

## Latency high {#latency-high}

The 95th percentile response time at the edge is over the threshold.

- [Traces](/guide/tracing) show where the time goes; [profiles](/guide/profiling)
  what the CPU does.
- CPU at its reservation: more CPU or more instances
  ([autoscaling](/guide/app-autoscaling)).
- Slow queries: the database's [query insights](/guide/database-insights#query-insights)
  and [explain](/guide/database-insights#explain).

## Check down {#check-down}

An [uptime check](/guide/uptime) failed several runs in a row.

- The check's page shows the reason per run and per location: a timeout,
  a status code, a missing keyword, a TLS error.
- One location only: a network problem between it and the target, not the
  app.
- The app behind it: see [service down](#service-down) and [error
  rate](#error-rate).
- Planned downtime: a status page's [scheduled
  maintenance](/guide/uptime#scheduled-maintenance) pauses its checks.

## Certificate expiring {#cert-expiring}

A TLS certificate runs out soon: an https check's, an [uploaded
certificate](/guide/edge#own-certificates) or a [client certificate
CA](/guide/edge#client-certificates).

- ACME certificates of the edge renew themselves; one that does not: the
  Edge page's certificates show Caddy's error (DNS not pointing at the
  edge, port 80 blocked, a rate limit).
- Uploaded certificates: upload the renewed chain and key in the project's
  Certificates card.
- A check of a site elsewhere: tell its owner.

## SLO fast burn {#slo-fast-burn}

A service spends its [error budget](/guide/slo#error-budget-and-burn-rate)
fast enough to use 2% of a month's budget in an hour. Act now: this is an
outage or close to one. Treat it like [error rate](#error-rate) and
[latency high](#latency-high); roll back a recent deploy first.

## SLO slow burn {#slo-slow-burn}

The same over 6 hours: a smaller but lasting problem. Look at what
changed in the last hours (deploys, traffic, a dependency) before the
budget is gone.

## Cost budget {#budget}

A project's or environment's monthly cost forecast reaches a threshold of
its [budget](/guide/costs#budgets).

- Costs page: which apps and databases cost most, and the right-sizing
  savings.
- [Idle apps](/guide/costs) can sleep or be paused; ephemeral
  environments can expire sooner.
- Or raise the budget if the growth is expected.

## Cost anomaly {#cost-anomaly}

A project's, app's or database's last 24 hours cost much more than the
days before ([cost anomalies](/guide/costs#cost-anomalies)); the alert
names the likely cause.

- `instances`: who scaled it? The app's Activity tab and deploy history
  show the change; an [autoscaled](/guide/app-autoscaling) service may
  have hit its maximum under load or a bad metric.
- `resources`: a bigger reservation (the deploy diff) or new cluster
  prices; [right-sizing](/guide/rightsizing) shows what it uses.
- `new`: an app or database nobody expected; a forgotten copy or preview
  environment is a usual one.
- Expected: raise the project's `costs.anomalies.min_daily`, or wait; it
  resolves once the median catches up (about a week).

## Stale secret {#secret-stale}

An env key the project's [secrets policy](/guide/env#stale-secrets) counts
as a secret has not changed for its `max_age_days`.

- Rotate it at its source (the provider's console, the other service),
  then set the new value (`flotila env set`, or the Settings tab). The
  alert resolves when the key changes.
- Not a secret after all: narrow the policy's patterns.

## Volume high {#volume-high}

A volume is larger than the threshold, or (with `growth`) grows faster.

- [Volume sizes](/guide/volumes) per app or database, and their trend.
- A database: old data, bloat ([maintenance](/guide/database-insights#maintenance)),
  WAL kept by a replica or slot that stopped.
- Raise the threshold if the size is expected; make sure the node has room.

## Quota exceeded {#quota-exceeded}

A project's volumes reach its `volume_gb` [quota](/guide/concepts#volume-size);
at 100% new volumes are refused. Free space (delete what is not needed,
empty the [trash](/guide/trash)) or raise the quota.

## Transaction ID wraparound {#db-wraparound}

A postgres database's oldest unfrozen transaction ID approaches
wraparound; near 100% postgres stops accepting writes.

- Run VACUUM from the database's [Maintenance](/guide/database-insights#maintenance)
  card (VACUUM freezes old rows), and give the database a
  `maintenance.schedule`.
- Something holds back the cleanup: a [long transaction](#db-long-transaction),
  an abandoned replication slot or prepared transaction.
- See the [wraparound alert](/guide/database-insights#wraparound-alert).

## Database connections {#db-connections}

Client connections approach `max_connections`; at 100% new ones are
refused.

- The database's insights: connections per user and app, idle ones;
  terminate what leaked.
- Apps with many instances: a [connection pooler](/guide/database-replicas#connection-pooler)
  (postgres) or smaller pools in the apps.
- Raise `max_connections` in the database's
  [parameters](/guide/databases) if the memory allows it.

## Long transaction {#db-long-transaction}

A client keeps a transaction or a statement open for long; it holds locks
and keeps old row versions from being cleaned up.

- The database's Health card names it (for deployers with the `addons`
  scope); the insights' connections list can cancel or terminate it.
- A migration or report that runs long on purpose: a rule with a higher
  threshold for that database.

## Replication lag {#db-replication-lag}

A [replica](/guide/database-replicas) is behind its primary, or stopped
replicating.

- Heavy writes on the primary, a slow or busy node of the replica.
- Stopped: the replica's logs; a replica that cannot catch up can be
  [resynced](/guide/database-replicas#postgres-replicas).
- Reads that must be fresh should not go to the replica (`replica` links).

## Cron run missed {#cron-missed}

A [cron entry](/guide/cron#alerts) started no run within its grace after a
scheduled time.

- The Cron tab's history: did the last run fail to start (placement,
  image pull)? `flotila cron runs …`.
- A previous run still running blocks the next one: see [cron run
  slow](#cron-slow).
- Run it now from the Cron tab once the cause is fixed.

## Cron run slow {#cron-slow}

The newest run of a cron entry takes longer than its `max_duration`.

- Its output on the Cron tab; a stuck run can be stopped there.
- Grown data: more resources, or raise `max_duration`.

## Backup repository check failed {#backup-check-failed}

The newest [check of a backup repository](/guide/database-backups#repository-checks-and-key-rotation)
found errors: backups in it may not restore.

- The check's output on the Components page (Backup repositories).
- Storage errors (S3 permissions, a full disk): fix them and run the check
  again.
- Damaged data: take fresh backups now; a [second
  repository](/guide/database-backups#backup-retention-and-a-second-repository)
  keeps copies elsewhere.

## Backup anomaly {#backup-anomaly}

A database's or app's newest backup is much smaller or slower than usual,
or the last backups failed ([backup anomalies](/guide/database-backups#backup-anomalies)).

- Smaller: check the data now (row counts in the SQL console, the app's
  own view). Lost data or a backup of the wrong database: restore from a
  snapshot before the drop, and [pin](/guide/database-backups#pinned-backups)
  it so retention keeps it while you look.
- An expected drop (a cleanup, a purge): the next normal backups resolve
  it; a restore, refresh or import starts the comparison afresh by itself.
- Slower: the repository's storage or network, a busy database, grown
  data; the backup job's log is on the Backups tab.
- Failing: the job's log; the repository's credentials or space are the
  usual cause.

## DNS record failed {#dns-record-failed}

A domain with [managed DNS records](/guide/domains#managed-dns-records) has
A records flotila did not create, or the DNS provider refuses changes.

- A conflict: remove the other A record at your provider (flotila never
  touches records it did not create), or stop managing the name.
- Refused changes: the edge DNS credentials and their permissions, the
  provider's rate limits.

## Job changed outside flotila {#job-drift}

Someone with Nomad access changed a job flotila renders. The Security page
shows the change: **Restore** registers flotila's version again,
**Accept** keeps the change ([jobs changed outside
flotila](/guide/hardening#jobs-changed-outside-flotila)). Find out who
holds a Nomad token that can do this.

## Domain expiring {#domain-expiring}

The registration of a domain flotila serves runs out (or ran out): every
name under it stops resolving when the registry deletes it.

- Renew it at the registrar the alert names, and turn on auto-renew.
- Check the payment method on the registrar's account: auto-renew that
  fails is the usual cause.
- The Edge page's **Domain registrations** card (and the project's Domains
  card) shows the new expiry after **Refresh**; the alert resolves then.

## Domain on hold {#domain-status}

The registry shows a hold (`clientHold`, `serverHold`) or the steps before
deletion (`redemptionPeriod`, `pendingDelete`, `pendingRestore`) for a
domain flotila serves: its names may no longer resolve.

- `clientHold` is set by the registrar: an unpaid renewal, an unverified
  contact email or an abuse complaint. Ask the registrar.
- `redemptionPeriod`: the registration expired and was deleted; the
  registrar can still restore it, usually for a fee. Act at once.
- `serverHold` is set by the registry: the registrar has to sort it out.

## Pool capacity low {#capacity-low}

A node pool's instances reserve most of its CPU or memory: new deploys and
bigger reservations stop fitting ([capacity](/guide/cluster#capacity)).

- The Cluster page's **Node pools** card shows the pool, its largest free
  node and how fast it fills.
- Add a node to the pool ([add a node](/guide/cluster#add-a-node)) or an
  [autoscaling group](/guide/autoscaling) for it.
- Lower reservations that are higher than the use
  ([right-sizing](/guide/rightsizing)), pause idle apps
  ([idle apps](/guide/costs#idle-apps)).

## Shared storage down {#storage-down}

Apps cannot read or save files in their volumes on
[shared storage](/guide/shared-storage). The alert says what does not answer;
the **Shared storage** page shows the rest.

- **The metadata database**: are both database servers running at your
  provider? Start them; the database comes back by itself. On a server,
  `systemctl status flotila-patroni` and `journalctl -u flotila-patroni -n 50`
  say what it waits for. If both are lost, add new ones on the page and
  [restore the metadata](/guide/shared-storage#restore-the-metadata).
- **The bucket**: check the provider's status page and that the keys still
  work and were not removed. New keys go into **Settings** and reach the running volumes within a minute.
- **A full disk**: enlarge the server's disk, or free space outside
  `/var/lib/flotila-storage`. Never delete files in there.
- Once it is back, restart apps that still report I/O errors.

## Shared storage degraded {#storage-degraded}

Shared storage works, but the next failure would hurt more.

- **No standby, or a server that does not report**: start the server at your
  provider. If it is lost for good, remove it on the **Shared storage** page
  and add another; it copies the data by itself.
- **A disk filling up**: enlarge it.
- **Volumes do not mount on a node**: the message says why. Run the release's
  `bootstrap.sh` again on that node if it does not go away.
- **A volume waits for another node**: an instance still runs where the volume
  is. If that node hangs, **Take from node** and restart the app.
- **A late backup or copy**: check the backup bucket's keys and space, then
  press **Back up now** or **Copy now**.

## New error {#error-new}

An app printed an error never seen before, or one resolved on its
**Errors** tab came back ([error tracking](/guide/logs#error-tracking)).

- Open the app's **Errors** tab: the group's latest occurrence, its stack
  trace, the deploy it first appeared in and links to the log search and
  the trace.
- A new group right after a deploy: compare with the previous deploy (the
  Deploys tab, [deploy history](/guide/concepts#deploy-history)) and roll back.
- Fixed: **Resolve** the group; if it comes back it opens again as a
  regression. Noise you accept: **Ignore** it.

## Log lines {#log-match}

A [log rule](/guide/notifications#log-rules) counted matching lines. The
rule's text says what it looks for; open the [logs](/guide/logs) with the
same filters (the alert names the rule) and read the lines around them.

## App metric {#metric}

A value of an app's own [metrics](/guide/app-metrics#alert-rules) crossed
its rule's threshold. What it means is the app's own: give such rules a
runbook of your own.
