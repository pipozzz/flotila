# Notifications

Admins add channels under Notifications (or `PUT /api/notifications/{name}`):
Slack or Discord webhook, Telegram bot (`token` + `chat`), or a generic
webhook that receives the event as JSON. Each channel picks events
(`deploy_failed`, `build_failed`, `backup_failed`, `cron_failed` by default; also
`deploy_succeeded`, `build_succeeded`, `rollout_failed`, `rollout_succeeded`,
`update_available`) and [alerts](#alerts) (`node_down`, `service_down`,
`crash_loop`, `memory_high`, `disk_high`), and optionally projects. The URL or
token is write-only. Every replica checks about every 20 s; a check-and-set
write on `flotila/notify-state` decides which replica sends, so each event is
sent once per channel (and is not retried after three failed attempts).

## Alerts

Besides events (something finished), a channel can get alerts: conditions
that are sent once they have lasted a while, and once more (✅ resolved,
with how long it lasted) when they clear.

| Alert | When |
|---|---|
| `node_down` | a node stops responding for 1 minute (not a drained node: those are planned removals) |
| `service_down` | a service of an app or database runs fewer instances than it should, for 3 minutes |
| `crash_loop` | a service crashed 3 times or more in 15 minutes (restarts and failed instances together) |
| `memory_high` | a service uses 90% or more of its reserved memory (`memory_mb`) for 5 minutes: above 100% it is killed |
| `disk_high` | a disk of a node is 90% or more full for 5 minutes |

New channels get all alerts with the failure events; existing channels keep
their events until you add the alerts (Notifications → edit). A webhook
receives `"resolved": true` on the message that closes an alert. Project
filters apply to service alerts; node alerts have no project, so only
channels without a project filter get them.

`memory_high` and `disk_high` need Nomad's `telemetry { prometheus_metrics
= true, publish_node_metrics = true }` (bootstrap.sh sets both; existing
clusters: re-run it on each node) and come from the Prometheus that runs for app
autoscaling (job `flotila-autoscaler`, service `flotila-prometheus`); without
it (`APP_AUTOSCALING=false`) they are not checked, and the other alerts
still are. When a source cannot be read for a while, its alerts stay as
they were: an outage of Prometheus does not send "resolved".
