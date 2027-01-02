# Events and webhooks

flotila keeps an **event log**: deploys, builds, rollouts, alerts and every
change made through the API, in the order they were recorded. Read it in
the UI (**Events**), poll it with a cursor (`GET /api/events`), or have it
pushed: a project's **webhooks** send its events as signed JSON POSTs, in
order, retried when the receiver is down, and **audit log streaming** sends
the whole log (or chosen types) to a SIEM over syslog, to an S3 bucket or to
an HTTP endpoint. External systems can react without polling the whole API.

## Event types

| Type | When |
|---|---|
| `audit` | an API write (any method but GET; not plans and dry runs), a sign-in (`LOGIN`) or a terminal session (`EXEC`), with the user, method, path and response code |
| `deploy_succeeded`, `deploy_failed` | a Nomad deployment of an app or database finished; `deploy_failed` also when a [deploy verification](/guide/verification) fails; a git build's first healthy deploy has `lead_s`, the seconds from its commit ([DORA](/guide/dora)) |
| `deploy_verified` | a deploy passed its [verification](/guide/verification) |
| `deploy_rolled_back` | an alert about the app fired in its verification's [alert window](/guide/verification#roll-back-when-alerts-fire) and the app was rolled back; the detail names the alert |
| `build_succeeded`, `build_failed` | a git build finished |
| `release_failed` | the release command of a new image failed |
| `rollout_succeeded`, `rollout_failed` | a [rollout](/guide/rollouts) finished |
| `update_available` | an image watch found a newer tag |
| `secrets_found` | a git build's [secret scan](/guide/builds#secret-scanning) found credentials (files, lines and rules; never a value) and whether the build was blocked |
| `base_image_updated` | a newer digest of a git app's base image (a `FROM` of its Dockerfile) was found ([base image updates](/guide/builds#base-image-updates)); with `rebuild` the build it started |
| `vulnerabilities_found` | an [image scan](/guide/scanning) found new critical vulnerabilities |
| `backup_failed`, `cron_failed`, `cron_chain_skipped`, `drill_succeeded`, `drill_failed` | scheduled jobs (`cron_chain_skipped`: an upstream run did not start its [chained entry](/guide/cron#chains-run-an-entry-after-another)) |
| `auth_new_device`, `auth_failures` | a [sign-in from a new device](/guide/sign-in), five failed sign-ins to one account within 15 minutes |
| `suspicious_activity` | a [suspicious activity detector](#suspicious-activity) raised a finding (`name`: the credential or user, `detail`: the detector and what it saw); admins see it in their inbox |
| `token_new_address` | an API token was used from another network (/24, /48) than the one it was created from, in its first 7 days (`name`: the token's ID, `user`: its owner, `duration_s`: its age, `detail`: the networks); once per network |
| `root_token_used` | the root token was used while [restricted to break-glass use](/guide/hardening#break-glass-only) (`detail`: the address, the first request and the reason; at most one a minute per address and reason on a replica) |
| `announcement_created` | an admin (or a node maintenance window or upgrade) published an [announcement](/guide/ui#announcements) (`detail`: the level and title) |
| `lockdown_enabled`, `lockdown_lifted` | an admin turned the [lockdown](/guide/hardening#lockdown) on or lifted it (`detail`: the scope, the reason, how long it lasted); sent to every notification channel |
| `share_created`, `share_revoked` | a deployer made a [share link](/guide/ui#share-links) or someone revoked one: `name` the link's ID, the detail its kind, title, who may open it and its expiry |
| `app_resized` | flotila changed the size of a service with [automatic sizes](/guide/rightsizing#automatic-sizes); the detail has the old and new size and why |
| `secret_rotated` | env keys of an app or env group got [new generated values](/guide/env#rotate-a-secret): `name` the app or group, the detail the keys (never values); `"auto": true` when the [rotation schedule](/guide/env#scheduled-rotation) did it |
| `comment_added` | a [comment](/guide/ui#comments) on a deploy, build, approval or incident: `name` `<kind>/<id>`, `user` its author, the detail the start of the text |
| `comment_mention` | a comment mentioned a user who sees the project: `user` the mentioned user (their [inbox](/guide/notifications#in-app-inbox)) |
| `registry_credentials_rotated` | a project admin rotated the project's [build registry logins](/guide/builds#logins-per-project) |
| `apps_domain_changed` | an admin set, changed or turned off the [apps domain](/guide/domains#the-apps-domain) (`detail`: the new domain) |
| `scheduler_changed` | an admin switched [where new instances go](/guide/cluster#fill-or-spread) (`detail`: `binpack` or `spread`) |
| `cluster_rebalanced` | a [rebalance](/guide/cluster#rebalance) ended (`detail`: how many moved) |
| `database_pool_changed` | an admin changed the [pool of new databases](/guide/placement#a-pool-for-databases) (`detail`: the pool) |
| `build_settings_changed` | an admin changed the [pool of builds](/guide/placement#a-pool-for-builds) or [how many run at once](/guide/builds#builds-at-once) (`detail`: both) |
| `hardening_changed` | an admin changed the root token's mode or the [admin allowlist](/guide/hardening#admin-ui-access) (`detail`: the new settings) |
| `network_isolation_changed` | an admin changed the [network isolation](/guide/network-isolation) mode or its trusted jobs (`detail`: what changed) |
| `user_invited`, `invite_accepted` | an admin made an [invite](/guide/sign-in#invites) (`user`: the admin), or someone accepted one (`name` and `user`: the new account) |
| `slack_linked` | a Slack user was [linked](/guide/notifications#slack-buttons) to a flotila user (by a code or a matching SSO email): `name` and `user` the flotila user, the detail the Slack user, workspace and channel |
| `slack_unlinked` | a Slack link was removed (from the Account page or with `/flotila unlink`) |
| `cli_login` | someone approved a [browser login of the CLI](/guide/cli#browser-login): `name` and `user` the account the API token is for, the detail names the computer, address and expiry |
| `secret_in_logs` | an app printed the value of a secret env key and flotila [masked it](/guide/logs#masked-secrets): once per app, key and day; `name` the app, the detail names the key (never the value) and where it was seen |
| `token_expiring`, `token_expired` | an API token [expires](/guide/sign-in#token-expiry) in 7 days or a day, or expired (`user`: its owner) |
| `account_dormant`, `token_dormant` | the [dormancy policy](/guide/sign-in#dormant-accounts-and-unused-tokens) warned that an account will be disabled or an API token revoked, or did it (`user` and `name`: the account or the token's owner) |
| `deploy_scheduled`, `scheduled_deploy_done`, `scheduled_deploy_failed` | a [scheduled deploy](/guide/scheduled-deploys) was created, applied (or held for an approval) or failed (`name`: the app) |
| `pipeline_promoted`, `pipeline_held` | a [release pipeline](/guide/promote#release-pipelines) promoted an app's image to the next stage, or holds it there after its soak (`name`: the app in the next stage, `detail`: the image and why) |
| `secret_rotation_failed` | the [scheduled rotation](/guide/env#scheduled-rotation) of an app's env key failed (`name`: the app, `detail`: the key and the reason); once per run of failures, tried again hourly |
| `node_maintenance` | a [node maintenance window](/guide/cluster#scheduled-maintenance) started, ended or could not start (`name`: the node) |
| `health_check_failed` | a [platform health check](/guide/cluster#health-checks) turned to fail |
| `flotila_update_available` | the [update check](/guide/upgrading#what-s-new-and-the-update-check) found a newer flotila release, once per version (`name`: the version, `detail`: its Breaking / action needed) |
| `audit_stream_failed` | an [audit stream sink](#audit-log-streaming) failed three times in a row (once per failure period), or events left the log before a sink got them (`name`: the sink) |
| `backup_key_rotation_started`, `backup_key_rotated`, `backup_key_rotation_failed` | an admin started a [key rotation](/guide/database-backups#rotating-a-repository-s-key) of a backup repository (`name`: `primary` or `copy`), it finished (the old and new key IDs in `detail`) or failed while adding the new key (the error) |
| `backup_repository_changed` | an admin set, changed or removed the [backup repository](/guide/database-backups#the-backup-repository) (`detail`: the address, a password in it masked) |
| `job_drift_restored`, `job_drift_accepted` | an admin restored flotila's version of a job [changed outside flotila](/guide/hardening#jobs-changed-outside-flotila), or kept the change (`name` is the job) |
| `registry_moved` | build images got a new host: the build registry was [freed from its machine](/guide/builds#surviving-a-machine-failure) or bound to it again |
| `jobs_rerendered` | after an upgrade (or Re-render now), backup, drill or WAL jobs were [re-registered](/guide/upgrading#platform-jobs) or could not be: `name` is the version, the jobs in `detail` |
| `app_sleep`, `app_wake` | a service [went to sleep or woke up](/guide/sleeping) |
| `app_paused`, `app_resumed` | an app was [paused or resumed](/guide/pausing) |
| `project_archived`, `project_unarchived` | a project was [archived or unarchived](/guide/pausing#archiving-a-project) |
| `env_paused`, `env_resumed` | an [environment schedule](/guide/pausing#environment-schedules) entry, or an override by hand, paused or resumed an environment (`name`: project/environment) |
| `node_meta_changed` | an admin changed a node's [meta](/guide/cluster#node-meta) (`name`: the node, `detail`: the keys set and removed) |
| `dns_records_changed` | flotila created or deleted A records of an app domain ([managed DNS records](/guide/domains#managed-dns-records); `name`: the domain, `detail`: the addresses) |
| `trashed`, `trash_restored`, `trash_purged` | an app or database went to its project's [trash](/guide/trash), was restored from it, or was purged (by hand or when it expired; `user` `trash`) |
| `access_requested`, `access_decided`, `access_break_glass` | [just-in-time access](/guide/access) asked for, approved or rejected, or taken with break glass |
| `terminal_session` | a terminal session ended: who, which app or database, `duration_s`, and `recording` (the ID when it was [recorded](/guide/terminal-recording)) |
| `approval_requested`, `approval_partial`, `approval_decided` | a change in a [protected environment](/guide/approvals) waits, got one of several required approvals, or was approved, rejected or expired |
| `admin_approval_requested`, `admin_approval_decided`, `admin_approval_bypassed` | a dangerous admin action waits for a second admin under the [two-person rule](/guide/hardening#two-person-rule), was approved, rejected, withdrawn or expired (`user`: who asked), or the root token did one without a second admin |
| `build_skipped` | a push changed no file under a git app's [watch paths](/guide/builds#watch-paths): the commit and the reason in `detail` |
| `file_copy` | files were copied to or from an instance ([`flotila cp`](/guide/cli#copying-files)): who, which app or database, the direction, path and bytes in `detail` (never the content), `recording` when recorded |
| `db_failover` | a postgres database's replica was promoted by [automatic failover](/guide/database-replicas#automatic-failover) |
| `db_rotated`, `db_rotation_failed` | a database's [password rotation](/guide/database-users#password-rotation) finished or failed |
| `db_refreshed` | a database was [refreshed](/guide/database-backups#refresh-from-another-database) from another one |
| `db_refresh_failed` | a database's refresh from another one failed |
| `db_imported` | a database was [imported](/guide/database-backups#importing-an-external-database) from an external one |
| `db_import_failed` | a database's import from an external one failed or was cancelled |
| `access_review_due` | a project's [access review](/guide/access#access-review) was not marked as reviewed within its interval; again each interval it stays overdue |
| `app_idle` | an app had no requests, deploys or CPU use over the project's window ([idle apps](/guide/costs#idle-apps)); again once per window it stays idle |
| `db_update_available` | a newer tag of a database's series was found ([minor version updates](/guide/database-replicas#minor-version-updates)) |
| `volume_moved`, `volume_move_failed` | the [move of a service's volumes](/guide/shared-storage#move-existing-volumes) to or from shared storage ended or failed |
| `db_moved`, `db_move_failed` | a database's [move to another node or pool](/guide/placement#move-a-database) ended, failed or stopped halfway |
| `db_updated`, `db_update_failed` | a database's minor version update finished or failed |
| `db_maintenance_failed` | a postgres database's scheduled [VACUUM (ANALYZE)](/guide/database-insights#maintenance) failed |
| `db_upgrade`, `db_upgrade_failed` | a [major version upgrade](/guide/database-replicas#major-version-upgrades) started, was copied and checked, or failed |
| `node_down`, `service_down`, `crash_loop`, `memory_high`, `disk_high`, `error_rate`, `latency_high`, `check_down`, `cert_expiring`, `slo_fast_burn`, `slo_slow_burn`, `cost_anomaly`, `secret_stale`, `volume_high`, `quota_exceeded`, `db_wraparound`, `db_connections`, `db_long_transaction`, `db_replication_lag`, `cron_missed`, `cron_slow`, `backup_check_failed`, `backup_anomaly`, `dns_record_failed`, `job_drift`, `domain_expiring`, `domain_status`, `capacity_low`, `storage_down`, `storage_degraded` | an [alert](/guide/notifications#alerts) fired, or cleared (`"resolved": true`) |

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
how the user signed in, e.g. `via token`); alerts add `rule`,
`resolved`, `alert` (the condition's key, `kind/target[#rule]`: the
service, volume or member of the name, so a cleared alert's event matches
the one that fired) and `silenced` (recorded while a silence muted it).
`type=alerts` stands for every alert kind. `seq` numbers events in the order they were recorded and is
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
| `name` | events about one app, database or other record (its ID) |
| `field` | audit events whose change set has a path containing this, e.g. `memory_mb` or `env.API_KEY` |

A call reads at most 1,000 events; with a narrow filter it may answer
with no events but a `next` further on. Call again from `next`.

## What changed in each write

An `audit` event of a write to an app, a database, a project, an env
group, an alert rule, a user, a team, the guardrail policies or a
settings record (session, password, two-factor, token, dormancy and
rate limit policies, hardening, the two-person rule, on-call, terminal
recording, domain, scanning, pricing, suspicious activity and backup
repository settings) carries `changes`: what the write changed, the record
read just before and right after the handler ran and flattened like the
[deploy diff](/guide/concepts#deploy-history): a path per setting, list items by name.

```json
{"seq": 4311, "type": "audit", "user": "ana", "method": "PATCH",
 "path": "/api/apps/shop--prod--web", "status": 200,
 "changes": [
   {"path": "services[web].memory_mb", "kind": "changed", "from": "256", "to": "512"},
   {"path": "env.STRIPE_KEY", "kind": "changed", "to": "(changed)"},
   {"path": "env.FEATURE_CHECKOUT", "kind": "added", "to": "(set)"}
 ]}
```

- `kind` is `added`, `removed` or `changed`. A created record lists what it
  was created with; a deleted one is one change `(record)` `removed`.
- Secret values are never kept, not even as a hash: env values (an app's, a
  service's, a group's), passwords, tokens, keys, password hashes, TOTP
  secrets, recovery codes and config file contents show only `(set)` or
  `(changed)`, and nothing when removed.
- A change set is small so the log stays within its variables: values are
  cut at 60 characters, then entries keep only their path, and
  `changes_more` counts the ones left out.
- A write held for an approval (202) changed nothing yet; the approval's
  replay is audited with its own change set. Writes made by flotila itself
  (loops, an apply's in-process saves, deploy hooks, scheduled deploys)
  have none: the request that started them is audited.
- Change sets of writes outside any project (users, teams, settings) are
  shown to cluster admins only, like those records themselves; other users
  see the event without them.
- Change sets came with data schema v4: while a rolling upgrade runs, the
  replicas of the older release are read-only (see
  [Upgrading](/guide/upgrading)), so none of them rewrites a segment
  without the change sets and breaks the hash chain.

The change sets are in the export and in what [audit log
streaming](#audit-log-streaming) sends, and they are part of each event's
hash. On the **Events** page an audited write with changes opens a list of
them, and the **Changed setting** filter (`field`) finds the writes that
touched a setting. The app's [Activity](/guide/ui#activity) tab names the
changed paths, a database's overview shows its **Recent changes**, and
`flotila events -diff` prints them:

```sh
flotila events -p shop -type audit -field memory_mb -diff
# #4311    2026-12-26 09:14:02  ana PATCH /api/apps/shop--prod--web 200
#           ~ services[web].memory_mb: 256 -> 512
```

## Integrity: the hash chain

Every event carries `prev`, the hash of the event before it, and `hash`,
the SHA-256 of its own JSON (without `hash`, with `prev`). Changing an
event, removing one or putting one in another place breaks the chain from
that event on, and the check says where:

```sh
curl -s "$FLOTILA/api/events/verify" -H "Authorization: Bearer $TOKEN"
{"ok": true, "from": 3201, "to": 4217, "checked": 1017, "unchained": 0,
 "head": "c41f0b7a…", "breaks": []}

# a range: ?from=4100&to=4217
```

A break looks like `{"seq": 4150, "reason": "the event does not match its
hash (changed)"}`. Events recorded before an upgrade to the chain have no
hash. They are counted as `unchained` and not checked. The check covers
the events flotila still keeps (the newest 10,000).

The chain proves that the copy flotila keeps was not changed, as long as
something outside it holds a later hash. Someone who can write Nomad
Variables could rewrite the whole chain after the point they change. So
send the log out:

```sh
# JSON lines, oldest first, with prev and hash (admin)
curl -s "$FLOTILA/api/events/export?from=4100" -H "Authorization: Bearer $TOKEN" > events.jsonl
```

A SIEM that keeps the export, or the `head` of a regular verify, can
check later that flotila's log still leads up to it.
[Webhooks](#webhooks) deliver the same fields. On the Events page, admins
see whether the chain holds, with **Verify** and **Export JSON lines**.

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

A URL on a private network (`10.0.0.0/8` and friends) needs an admin to
allow `webhooks` under [outbound requests](/guide/hardening#outbound-requests);
loopback and cloud metadata addresses are always refused.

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

## Audit log streaming

An admin can stream the event log, cluster-wide, to sinks outside the
cluster: a SIEM over **syslog**, an **S3** bucket (any S3-compatible
service) as JSON lines per hour, or an **HTTP** endpoint. Each sink takes
every event or only chosen types (`audit` alone is the audit trail of
API writes and sign-ins). On the Events page, admins see the sinks with
how far behind they are, their errors and **Send test**, or use
`PUT /api/audit-stream/sinks/<name>`:

| Field | |
|---|---|
| `kind` | `syslog`, `s3` or `http` |
| `types` | event types to send; empty = all, including types added later |
| `paused` | nothing is sent; events wait in the log (it keeps the newest 10,000) |
| `start` | on create: `now` (default, the events from then on) or `oldest` (every event still kept) |
| **syslog** | |
| `address` | `host:port` of the server |
| `transport` | `tls` (default; the server's certificate is verified) or `tcp` (unencrypted: only inside a network you trust) |
| `facility` | `local0` (default) to `local7`, `auth`, `authpriv`, `daemon`, `user` |
| `ca_cert` | PEM: trust only this CA instead of the system's |
| `client_cert`, `client_key` | PEM, when the server wants a client certificate; the key is write-only |
| **s3** | |
| `endpoint` | `https://host[:port]` (path-style requests); plain `http://` only to a private address or an internal name |
| `bucket`, `region`, `prefix` | region empty = `us-east-1` |
| `access_key`, `secret_key` | write-only; the key needs `s3:PutObject` under the prefix |
| `interval_s` | 60 to 3600 (default 300): how long events collect before an object is written (a full batch of 1,000 goes at once) |
| **http** | |
| `url` | `https://…`; plain `http://` only to a private address or an internal name |
| `batch_size` | events per request, 1 to 500 (default 100) |
| `headers` | up to 10 headers, e.g. `{"Authorization": "Bearer …"}`; values are write-only |

```sh
curl -X PUT $FLOTILA/api/audit-stream/sinks/siem -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"syslog","address":"siem.example.com:6514","types":["audit"],"facility":"authpriv"}'
```

Credentials (the TLS client key, the S3 keys, the HTTP header values) are
never shown again. The API says which are set (`has_client_key`,
`has_access_key`, `has_secret_key`, `header_names`); a PUT that leaves
one out keeps it while the kind stays the same, `""` removes it. In
`headers`, an empty value keeps the stored value of that header, and a
header left out is removed. Stored headers only go where they were set
for: a PUT that changes the URL's scheme, host or port must send their
values again (422 otherwise).

### What a sink receives

Every event as the log keeps it, the same JSON as
[the export](#integrity-the-hash-chain), with `seq`, `prev` and `hash`:
the receiver can check the chain and see a gap.

- **syslog**: one RFC 5424 message per event, framed by octet counting
  (RFC 6587, as RFC 5425 for TLS):
  `<PRI>1 <time> flotila flotila - <type> - <event JSON>`. The severity is warning (4) for failures,
  refused requests (`status` 400 and above) and firing alerts, notice
  (5) otherwise. One connection per batch of up to 200 events.
- **s3**: one object per batch,
  `<prefix>YYYY/MM/DD/HH/<first seq>.jsonl` (`application/x-ndjson`): the
  hour and the `seq` (20 digits) of its first event; a batch never spans
  two hours.
- **http**: a POST per batch with the events as JSON lines
  (`application/x-ndjson`) and `X-Flotila-Sink`, `X-Flotila-First-Seq`,
  `X-Flotila-Last-Seq`. Any 2xx answer is success; redirects are not
  followed, nothing waits longer than 20 seconds and only the first 4 KiB
  of an answer are read.

Connections to loopback, link-local and multicast addresses and to the
cloud metadata services (169.254.169.254, `fd00:ec2::254`,
100.100.100.200, 168.63.129.16) are refused, also when a name resolves
to one.

### Delivery

One control-plane replica streams (a lease), about every 10 seconds. A
sink's cursor (`flotila/audit-stream/state/<sink>`) moves only after the
sink accepted a batch, so delivery is **at least once**: when a replica
dies between a send and writing the cursor, or a TCP connection breaks
after the data went out, the next round sends the batch again. Receivers
should drop duplicates by `seq`. S3 objects are named by their first
event, so a repeated batch overwrites its object instead of adding one.

A failure is tried again after 10 s, 30 s, 1 min, 2 min, then every 5
minutes, for as long as the sink exists: later events wait, and none is
given up. The third failure in a row raises `audit_stream_failed` (once
per failure period; it goes to the notification channels like
`health_check_failed`). Streaming only reads the log, so a sink that is
down never slows or blocks the events being recorded; it falls behind.
The log keeps the newest 10,000 events: when a sink falls further behind
than that (or stays paused that long), the events it missed are counted
as `lost`, `audit_stream_failed` says how many, and
`GET /api/events/export?from=` no longer has them either. Size the batch
and the interval so that a sink catches up well within that.

`GET /api/audit-stream` lists the sinks with their `state`: `cursor`,
`sent`, `last_sent`, `lag_events` (events in the log after the cursor),
`lag_seconds` (the age of the oldest event waiting), `failing`,
`failing_since`, `attempts`, `next`, `last_error`, `lost`.

## Suspicious activity

Built-in detectors read the event log as it grows (one replica, every 20
seconds, one pass over the new events) and raise a **finding** when they
see something worth a look. Each finding is a `suspicious_activity` event:
admins get it in their [inbox](/guide/notifications#in-app-inbox), notification channels get
it by default, and the **Security** page lists the findings with the events
behind them, where an admin acknowledges each one.

| Detector | Finds | Default |
| --- | --- | --- |
| `mass_delete` | one credential deleting apps, databases, projects, environments, users or teams (trash purges too); GitOps prunes are left out | 5 within 10 min |
| `secret_reads` | one credential reading secrets: database credentials (each reveal is an audit event with method `READ`), dumps and their download links, temporary database credentials, file copies out of containers, apps saved as templates | 10 within 10 min |
| `token_new_address` | an API token used from another network than the one it was created from (a CLI login's token: the CLI's network) | within 24 h of its creation |
| `root_token` | the root token making a change without a [break-glass](/guide/hardening#break-glass-only) reason while admin users exist | one finding an hour |
| `role_escalation` | a user changing their own role, bindings or team, or an account created within the window changing users' roles, teams, invites or other users' tokens | within 24 h of the account's creation |
| `signin_addresses` | one user signing in from many networks (/24, /48) | 4 within 60 min |
| `rate_limit_storm` | one credential hitting the [API rate limits](/guide/sign-in#rate-limits) in many different minutes | 5 within 10 min |

A credential is the event's user and how it signed in ("eve (token)",
"eve (session)"; rate limits name the token). A detector raises at most one
finding per credential or user within its window. What the detectors keep
between passes is small: the matches still inside each window, when each
last raised a finding and the accounts created recently
(`flotila/anomalies/state`); the newest 200 findings are kept in
`flotila/anomalies/findings`. The first run starts at the newest event: what
happened before is not looked at.

To support them the audit log says a little more: sign-ins (`LOGIN`) end
with ` from <address>`, user changes name what changed in who may do what
(`created as admin`, `role viewer -> admin`, `bindings changed`), team
changes `members changed`, `bindings changed` and `includes the caller`.

Admins turn each detector on or off and set its threshold and window on the
Security page or with `PUT /api/security/anomalies/policy` (stored in
`flotila/anomaly-policy`; a sensitive change that needs a
[recent sign-in](/guide/sign-in#step-up-re-authentication)):

```sh
curl -X PUT -H "Authorization: Bearer $FLOTILA_TOKEN" $FLOTILA/api/security/anomalies/policy \
  -d '{"detectors":{"mass_delete":{"threshold":10,"window_min":15},"signin_addresses":{"enabled":false}}}'
```

`GET /api/security/anomalies` lists the findings (`?open=true` only those
not acknowledged) with `behind`, the events that made them;
`POST /api/security/anomalies/{id}/ack` acknowledges one.

### Responding to a finding

Each finding names what it is about where the log says it: the user, the
API token (`token_new_address`, a rate-limited token) and addresses (the
token's new address, the networks of `signin_addresses`, a rate-limited
address). From the finding on the Security page an admin can, in one click:

| Response | What it does | Undo |
| --- | --- | --- |
| `end_sessions` | signs the user out everywhere (every browser session ends) | none: they sign in again |
| `disable_user` | the user cannot sign in or use their tokens, sessions end | **Enable** the user again |
| `revoke_token` | deletes the API token the finding names | none |
| `block_address` | refuses the API to an address or network (the finding's, or one you type) for 5 minutes to 30 days | **Unblock** |

Responses are admin-only, need a [recent sign-in](/guide/sign-in#step-up-re-authentication)
and are in the audit log; each one is recorded on the finding with who and
when (and its undo). Some are refused: disabling the last enabled admin or
yourself; responses for findings about the root token (it names no user;
rotate it with `bootstrap.sh --rotate-token`); blocking private ranges,
loopback, the trusted proxies (the edge, a CDN) or a network wider than /16
(/32 for IPv6). Ending your own sessions, revoking the token you call with
or blocking your own address asks you to confirm first.

```sh
curl -X POST -H "Authorization: Bearer $FLOTILA_TOKEN" \
  $FLOTILA/api/security/anomalies/token_new_address-4711/respond \
  -d '{"action":"block_address","minutes":120}'
```

**Address blocks** live next to the [API rate limits](/guide/sign-in#rate-limits)
(`flotila/address-blocks`): a blocked client gets `403` with
`{"code":"address_blocked"}` and `Retry-After` on every API route, signed in
or not (sign-in, hooks), counted as class `blocked` in
`flotila_api_rate_limited_total`. The address is the one the token
allowlists use: `X-Forwarded-For` counts only through trusted proxies. Each
replica reads the list every 30 seconds (the one that made the block at
once). The root token is never blocked, so break glass still works. Blocks
end by themselves; `GET /api/security/blocks` lists them, `POST
/api/security/blocks` adds one without a finding and `DELETE
/api/security/blocks/{id}` lifts one (the Security page's Address blocks
list).

**Automatic responses** are off by default. Per detector, the policy's
`respond` names responses taken at once on every new finding of that
detector, by `anomalies`, for example revoking a fresh token used from
another network and blocking that address for two hours:

```sh
curl -X PUT -H "Authorization: Bearer $FLOTILA_TOKEN" $FLOTILA/api/security/anomalies/policy \
  -d '{"detectors":{"token_new_address":{"respond":["revoke_token","block_address"],"block_min":120}}}'
```

A detector takes only the responses that fit what its findings name
(`root_token` none; `mass_delete`, `secret_reads` and `role_escalation` the
user's; `token_new_address` and `rate_limit_storm` all four;
`signin_addresses` the user's and blocks). An automatic response never
disables the last enabled admin and never acts on the root token; one that
cannot be taken is recorded on the finding as skipped with the reason. Each
is an audit event (user `anomalies`, method `RESPOND`).

## Webhooks or notifications?

[Notification channels](/guide/notifications) are for people: a chat
message for chosen events, across projects, sent once. Webhooks are for
programs: every event of one project (including API changes), signed, in
order and retried.
