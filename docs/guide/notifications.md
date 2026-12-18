# Notifications

Admins add channels under Notifications (or `PUT /api/notifications/{name}`):
Slack or Discord webhook, Telegram bot (`token` + `chat`), or a generic
webhook that receives the event as JSON. Each channel picks events
(`deploy_failed`, `build_failed`, `backup_failed`, `cron_failed`, `release_failed`,
`drill_failed`, `vulnerabilities_found` ([image scanning](/guide/scanning)) and `db_failover` ([automatic failover](/guide/databases#automatic-failover)) by default; also `deploy_succeeded`, `build_succeeded`,
`drill_succeeded` ([restore drills](/guide/databases#restore-drills)),
`rollout_failed`, `rollout_succeeded`, `update_available`, `app_sleep`,
`app_wake` ([sleeping apps](/guide/sleeping))) and [alerts](#alerts) (`node_down`, `service_down`,
`crash_loop`, `memory_high`, `disk_high`, `error_rate`, `latency_high`,
`check_down`), and
optionally projects. The URL or
token is write-only. Every replica checks about every 20 s; a check-and-set
write on `flotila/notify-state` decides which replica sends, so each event is
sent once per channel (and is not retried after three failed attempts).

## Alerts

Besides events (something finished), a channel can get alerts: conditions
that are sent once they have lasted a while, and once more (✅ resolved,
with how long it lasted) when they clear. Notifications → Alerts lists what
is firing, the rules, and the history of the last 100 fired and resolved
alerts.

| Alert | Measures | Default rule |
|---|---|---|
| `node_down` | a node stops responding (not a drained node: those are planned removals) | for 1 minute |
| `service_down` | a service of an app or database runs fewer instances than it should | for 3 minutes |
| `crash_loop` | crashes of a service in the last 15 minutes (restarts and failed instances together) | 3 or more, at once |
| `memory_high` | memory use of a service's instance, of its reserved `memory_mb` (above 100% it is killed) | 90% for 5 minutes |
| `disk_high` | how full a disk of a node is | 90% for 5 minutes |
| `error_rate` | share of requests to a service's domains answered with 5xx at the edge, over 5 minutes (only with at least a request a minute) | 5% for 5 minutes |
| `latency_high` | 95th percentile response time of a service at the edge, over 5 minutes | 2000 ms for 5 minutes |
| `check_down` | consecutive failed runs of an [uptime check](/guide/uptime) (scope: its project, the check's name as app) | 2 or more, at once |

### Rules

Each alert has a built-in rule with the defaults above. Edit it to change
its threshold or time, turn it off, or **reset** it to the defaults. Add
rules of your own for the same alert with another threshold or time, for a
**scope** (a project, an environment of it, one app or database by name;
node alerts have no scope), and optionally **channels**: a rule with
channels sends only to those, whatever alerts they subscribe to (a channel
for one team, say); a rule without channels sends to the channels
subscribed to the alert (and the project, for channels with a project
filter). Built-in and own rules are checked side by side: narrow a
built-in rule's scope or turn it off when your own rule should replace it.

```sh
curl -X PUT $FLOTILA/api/alerts/rules/shop-memory -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"memory_high","threshold":75,"for_seconds":600,"project":"shop","channels":["shop-team"]}'
```

### Muting

**Mute** an alert that is firing (just that one) or a whole rule for an
hour, a day, a week. Muted alerts are still tracked and recorded in the
history (marked muted), they are just not sent, and neither is their
resolution. End a silence early with Unmute.

New channels get all alerts with the failure events; existing channels keep
their events until you add the alerts (Notifications → edit). A webhook
receives `"resolved": true` on the message that closes an alert and the
`"rule"` that fired it. Project filters apply to service alerts; node
alerts have no project, so only channels without a project filter get
them.

Every event a channel could get is also in the [event log](/guide/events),
which programs can read with a cursor or receive through a project's
signed [webhooks](/guide/events#webhooks) (in order, retried).

`memory_high`, `disk_high`, `error_rate` and `latency_high` come from the
Prometheus that runs for app autoscaling (job `flotila-autoscaler`, service
`flotila-prometheus`, see [metrics history](/guide/ui#metrics-history)); the
node ones need Nomad's `telemetry { prometheus_metrics = true,
publish_node_metrics = true }` (bootstrap.sh sets both; existing clusters:
re-run it on each node). Without that Prometheus (`APP_AUTOSCALING=false`)
they are not checked, and the other alerts still are. When a source cannot
be read for a while, its alerts stay as they were: an outage of Prometheus
does not send "resolved". Database disk use is not measured yet.
