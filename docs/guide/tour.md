# A 15-minute tour

The fastest way to see what flotila does is to break something on
purpose and watch the platform react. This tour deploys flotila's demo
app, **flotila hello**, and then walks through a canary, a rollback, logs
and traces, autoscaling, alerts, an SLO, cron jobs and a backup.

flotila hello is a guestbook. Its page shows which instance and version
answered each request, in a colour per version. It keeps messages in
Postgres, and a worker answers each one from a Redis queue. Two buttons
slow it down or make it fail for a few minutes. Its code is in
[`examples/hello`](https://github.com/pipozzz/flotila/tree/main/examples/hello)
of flotila's repository.

![The demo's page: version 1 in blue and version 2 in green share the traffic during a canary](/screenshots/hello.png)

**You need** a cluster: steps 1-3 of [Getting started](/guide/getting-started),
or a single server from [bootstrap.sh](/guide/install). The cluster
also needs the build registry, which bootstrap.sh installs. Some steps
need an optional component; install it on the **Components** page first.
A step that needs one says which. Without it, skip that step.

| Step | Shows | Needs |
|---|---|---|
| [1. Deploy](#_1-deploy-the-demo-2-min) | template, git build, release command | the build registry |
| [2. Look around](#_2-look-around-1-min) | instances, Postgres, Redis | |
| [3. A canary](#_3-a-canary-3-min) | canary deploys, promote | |
| [4. Roll back](#_4-roll-back-1-min) | deploy history, diffs | |
| [5. Logs and traces](#_5-logs-and-traces-2-min) | central logs, one trace across a queue | Central logs, Tracing |
| [6. Autoscaling](#_6-autoscale-the-worker-2-min) | scaling on a queue's length | App autoscaling |
| [7. Break it](#_7-break-it-on-purpose-3-min) | alerts, SLO burn, traffic | App autoscaling (Traffic: Central logs) |
| [8. Cron and runs](#_8-cron-jobs-and-one-off-runs-1-min) | cron history, one-off commands | |
| [9. Backups](#_9-a-backup-and-a-restore-1-min) | backup, restore | a backup repository |

## 1. Deploy the demo (2 min)

On a new cluster, the **Overview** offers *Try the demo app*, and so
does the *First app* step of **Setup**. Both create a project and open
the template. On a cluster that already has projects, open
**Templates** → *flotila hello (demo)* → *Deploy* and pick an
environment.

The form asks for one value, the domain. With an
[apps domain](/guide/domains) it is filled in, for example
`hello.apps.example.com`, and works at once. Otherwise give a name whose
DNS record points at your edge. Then click *Deploy*. flotila now does
the following:

1. It creates two databases, `hello-db` (postgres, backed up daily) and
   `hello-redis` (redis), and links them to the app. That link is where
   `DATABASE_URL` and `REDIS_URL` come from.
2. It builds the app from `examples/hello` in flotila's repository. The
   **Builds** tab shows BuildKit running its Dockerfile.
3. It runs the release command `migrate` once with the new image (the
   **Release** tab). The tables exist before any instance starts.
4. It deploys two `web` instances behind your domain and one `worker`.
   It also registers the hourly `cleanup` cron job.

The first build takes a minute or two. Prefer files? The same app as
code is in
[`examples/hello/flotila.yaml`](https://github.com/pipozzz/flotila/blob/main/examples/hello/flotila.yaml):

```sh
curl -fsSLO https://raw.githubusercontent.com/pipozzz/flotila/main/examples/hello/flotila.yaml
HELLO_DOMAIN=hello.apps.example.com flotila apply -f flotila.yaml
```

## 2. Look around (1 min)

Open the domain. The header shows the version (`1`), the instance that
rendered the page, its node and the build. **Who answers** asks the app
every second, and each box is one answer. Both instances run version 1,
so every box has the same colour; hover a box to see its instance.

Sign the guestbook. The message is saved in Postgres, its ID goes onto
the Redis queue, and within a second the worker answers it. The reply
names the worker's instance.

On the app's page in flotila, the **Overview** shows the two services,
their instances and the linked databases. **Metrics** charts CPU and
memory per service. With app autoscaling installed, it also charts the
app's own metrics from `/metrics`: try `hello_http_requests_total` or
`hello_queue_depth` (see [App metrics](/guide/app-metrics)).

## 3. A canary (3 min)

The `web` service deploys with `strategy: canary` and `weight: 25`. A
new version starts as one extra instance that gets a quarter of the
requests, and the old instances keep running until you decide.

1. On the app page, open **Settings** → *Environment variables*, change
   `APP_VERSION` from `1` to `2`, and save.
2. Watch the demo's page. A new colour appears in **Who answers** at
   about one box in four, and the line under it counts the share per
   version.
3. The app's **Overview** shows a *Canary* card with *Promote* and
   *Abort*. Click *Promote*: version 2 replaces the old instances, and
   the page turns to the new colour.

If you do nothing, the canary promotes itself after ten healthy minutes
(`auto_promote_seconds: 600`). A firing alert for the app aborts it
instead; you will see that in step 7. The worker deploys rolling, one
instance at a time. [Canary and blue-green](/guide/canary) has the details,
including how to reach the new version on purpose with a header.

## 4. Roll back (1 min)

Open **Deploys**. Each deploy is listed with what changed; the newest
shows `APP_VERSION: 1 → 2`. Pick the version 1 deploy and click
*Roll back*: its spec and image are deployed again, and the colour comes
back. A rollback is a deploy like any other, so it shows up in the list
too.

## 5. Logs and traces (2 min)

**Logs** follows the instances' output live. The demo writes JSON lines,
so each field is searchable. With **Central logs** installed, the
**Logs** page in the sidebar searches every app's history. Try
`message answered` or `status:500`.

With **Tracing** installed, flotila sets the app's `OTEL_*` variables on
the next deploy. The demo then sends a span for each request and query.
It passes the trace on through the queue, so one trace covers the
request, the `INSERT`, the `LPUSH` and the worker's `process job`. Sign
the guestbook again, open **Traces** and pick the newest
`POST /messages`. A log line with a `trace_id` links to its trace too.
See [Tracing](/guide/tracing) and [Logs](/guide/logs).

## 6. Autoscale the worker (2 min)

The worker scales on the length of the Redis list `hello:jobs`: one
instance per 100 waiting jobs, between 1 and 5. This needs **App
autoscaling** installed.

Click *Queue 500 jobs* on the demo's page. Within a minute, the worker's
instance count on the app's **Overview** climbs toward 5. Each instance
takes about 3 jobs a second, so the queue drains quickly. When the
queue is empty, the count goes back to 1 after the cooldown. A worker that is
stopping finishes the job it holds (`shutdown.timeout: 30s`). See
[App autoscaling](/guide/app-autoscaling).

## 7. Break it on purpose (3 min)

Click *Fail half (5 min)*. For five minutes every instance answers half
of its requests with a 500, and **Who answers** shows striped red boxes.
Several things follow:

- After a few minutes the built-in **error_rate** alert fires (5xx over
  5% for 5 minutes). It shows on the **Notifications** page and goes to
  your channels. *Slow down* does the same for **latency_high**, with
  answers over 2 s.
- The service has an [SLO](/guide/slo) of 99.5% availability. Its card
  on the app's **Overview** shows the error budget burning, and a fast
  burn raises `slo_fast_burn`.
- **Traffic** shows the 5xx share and the slow paths (with Central
  logs).
- If a canary is running, the firing alert aborts it, and the old version
  keeps the traffic.

*Back to normal* ends it at once, and the alerts resolve. The alerts and
the SLO read the edge's request counts from the Prometheus that **App
autoscaling** installs, so this step needs it. See
[Notifications and alerts](/guide/notifications).

## 8. Cron jobs and one-off runs (1 min)

**Cron** lists `cleanup` (hourly, at :17). Click *Run now*, then open
its run in the history: the exit code and the last lines of its output.
It removes messages older than seven days, so on a new install it
removes none. A run that takes over `max_duration: 5m` raises
`cron_slow`.

**Runs** starts any command once in the app's image, with its
environment and links. Try `version`. The image is distroless and has no
shell, so the **Shell** tab cannot open one here. Your own apps usually
have a shell. See [Cron jobs](/guide/cron).

## 9. A backup and a restore (1 min)

Open the database `hello-db` → **Backups** → *Back up now*. This needs
the cluster's [backup repository](/guide/database-backups#the-backup-repository).
When the backup is done, *Restore* can bring it back:

- into `hello-db` itself;
- into a new database, to look before you switch;
- for one table, such as `messages`, under a new name next to the
  original.

Every restore takes a backup of the current data first. See
[Database backups](/guide/database-backups).

## Clean up

Delete the app at the bottom of its **Settings** tab, its databases at the
bottom of their **Settings** tab, then the project: **⋯** → *Delete project…* on the environment page. Only
an empty project can be deleted; its trash goes with it.

## What next

- Deploy your own app: [Getting started](/guide/getting-started), step 4.
- Before real traffic: [Running in production](/guide/production).
- Keep the whole project in a file: [flotila.yaml](/guide/as-code).
