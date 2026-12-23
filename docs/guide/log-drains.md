# Log drains

A log drain ships a project's app logs to a service outside the cluster:
Grafana Loki (Grafana Cloud or your own), Datadog, Better Stack, a syslog
server (Papertrail, rsyslog, …) or any HTTP endpoint. Drains are set per
project on its page (**Log drains**), by admins; deployers can send a test
line. A drain can be narrowed to some environments, some apps and a
minimum level, and paused without losing its settings.

Only app logs (namespace `default`) of the drain's project are sent, never
the platform's own jobs or another project's apps. Central logs keep
working as before: a drain is an extra copy.

## How it works

The [log collector](/guide/logs) (Vector on every node) already reads each
container's output and gives every line its project, environment, app,
service, level and trace ID. For each drain the control plane adds a
filter and a sink to the collector's config:

- The drains of all projects are rendered into one Vector config and kept
  in the collector job's own Nomad variable
  (`nomad/jobs/flotila-log-collector` in `flotila-system`), which only the
  collector's tasks can read. Tokens and passwords are stored there and in
  `flotila/log-drains/<project>/<name>`; the API never returns them.
- A change rewrites the variable and Nomad restarts the collectors with the
  new config (a few seconds without collection; Vector remembers where it
  was in each container's output, so nothing is lost or sent twice).
- Each drain has its own buffer of 10,000 lines in memory. When the
  destination is slow or down, the newest lines beyond that are dropped
  for that drain only: central logs and other drains are never held up.
  Failed requests are retried 5 times.

The collector job file has to be the one from this release: installs from
older releases show "the log collector runs an older job file"; reinstall
it on the **Components** page.

## Destinations

| Kind | URL | Credentials | What is sent |
|---|---|---|---|
| `loki` | the base URL (`https://logs-prod-012.grafana.net`); `/loki/api/v1/push` is added | user + password (Grafana Cloud: the stack's user ID and an access policy token) or a bearer token; optional `tenant` (X-Scope-OrgID) | the line as JSON, labels `project`, `environment`, `app`, `service`, `level`, `source=flotila` |
| `datadog` | optional: an intake URL instead of the site's | `token`: the API key; `site`: `datadoghq.com` (default), `datadoghq.eu`, `us3.datadoghq.com`, … | `ddsource: flotila`, `service` = app, `hostname` = node, `status` = level, `ddtags` with project, env and service |
| `betterstack` | the source's ingesting host (default `https://in.logs.betterstack.com`) | `token`: the source token | the line as JSON with `dt` |
| `syslog` | `tcp://host:port`, `udp://host:port` or `tls://host:port` | none | RFC 5424, facility local0, severity from the level, app name = job ID, proc ID = service; one line each, newline-framed over TCP |
| `http` | the endpoint | none, user + password (basic) or a bearer token | NDJSON batches: one JSON object a line with `timestamp`, `message`, `level`, `project`, `environment`, `app`, `group`, `task`, `alloc`, `node`, `stream`, `trace_id` |

A destination on a private network needs an admin to allow `log_drains`
under [outbound requests](/guide/hardening#outbound-requests); loopback and
cloud metadata addresses are refused when the drain is saved.

`min_level`: `info` drops debug lines, `warn` keeps warnings and errors,
`error` only errors; empty sends everything (lines without a recognized
level count as info).

## Status and testing

Every 30 seconds each collector reports each drain's counters (events
sent, failed requests, dropped events) and Vector's errors for it to
central logs (job `flotila-log-collector`, streams `drain-metrics` and
`drain-errors`). The project page shows the last 15 minutes: sent,
errors, dropped, how many nodes report the drain, and the last error.
Without central logs (`flotila-logs`) drains still work, but there is no
status.

**Send test** posts one line from the control plane with the drain's URL,
credentials and format. It checks the address and credentials; the nodes
reach the destination from their own network.

## API

```
GET    /api/projects/{project}/log-drains            {"drains":[…], "collector": "ok"|"outdated"|"missing", "status_error"?}
GET    /api/projects/{project}/log-drains/{name}     {"drain", "status_error"?}
PUT    /api/projects/{project}/log-drains/{name}     (admin) {"kind","url","user","password","token","site","tenant",
                                                      "environments","apps","min_level","disabled"}
DELETE /api/projects/{project}/log-drains/{name}     (admin)
POST   /api/projects/{project}/log-drains/{name}/test   (deployer) → {"ok","error"?}
```

```sh
curl -X PUT https://flotila.example.com/api/projects/shop/log-drains/grafana \
  -H "Authorization: Bearer $FLOTILA_TOKEN" \
  -d '{"kind":"loki","url":"https://logs-prod-012.grafana.net","user":"884213","password":"glc_…","environments":["production"]}'
```

Omitted `token` and `password` keep the stored ones; `""` removes one.
Drains are also a Terraform resource, `flotila_log_drain`. Deleting a
project deletes its drains.
