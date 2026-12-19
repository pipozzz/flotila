# Events and webhooks

flotila keeps an **event log**: deploys, builds, rollouts, alerts and every
change made through the API, in the order they were recorded. Read it in
the UI (**Events**), poll it with a cursor (`GET /api/events`), or have it
pushed: a project's **webhooks** send its events as signed JSON POSTs, in
order, retried when the receiver is down. External systems can react
without polling the whole API.

## Event types

| Type | When |
|---|---|
| `audit` | an API write (any method but GET; not plans and dry runs), a sign-in (`LOGIN`) or a terminal session (`EXEC`), with the user, method, path and response code |
| `deploy_succeeded`, `deploy_failed` | a Nomad deployment of an app or database finished; `deploy_failed` also when a [deploy verification](/guide/verification) fails |
| `deploy_verified` | a deploy passed its [verification](/guide/verification) |
| `build_succeeded`, `build_failed` | a git build finished |
| `release_failed` | the release command of a new image failed |
| `rollout_succeeded`, `rollout_failed` | a [rollout](/guide/rollouts) finished |
| `update_available` | an image watch found a newer tag |
| `vulnerabilities_found` | an [image scan](/guide/scanning) found new critical vulnerabilities |
| `backup_failed`, `cron_failed`, `drill_succeeded`, `drill_failed` | scheduled jobs |
| `app_sleep`, `app_wake` | a service [went to sleep or woke up](/guide/sleeping) |
| `access_requested`, `access_decided`, `access_break_glass` | [just-in-time access](/guide/access) asked for, approved or rejected, or taken with break glass |
| `approval_requested`, `approval_decided` | a change in a [protected environment](/guide/approvals) waits, or was approved, rejected or expired |
| `db_failover` | a postgres database's replica was promoted by [automatic failover](/guide/databases#automatic-failover) |
| `db_rotated`, `db_rotation_failed` | a database's [password rotation](/guide/databases#password-rotation) finished or failed |
| `db_upgrade`, `db_upgrade_failed` | a [major version upgrade](/guide/databases#major-version-upgrades) started, was copied and checked, or failed |
| `node_down`, `service_down`, `crash_loop`, `memory_high`, `disk_high`, `error_rate`, `latency_high`, `check_down` | an [alert](/guide/notifications#alerts) fired, or cleared (`"resolved": true`) |

Everything except `audit` comes from the same loop that sends
[notifications](/guide/notifications) (about every 20 seconds), so an event
appears there up to 20 seconds after it happened; `audit` events appear at
once. An alert is in the log even when a silence or rule kept it from
being sent.

An event:

```json
{
  "seq": 4217,
  "time": "2026-12-14T09:12:03Z",
  "type": "deploy_failed",
  "project": "shop",
  "name": "shop--production--api",
  "detail": "version 12: Failed due to unhealthy allocations"
}
```

`audit` events add `user`, `method`, `path` and `status` (and `detail`:
how the user signed in, e.g. `via token`); alerts add `rule` and
`resolved`. `seq` numbers events in the order they were recorded and is
the cursor. Events of the cluster (a node down, a sign-in) have no
`project`.

The log keeps the last 10,000 events (about 50 per Nomad variable, the
oldest dropped as new ones come). It is best effort: an `audit` event of a
replica that dies before writing it is lost.

## Reading the log

The UI's **Events** page shows the newest first, filters by project and
type, follows new events and pages back. Through the API (any role;
users limited to projects see only those, and no cluster events):

```sh
# newest first; "latest" is where to follow from
curl -s "$FLOTILA/api/events?project=shop&limit=50" -H "Authorization: Bearer $TOKEN"
# older: before = the "next" of the previous page
curl -s "$FLOTILA/api/events?before=4170&limit=50" -H "Authorization: Bearer $TOKEN"
# follow: oldest first after a cursor; keep "next" for the next call
curl -s "$FLOTILA/api/events?after=4217&type=deploy_failed,build_failed" -H "Authorization: Bearer $TOKEN"
```

| Parameter | |
|---|---|
| `after` | events after this `seq`, oldest first; `next` is the cursor for the next call (it moves past filtered-out events too) |
| `before` | events before this `seq`, newest first; without `after` or `before`: the newest |
| `limit` | 1 to 500, default 100 |
| `type` | comma-separated types |
| `project` | one project |

A call reads at most 1,000 events; with a narrow filter it may answer
with no events but a `next` further on. Call again from `next`.

## Webhooks

Project settings → **Webhooks** (admin), or
`PUT /api/projects/<project>/webhooks/<name>`:

| Field | |
|---|---|
| `url` | an `http://` or `https://` URL; each event is a POST to it |
| `events` | types to send; empty = all, including types added later |
| `paused` | nothing is sent; events wait and go out on resume |
| `secret` | your own signing secret (16 to 200 characters); without it flotila makes one |
| `rotate_secret` | `true`: a new secret, the old one stops working at once |

```sh
curl -X PUT $FLOTILA/api/projects/shop/webhooks/ci -H "Authorization: Bearer $TOKEN" \
  -d '{"url":"https://ci.example.com/hooks/flotila","events":["deploy_succeeded","deploy_failed"]}'
```

The answer to the create (and to `rotate_secret`) is the only time the
secret is shown. A new webhook starts with the events from then on.
Deleting a project deletes its webhooks.

### Delivery

Each event is one POST with the event as the JSON body and these headers:

| Header | |
|---|---|
| `X-Flotila-Event` | the type |
| `X-Flotila-Delivery` | the event's `seq`: the same for every attempt, so receivers can drop duplicates |
| `X-Flotila-Webhook` | `<project>--<name>` |
| `X-Flotila-Signature` | `t=<unix time>,v1=<hex HMAC-SHA256 of "<t>.<body>" with the secret>` |

One control-plane replica delivers (a lease, like the other loops),
about every 5 seconds. Events go out in order: an answer other than 2xx
(redirects are not followed), or no answer in 10 seconds, is tried again
after 10 s, 30 s, 1 min, 5 min, 15 min, 30 min and 1 h, and later events
wait. After 8 failed attempts the event is given up and the webhook moves
on. Delivery is at least once: a replica that dies after a POST but before
recording it sends that event again.

The webhook's page shows its state (delivering, failing with the next
try, paused) and its last 30 deliveries with the answer. **Send test**
(or `POST …/webhooks/<name>/test`) sends a `test` event at once and shows
the result.

### Verifying the signature

Check the signature before trusting the body, and reject old timestamps
so a captured request cannot be replayed:

```python
import hashlib, hmac, time

def verify(secret: str, header: str, body: bytes, tolerance=300) -> bool:
    parts = dict(p.split("=", 1) for p in header.split(","))
    t = parts["t"]
    if abs(time.time() - int(t)) > tolerance:
        return False
    mac = hmac.new(secret.encode(), f"{t}.".encode() + body, hashlib.sha256)
    return hmac.compare_digest(mac.hexdigest(), parts["v1"])
```

```js
import crypto from 'node:crypto'

function verify(secret, header, rawBody, tolerance = 300) {
  const parts = Object.fromEntries(header.split(',').map((p) => p.split('=')))
  if (Math.abs(Date.now() / 1000 - Number(parts.t)) > tolerance) return false
  const mac = crypto.createHmac('sha256', secret).update(`${parts.t}.`).update(rawBody).digest('hex')
  return crypto.timingSafeEqual(Buffer.from(mac), Buffer.from(parts.v1))
}
```

Use the raw body as received: re-encoding the JSON changes the bytes.

## Webhooks or notifications?

[Notification channels](/guide/notifications) are for people: a chat
message for chosen events, across projects, sent once. Webhooks are for
programs: every event of one project (including API changes), signed, in
order and retried.
