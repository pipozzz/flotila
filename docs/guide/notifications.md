# Notifications

Something broke at 3 a.m.: who hears about it, where, and who gets out of
bed? This page answers that in four layers:

- **Channels** are the places messages go: a Slack channel, an e-mail
  list, PagerDuty, a phone through Pushover. A channel picks **events**
  (something finished: a deploy failed, a backup ran) and **alerts**
  (a condition that lasts: a service is down, a disk is full). One with every
  alert ticked also gets those that later versions add.
- **Personal notifications** let each user follow what they care about
  without an admin setting up a channel, with quiet hours; **digests**
  send a project's week in one message.
- **Alert rules** decide when a condition is worth a message: thresholds,
  how long it must last, for which project, app or database, to which
  channels.
- **On-call** turns an alert into a page to a person, escalates until
  someone acknowledges it, and keeps the incident's timeline and its
  postmortem.

A channel and a stricter rule for one project, in two calls:

```sh
curl -X PUT $FLOTILA/api/notifications/shop-team -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"slack","url":"https://hooks.slack.com/services/…","events":["deploy_failed","service_down"],"projects":["shop"]}'
curl -X PUT $FLOTILA/api/alerts/rules/shop-memory -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"memory_high","threshold":75,"for_seconds":600,"project":"shop","channels":["shop-team"]}'
```

| Section | For |
| --- | --- |
| [Channels](#channels) | what a channel gets, [the kinds](#channel-kinds) and their settings, [message templates](#message-templates) |
| [Personal notifications](#personal-notifications) | a user's own subscriptions and quiet hours |
| [Desktop notifications](#desktop-notifications) | the browser tells you when your build, deploy or run ends |
| [Digests](#digests) | a project's day or week in one message |
| [Alerts](#alerts) | every alert and its default, [rules](#rules), [runbooks](#runbooks), [database health](#database-health), [log rules](#log-rules), [muting](#muting) |
| [On-call and escalation](#on-call-and-escalation) | schedules, escalation policies, [calendar export](#calendar-export), [inbound alerts](#inbound-alerts), [incident timelines and postmortems](#incident-timelines-and-postmortems) |

## Channels

Admins add channels under Notifications (or `PUT /api/notifications/{name}`):
Slack, Discord, Microsoft Teams, Mattermost or Google Chat webhook, Telegram
bot (`token` + `chat`), a Matrix room, email over SMTP, ntfy, Gotify,
Pushover, PagerDuty, Opsgenie, or a generic webhook that receives the
event as JSON (see [channel kinds](#channel-kinds)). Each channel picks events
(`deploy_failed` with [why it failed](/guide/concepts#why-a-deploy-failed), `build_failed`, `backup_failed`, `cron_failed`, `release_failed`,
`drill_failed`, `vulnerabilities_found` ([image scanning](/guide/scanning)), `secrets_found` ([secret scanning](/guide/builds#secret-scanning)), `db_failover` ([automatic failover](/guide/database-replicas#automatic-failover)), `volume_move_failed` ([moving volumes](/guide/shared-storage#move-existing-volumes)), `db_moved` and `db_move_failed` ([a move](/guide/placement#move-a-database)), `db_rotation_failed` ([password rotation](/guide/database-users#password-rotation)), `db_maintenance_failed` (a scheduled [VACUUM](/guide/database-insights#maintenance)), `db_refresh_failed` ([refresh from another database](/guide/database-backups#refresh-from-another-database)), `db_import_failed` ([imports](/guide/database-backups#importing-an-external-database)), `db_update_available` and `db_update_failed` ([minor version updates](/guide/database-replicas#minor-version-updates)), `access_break_glass` ([just-in-time access](/guide/access)) and `gitops_failed` ([GitOps](/guide/gitops)) by default; also `db_rotated`, `db_refreshed`, `db_imported`, `db_updated`, `deploy_succeeded`, `build_succeeded`,
`drill_succeeded` ([restore drills](/guide/database-backups#restore-drills)),
`health_check_failed` ([health checks](/guide/cluster#health-checks)),
`flotila_update_available` (a newer flotila release, [update check](/guide/upgrading#what-s-new-and-the-update-check), by default),
`audit_stream_failed` ([audit log streaming](/guide/events#audit-log-streaming), by default),
`auth_new_device` and `auth_failures` ([sign-in history](/guide/sign-in); `auth_failures` by default),
`root_token_used` ([break-glass root token](/guide/hardening#break-glass-only), by default),
`announcement_created` ([announcements](/guide/ui#announcements): also to the channels an admin picks when publishing one),
`lockdown_enabled` (critical) and `lockdown_lifted` ([lockdown](/guide/hardening#lockdown): always to every channel, whatever it subscribes to),
`admin_approval_requested` and `admin_approval_bypassed` (by default), `admin_approval_decided` ([two-person rule](/guide/hardening#two-person-rule)),
`user_invited` and `invite_accepted` ([invites](/guide/sign-in#invites)),
`deploy_verified` and `deploy_rolled_back` (by default; [deploy verification](/guide/verification#roll-back-when-alerts-fire)),
`rollout_failed`, `rollout_succeeded`, `update_available`, `base_image_updated` ([base image updates](/guide/builds#base-image-updates)), `app_sleep`,
`app_wake` ([sleeping apps](/guide/sleeping)), `app_paused`, `app_resumed`, `volume_moved`, `env_paused`,
`env_resumed` ([pausing apps](/guide/pausing)), `secret_rotation_failed` ([scheduled rotation](/guide/env#scheduled-rotation), by default), `project_archived`, `project_unarchived` ([archiving a project](/guide/pausing#archiving-a-project)), `app_idle` ([idle apps](/guide/costs#idle-apps)), `template_update_available` ([template updates](/guide/templates#update-an-app-from-its-template)), `access_review_due` ([access review](/guide/access#access-review)), `approval_requested`,
`approval_partial`, `approval_decided` ([deploy approvals](/guide/approvals)), `access_requested`,
`access_decided` ([just-in-time access](/guide/access)), `gitops_applied`,
`gitops_drift` ([GitOps](/guide/gitops)), `env_expiring`, `env_expired`
([ephemeral environments](/guide/concepts#ephemeral-environments)), `token_expiring`,
`token_expired` ([token expiry](/guide/sign-in#token-expiry)), `node_maintenance`
([node maintenance](/guide/cluster#scheduled-maintenance): a window started, ended or did not start),
`deploy_scheduled`, `scheduled_deploy_done`, `scheduled_deploy_failed`
([scheduled deploys](/guide/scheduled-deploys)), `pipeline_promoted`, `pipeline_held`
([release pipelines](/guide/promote#release-pipelines))) and [alerts](#alerts) (`node_down`, `service_down`,
`crash_loop`, `memory_high`, `disk_high`, `error_rate`, `latency_high`,
`check_down`, `cert_expiring`, `slo_fast_burn`, `slo_slow_burn`, `budget`, `cost_anomaly`, `secret_stale`, `volume_high`, `quota_exceeded`, `db_wraparound`, `db_connections`, `db_long_transaction`, `db_replication_lag`, `cron_missed`, `cron_slow`, `backup_check_failed`, `backup_anomaly`, `dns_record_failed`, `job_drift`, `domain_expiring`, `domain_status`, `capacity_low`, `storage_down`, `storage_degraded`, `log_match`, `metric`), and
optionally projects. The URL or
token is write-only. Every replica checks about every 20 s; a check-and-set
write on `flotila/notify-state` decides which replica sends, so each event is
sent once per channel (and is not retried after three failed attempts).

### Channel kinds

| Kind | Settings | Notes |
|---|---|---|
| `slack` | `url`: the incoming webhook; optional `signing_secret`, `bot_token`, `email_match` | text message; with a signing secret, [buttons](#slack-buttons) on approvals and on-call pages |
| `discord` | `url`: the incoming webhook | text message |
| `teams` | `url`: the webhook of a Teams workflow | an Adaptive Card; in Teams: Workflows → "Send webhook alerts to a channel" (or to a chat) |
| `telegram` | `token` (from @BotFather), `chat` | text message |
| `email` | `host`, `port`, `tls`, `user`, `password`, `from`, `to` | plain text; the subject is the first line |
| `ntfy` | `url` (the server, default `https://ntfy.sh`), `topic`, optional `token` | priority from the event |
| `mattermost` | `url`: an incoming webhook (https) | Markdown message |
| `googlechat` | `url`: a space's webhook (https) | text message |
| `gotify` | `url` (the server: https, or http on a private address), `token` (an application's) | priority from the event |
| `pushover` | `token` (an application's API token), `user` (user or group key), optional `retry`, `expire` | priority from the event; emergency for critical alerts |
| `pagerduty` | `token`: an Events API v2 integration key | alerts open and resolve incidents |
| `matrix` | `url` (the homeserver: https, or http on a private address), `chat` (the room ID), `token` (a bot account's access token) | formatted message |
| `opsgenie` | `token` (an API integration's key), `region` (`us`, the default, or `eu`) | alerts create and close Opsgenie alerts |
| `webhook` | `url` | the event as JSON with a `text` |

**Email** uses your SMTP server. `tls` is `starttls` (the default, port
587: the connection must be upgraded, or nothing is sent), `tls` (port 465)
or `none` (port 25; logging in then fails, as the password would go in
clear, except to a server on localhost). Without `user` it sends without logging in. `to` takes up to 20
addresses.

```sh
curl -X PUT $FLOTILA/api/notifications/ops-mail -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"email","host":"smtp.example.com","user":"flotila","password":"…",
       "from":"flotila@example.com","to":["ops@example.com"]}'
```

**ntfy** publishes to a topic on ntfy.sh or your own server, with an
access token for protected topics. On ntfy.sh anyone who knows a topic can
read it: pick a long, random name. Priority: `node_down`, `storage_down`, `service_down`,
`check_down` and `db_failover` are urgent (5); other alerts, failures and
`vulnerabilities_found` high (4); successes, sleep and wake low (2).

**Mattermost** posts to an incoming webhook (Integrations → Incoming
Webhooks) as user `flotila`: the title in bold, the detail, then the event,
project and time. **Google Chat** posts to a space's webhook (the space's
Apps & integrations → Webhooks). Both URLs carry the secret and must be
https.

**Gotify** sends to your Gotify server (`POST /message` with the
application's token in `X-Gotify-Key`). The server must be https, or plain
http on a private address: a private, loopback, link-local or CGNAT
(Tailscale) IP, or a name such as `gotify`, `gotify.lan`, `*.internal`,
`*.local` or `*.consul`. Priority: `node_down`, `storage_down`, `service_down`, `check_down`
and `db_failover` 9, failures 7, other alerts, `update_available` and
`vulnerabilities_found` 5,
successes, sleep and wake 2; a test 5.

```sh
curl -X PUT $FLOTILA/api/notifications/homelab -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"gotify","url":"http://10.0.0.20:8080","token":"AbCdEf.123456"}'
```

**Pushover** sends with an application's API token to a user or group key.
`node_down`, `storage_down`, `service_down` and `check_down` page with emergency priority
(2): Pushover repeats them every `retry` seconds (default 60, at least 30)
until someone acknowledges them in the app or `expire` seconds pass
(default 3600, at most 10800); when the alert clears, flotila cancels the
repeats (by a tag per alert) and sends the resolution quietly. Other
failures are high priority (1), other alerts, `update_available` and `vulnerabilities_found`
normal (0), successes, sleep and wake quiet (-1). An on-call page's
acknowledge link comes as the message's URL. Messages are cut at 1024
characters.

```sh
curl -X PUT $FLOTILA/api/notifications/ops-phone -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"pushover","token":"azGDORePK8gMaC0QOYAMyEEuzJnyUi","user":"uQiRzpo4DXghDmr9QzzfQu27cmVRsG","retry":120}'
```

**PagerDuty** sends to the Events API v2 with the integration key of a
service. An alert opens an incident (severity critical for nodes, services
and checks down, warning for the others) and resolves it when its
condition clears: the dedup key is the condition, so the same alert firing
again while the incident is open does not open another. Failure events
(`deploy_failed`, `backup_failed`, …) open one incident each, which you
resolve in PagerDuty. Successes, `update_available`, sleep and wake are
sent as change events, which appear on the service without paging anyone.
Send test opens an incident and resolves it right away.

**Matrix** posts into a room through the homeserver's client-server API
(`PUT /_matrix/client/v3/rooms/{room}/send/m.room.message/{txnId}` with the
access token as a bearer token). Create a bot account, invite it to the
room and join it, and take its access token (Element: Settings → Help &
About → Access Token, or a `POST /_matrix/client/v3/login`). `chat` is the
room's ID (`!…:example.org`, Element: room settings → Advanced), not an
`#alias`. The homeserver must be https, or http on a private address, as
for Gotify. Messages carry the text as `body` and an HTML
`formatted_body` (the title in bold, the detail, then the event, project
and time). Failures and firing alerts are `m.text`; successes, resolved
alerts, sleep and wake are `m.notice`, which Matrix clients keep quiet by
default. The transaction ID is derived from the event, so a retried
delivery is posted once. Encrypted rooms are not supported: use a room
without end-to-end encryption.

```sh
curl -X PUT $FLOTILA/api/notifications/ops-matrix -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"matrix","url":"https://matrix.example.org","chat":"!QtykxKocfZaZOUrTwp:example.org","token":"syt_…"}'
```

**Opsgenie** sends to the Alert API with the key of an API integration
(a team's Integrations → API; the key needs create and update access) in
the account's `region` (`us`: api.opsgenie.com, `eu`: api.eu.opsgenie.com).
Like PagerDuty, an alert creates an Opsgenie alert whose alias is the
condition (`flotila:service_down:shop--production--web:web`), so the same
alert firing again is deduplicated, and closes it when the condition
clears. Priority: `node_down`, `storage_down`, `service_down`, `check_down` and
`db_failover` P1, failures P2, other alerts, `update_available` and
`vulnerabilities_found` P3. Failure events create one alert each, which
you close in Opsgenie. Successes, sleep, wake and Send test create a P5
alert and close it at once, so they are recorded without staying open.
The alert's entity is the app or database, its tags `flotila`, the event
and `project:<name>`, its details the event, project, alert rule and an
on-call acknowledge link. Neither Opsgenie nor PagerDuty channels can
receive [digests](#digests).

```sh
curl -X PUT $FLOTILA/api/notifications/ops-genie -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"opsgenie","token":"0b2a8c1e-3f4d-4e5a-9b6c-7d8e9f0a1b2c","region":"eu"}'
```

### Slack buttons

A `slack` channel can act, not only tell: with its Slack app's **signing
secret**, `approval_requested` and `approval_partial` messages get
**Approve** and **Reject** buttons and on-call pages sent to the channel
**Acknowledge**. A click runs as the flotila user the Slack account is
linked to, through the same routes as the UI: the role in the project,
the [approval rules](/guide/approvals#approving) (never the one who
asked, required approvals, freezes), lockdowns and archives all apply,
and the audit log and event log show the user `via slack`. The message
then loses its buttons and says who did what; a refusal (no right,
decided already, a stale change) is shown only to whoever clicked.

Set it up once per Slack app:

1. In the Slack app that owns the incoming webhook (api.slack.com/apps),
   turn on **Interactivity & Shortcuts** and set the Request URL to
   `https://<flotila>/hooks/slack/<channel>`, the name of the flotila
   channel (the channel form shows it).
2. Add a **slash command** `/flotila` with the same Request URL: people
   link their Slack account with it.
3. Copy the app's **Signing Secret** (Basic Information → App
   Credentials) into the channel's *Signing secret* and save. It is
   write-only, like the webhook URL.

Channels posting through the same Slack app share its signing secret;
the Request URL names any one of them. Buttons are only in messages of
channels that have the secret: a user's own Slack contact method on the
Account page has none.

**Linking accounts.** Each person links their Slack account once: on the
Account page, under *Slack*, **Make a link code** shows a code valid for
10 minutes, used once; typing `/flotila link CODE` in Slack links the
Slack user (workspace and user ID, as Slack signs them) to that flotila
user. `/flotila whoami` shows the link, `/flotila unlink` or the Account
page removes it, and deleting the user removes their links. Codes are
made only in the browser (never with an API token, whose project, role
and scope limits a link would not keep) and ask for a recent sign-in
confirmation. Wrong codes are limited to 5 per Slack user in 15 minutes.
A link ends when the account's sign-ins are reset (a password change,
signing out everywhere, a [lockdown](/guide/hardening#lockdown) that
revokes sessions) and is refused while the
[two-factor policy](/guide/sign-in#two-factor-policy) blocks the account. An unlinked click
answers with these steps.

**SSO email matching** (optional): with a bot token of the app
(`xoxb-…`, scope `users:read.email`) and *Match SSO emails* on, an
unlinked Slack user of the bot's own workspace, clicking in it, whose
confirmed Slack email is the SSO email of exactly one enabled flotila user
(as an admin entered it on the user) is linked to that user at the first
click. Users of other organisations in a Slack Connect channel are never
matched: their admins set their emails. Two users with that email, an
unconfirmed email or a GitHub login link nobody; use a code then.

Slack's requests are checked against the signing secret (HMAC-SHA256 of
`v0:<timestamp>:<body>`) and refused when the timestamp is more than 5
minutes off; a request seen already is answered but not run again.
flotila sends the result only to the interaction's `response_url` on
`hooks.slack.com`. During a [lockdown](/guide/hardening#lockdown) the
buttons answer that changes from Slack are paused: use the UI.
Mattermost's interactive buttons are not supported yet.

```sh
curl -X PUT $FLOTILA/api/notifications/approvals -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"slack","url":"https://hooks.slack.com/services/…","signing_secret":"…",
       "events":["approval_requested","approval_partial","approval_decided"]}'
```

### Message templates

<div v-pre>

A channel can replace the built-in text with its own: `templates` maps an
event (`deploy_failed`, `service_down`, …) or `default` (every event without
its own template) to a [Go text/template](https://pkg.go.dev/text/template).
The first line of the result is the title (the email subject, the bold line
in Mattermost, Matrix and Teams, the summary in PagerDuty and Opsgenie), the
rest the detail. Send test uses `default`; digests and cost reports keep
their own text. On the Notifications page: Edit a channel → Message
templates, with a Preview per template and Send sample for a saved channel.

```sh
curl -X PUT $FLOTILA/api/notifications/ops-slack -H "Authorization: Bearer $TOKEN" -d '{
  "kind":"slack","events":["deploy_failed","service_down"],
  "templates":{
    "default":"{{.Icon}} *{{upper .Kind}}* {{.App}}\n{{.Message}}{{if .Link}}\n<{{.Link}}|Open>{{end}}",
    "deploy_failed":"Deploy of *{{.Name}}* failed in {{.Environment}} ({{date \"15:04\" .Time \"Europe/Bratislava\"}})\n{{trunc 300 .Message}}"
  }}'
```

Fields (all strings except `.Resolved`):

| Field | |
|---|---|
| `.Kind` | the event, e.g. `deploy_failed` |
| `.Severity` | `info`, `warning`, `error` or `critical` |
| `.Project`, `.Environment`, `.Name` | where it happened (empty for cluster events) |
| `.App` | the app or database as `project/environment/name` |
| `.Message` | the detail line(s) |
| `.Title`, `.Text`, `.Icon` | the built-in title, whole text and its emoji |
| `.Link` | an alert's acknowledge link, else the project's event log (needs `FLOTILA_PUBLIC_URL` or the on-call public URL) |
| `.Time` | RFC 3339, UTC |
| `.Resolved`, `.Rule` | an alert that cleared; the alert rule |
| `.Runbook` | an alert's [runbook](#runbooks) link (the rule's, or its section of the [runbooks guide](/guide/runbooks)); empty for other events and for notes without a public URL |

Functions: `and`, `or`, `not`, `len`, `index`, `eq`, `ne`, `lt`, `le`, `gt`,
`ge`, `print`, and `upper`, `lower`, `trim`, `trunc N`, `replace OLD NEW`,
`contains SUB`, `hasPrefix P`, `hasSuffix S`, `default VALUE` (the value
comes last, so they work in pipes: `{{.Message | trunc 80}}`), `date LAYOUT
TIME [ZONE]` (`{{.Time | date "15:04"}}`, or with a zone `{{date "15:04"
.Time "Europe/Bratislava"}}`). `range`, `define`, `block`, `template`, `call`, `printf`, `html`, `js`,
`urlquery` and `slice` are refused.

Safety:

- Values printed by `{{…}}` are escaped for the channel: `&`, `<`, `>` as
  entities for Slack and Google Chat (so an app's detail cannot ping
  `<!channel>` or hide a link), Markdown and `@everyone`/`@here`/`@channel`
  mentions for Discord, Mattermost and Teams (a value that is one plain
  http(s) URL, like `.Link`, stays as it is so it still links). The
  template's own text is your markup. Other kinds get plain text: Matrix's HTML part escapes the
  whole message, emails are `text/plain`, JSON bodies are encoded by
  flotila, control characters (except newline and tab) are removed.
- A template only makes text: the URL, chat, room or recipients are the
  channel's, and the webhook payload's fields stay the event's (`text` is
  the template's).
- Up to 20 templates per channel, 4 KiB each and 40 KiB together as
  stored (JSON, where `<`, `>` and `&` take 6 bytes). Saving checks each one with
  sample events and answers 422 with the line, e.g. `templates.default:
  line 1:3: at <.Projekt>: map has no entry for key "Projekt"`.
- Templates are kept when a PUT omits them, also when it changes the kind.
  Discord messages are cut to 1900 characters and Telegram ones to 4000
  (their APIs refuse longer text).
- Rendering stops after 8 KiB of output or 200 ms; a template that fails at
  send time (say `index` on a short value) sends the built-in text and logs
  a warning.

`POST /api/notifications/{name}/preview` renders a template with sample data
for an event (`{"event":"service_down","template":"…"}`; omitted `template` =
the stored one) and sends nothing; `"send":true` sends the result to the
saved channel as a test message (PagerDuty resolves it, Opsgenie closes it),
at most once per channel every 10 seconds.

</div>

## Personal notifications

Channels belong to a team; each user can also ask to hear about events
themselves, under **Notifications** on their own **Account** page (or
`PUT /api/me/notifications`). Only their own: admins cannot change another
user's.

A **subscription** is a project (or `*` for every project the user sees),
events (the channels' events, plus `alerts` for every [alert](#alerts)
kind) and where they go (`via`):

- `email`: the user's email: their email [contact methods](#on-call-and-escalation),
  or else the address of their SSO sign-in sent through the first email
  channel;
- `contacts`: every contact method; `contact-2`: the second one.

`only_mine` narrows `deploy_failed`, `deploy_succeeded`,
`deploy_verified` and `deploy_rolled_back` to deploys the user started (they saved the change in
the UI, the API or the CLI; deploys of pushed builds have no user).

**Quiet hours** (`from`, `to` as `HH:MM` in a `time_zone`; `to` before
`from` spans midnight) hold notices and send them as one summary when they
end. Alerts of a project where the user is on call right now (a schedule
of the project) are sent anyway.

```sh
curl -X PUT $FLOTILA/api/me/notifications -H "Authorization: Bearer $TOKEN" -d '{
  "subscriptions": [
    {"project": "shop", "events": ["deploy_failed", "deploy_succeeded"], "only_mine": true, "via": ["email"]},
    {"project": "*", "events": ["alerts", "approval_requested", "access_requested"], "via": ["contact-1"]}],
  "quiet": {"from": "22:00", "to": "07:00", "time_zone": "Europe/Bratislava"}}'
```

The notify loop sends them right after the channels, from the same claimed
list of events, so each is sent once per user. Access is checked when it
sends: a user gets events only of projects they can see now (events of no
project, such as `health_check_failed`, only admins), and
`approval_requested`, `approval_partial` and `access_requested` only when
they may decide them (`approval_partial`: may still approve, not having
approved already). Removing a user removes their preferences.

`token_expiring` and `token_expired` of a user's own [API tokens](/guide/sign-in#token-expiry),
and `account_dormant` and `token_dormant` of the
[dormancy policy](/guide/sign-in#dormant-accounts-and-unused-tokens),
always reach that user, preferences or not: through the `via` of a
subscription to them (project `*`), or else by `email`. Other users do not
get them through preferences; channels that subscribe do.

`comment_mention`: someone wrote `@you` (or `@<a team of yours>`) in a
[comment](/guide/ui#comments) on a deploy, build, approval or incident
of a project you can see. It reaches only you, preferences or not:
through the `via` of a subscription to `comment_mention` for that project
(or `*`), or else by `email`; channels never get it.

## In-app inbox

The bell in the UI's header opens what concerns you, with the count of
unread items in its name; **See all** (or `#/inbox`) is the same list as a
page. Items come newest first, grouped by day, each linking to its app,
database, approval, incident or account page. Opening an item marks it
read; **Mark all read** marks everything read.

The inbox stores nothing of its own: it is a view over the [event
log](/guide/events) and the records that wait for you. It shows:

- **What waits for you** (on top while it waits): changes you may approve
  (not yet approved by you), admin actions waiting for a second admin
  under the [two-person rule](/guide/hardening#two-person-rule) (cluster
  admins other than who asked), access requests you may decide, and open
  incidents that paged you and nobody acknowledged yet;
- **Events you subscribed to** under [Personal
  notifications](#personal-notifications) (the same projects, events and
  `only_mine`; `via` and quiet hours do not matter here: the inbox is not
  a push). Without any subscription, a default: your own deploys
  (`deploy_failed`, `deploy_succeeded`, `deploy_verified`,
  `deploy_rolled_back`), approvals,
  admin approvals and access requests of yours that were decided, your
  scheduled deploys;
- **About your account**, always: your API tokens expiring or expired,
  invites you sent that were accepted, sign-ins from a new device and runs
  of failed sign-ins;
- **For admins**, always: [suspicious activity](/guide/events#suspicious-activity)
  findings, linking to the Security page.

Only events of projects you can see now are listed. The UI checks every
30 seconds while the tab is visible and never makes a sound.

What you have read is kept in `flotila/inbox/<user>`: the newest event read
with **Mark all read**, its time (for what waits), and up to 200 items read
one by one. The API is `GET /api/me/inbox` and `POST /api/me/inbox/read`
([reference](/reference/api)); the install token has no inbox.

## Desktop notifications

You start a deploy, switch to another tab and forget about it. With
desktop notifications on, the browser tells you when it is done:

- a **build** you started finished or failed;
- a **deploy** you started is healthy, failed or was rolled back by its
  [verification](/guide/verification);
- a **one-off run** you started in this browser (the Runs tab) ended;
- someone asks **you to approve** a change (a change you may approve, as
  in the [inbox](#in-app-inbox)).

Turn them on in **Account → Desktop notifications**: the switch asks the
browser for permission (only then, from your click) and stores the opt-in
with your account, so other browsers you sign in to show them too once
you allow it there. Each kind can be turned off; **Send a test
notification** shows one. If the browser blocks notifications for the
site, the card says so: allow them in the browser's site settings.

For a single deploy, **Notify me when done** on the app's deploy progress
asks for one notification when that deploy ends, whatever the settings
above (the browser still has to allow it).

How it works: there is no push service. While at least one flotila tab is
open, one of them (the others wait their turn, through the browser's Web
Locks, else a lease in local storage) checks every 15 seconds, also while
hidden: the [event log](/guide/events) for `build_*` and `deploy_*` events
whose user is you (the deploy record's `by`; for builds, who started them
in the UI, the CLI or the API, recorded in the build job's meta
`flotila.by`, and the deploy of such a build is theirs too; a build held
for an approval is who asked for it; pushed builds name nobody), the inbox
for approvals waiting
for you, and the deploys and runs being watched. Tabs share what was
already shown, so each notification comes once, and a deploy's event and
its **Notify me when done** do not both pop up. Clicking a notification
opens the app's page. Nothing from before the tab was open is shown.

The opt-in is the `desktop` field of `GET/PUT /api/me/prefs`
([reference](/reference/api)); the install token has none. In the demo
(`?mock`) notifications never start by themselves; `?mock&notify` turns
the notifier on with a build or deploy of yours now and then.

## Digests

Instead of following every notification, a team can get a summary of its
project once a week or once a day. The project's settings (Digest) choose
when and where:

```json
"digest": {"frequency": "weekly", "day": "monday", "hour": 9,
           "time_zone": "Europe/Bratislava", "channels": ["team-mail", "team-slack"]}
```

It covers the period that ends at the hour:

- deploys, failures and the change failure rate, rollbacks, time to restore
  ([delivery metrics](/guide/dora));
- builds and failed builds;
- alerts fired and resolved with the mean time to resolve, the most
  frequent ones; on-call incidents opened and resolved, with
  [MTTA and MTTR](#incident-timelines-and-postmortems);
- [uptime](/guide/uptime) of the project's checks;
- [SLO](/guide/slo) error budget left;
- the [cost](/guide/costs) forecast for the month against the budget;
- new [vulnerabilities](/guide/scanning);
- environment copies and certificates of the project's domains that expire
  within 7 days; [approvals](/guide/approvals) waiting, and those partly
  approved with who approved them (`2 of 3`);
- [stale secrets](/guide/env#stale-secrets): env keys older than the
  project's `secrets` policy, oldest first;
- [idle apps](/guide/costs#idle-apps) with why and what they cost a
  month, the costliest first (not with `idle_days: 0`).

With `"cost_report": true` the channels also get each finished month's
[cost report](/guide/costs#monthly-reports) on the 1st (UTC): email with
the CSV attached, chat channels the totals; the digest shows last month's
total as a line.

Email channels get an HTML table with a plain-text part; chat channels
(Slack, Discord, Telegram, Teams, ntfy, webhook) a short text, the webhook
as an event `digest` with `text`. PagerDuty and Opsgenie channels cannot take a digest.
A channel limited to projects must include this one.

One replica sends the digests (a lease), each once per due time; one
missed by more than half its period (the control plane was down) is
skipped until the next. **Preview** shows the digest of the period ending
now, **Send now** sends it (`GET /api/projects/{p}/digest`, `POST
…/digest/send`). Parts that cannot be read (no metrics for SLOs, no
pricing for costs) are left out and named at the end.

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
| `memory_high` | memory use of a service's instance, of its reserved `memory_mb`, or of its limit `memory_max_mb` when it [bursts](/guide/concepts#memory-above-the-reservation) (above 100% it is killed) | 90% for 5 minutes |
| `disk_high` | how full a disk of a node is | 90% for 5 minutes |
| `error_rate` | share of requests to a service's domains answered with 5xx at the edge, over 5 minutes (only with at least a request a minute) | 5% for 5 minutes |
| `latency_high` | 95th percentile response time of a service at the edge, over 5 minutes | 2000 ms for 5 minutes |
| `check_down` | consecutive failed runs of an [uptime check](/guide/uptime) (scope: its project, the check's name as app) | 2 or more, at once |
| `cert_expiring` | the TLS certificate of an https [uptime check](/guide/uptime#tls-certificates) expires within the check's `cert_expiry_days` (14 by default; once per certificate, resolved when a renewed one is seen), an [uploaded certificate](/guide/edge#own-certificates) or a CA of a service's [client certificates](/guide/edge#client-certificates) within 14 days (ACME certificates renew themselves); also once expired | no threshold, at once |
| `slo_fast_burn` | how fast a service burns the error budget of its [objectives](/guide/slo), over 1 hour and 5 minutes (the lower of the two) | 14.4, at once |
| `slo_slow_burn` | the same over 6 hours and 30 minutes | 6, at once |
| `budget` | a project's or environment's monthly cost forecast reaches a threshold of its [budget](/guide/costs#budgets) (each threshold is its own alert; no threshold in the rule) | for 15 minutes |
| `cost_anomaly` | a project's, app's or database's last 24 hours cost more than 1.5 times the median of the 14 days before and at least `costs.anomalies.min_daily` more ([cost anomalies](/guide/costs#cost-anomalies)) | at once |
| `secret_stale` | an env key of an app or env group that the project's [secrets policy](/guide/env#stale-secrets) counts as a secret has not changed for its `max_age_days`; once when it goes stale and again each further period, resolved when the key changes (no threshold in the rule) | at once |
| `volume_high` | size of an app's or database's volume, [measured every hour](/guide/volumes); a rule with `"growth": true` looks at what it grows by a day | 50 GB, at once |
| `quota_exceeded` | how full a project's `volume_gb` [quota](/guide/concepts#volume-size) is, in percent of the volumes' measured sizes; at 100% new volumes are refused | 100%, at once |
| `db_wraparound` | how far a postgres database's oldest unfrozen transaction ID is on the way to wraparound (2^31), [measured every 10 minutes](/guide/database-insights#maintenance); postgres stops accepting writes near 100% | 50%, at once |
| `db_connections` | client connections of a postgres, mysql or mariadb database, in percent of its `max_connections`, [measured every minute](#database-health); at 100% new connections are refused | 80% for 5 minutes |
| `db_long_transaction` | age of the oldest open transaction or running statement of a client in a postgres, mysql or mariadb database, in seconds ([database health](#database-health)) | 1800 s (30 minutes), at once |
| `db_replication_lag` | how far a replica of a database with replicas ([postgres](/guide/database-replicas#postgres-replicas), [mysql and mariadb](/guide/database-replicas#mysql-and-mariadb-replicas)) is behind its primary, in seconds; a replica that stopped replicating counts as over any threshold ([database health](#database-health)) | 60 s for 2 minutes |
| `cron_missed` | a [cron entry](/guide/cron#alerts) with a `grace` started no run within it after a scheduled time (suspended entries and paused apps are not judged) | at once |
| `cron_slow` | the newest run of a [cron entry](/guide/cron#alerts) with a `max_duration` takes, or took, longer | at once |
| `backup_anomaly` | a database's or app's newest backup is much smaller or slower than the median of the 7 before it, or the last ones failed in a row ([backup anomalies](/guide/database-backups#backup-anomalies); thresholds in `backups.anomaly` and a database's `backup.anomaly`) | at once |
| `backup_check_failed` | the newest [check of a backup repository](/guide/database-backups#repository-checks-and-key-rotation) failed (resolved by one that succeeds) | at once |
| `job_drift` | a job flotila renders was [changed outside flotila](/guide/hardening#jobs-changed-outside-flotila) (resolved by Restore, Accept or the next save) | at once |
| `domain_expiring` | the [registration of a domain](/guide/domains#registration-expiry) flotila serves runs out: once at each of the cluster's warning days (30, 14, 7 and 1 by default) and once expired, resolved when it is renewed; scoped to the projects using it, the cluster for the apps domain and flotila's own (no threshold in the rule) | at once |
| `domain_status` | the registry shows a hold or redemption status (`clientHold`, `serverHold`, `redemptionPeriod`, `pendingDelete`, `pendingRestore`) for a domain flotila serves | at once |
| `capacity_low` | how much of a node pool's CPU or memory (the higher) its instances reserve, of its ready, eligible nodes ([capacity](/guide/cluster#capacity)); a pool an autoscaling group can still grow is left out | 85% for 15 minutes |
| `storage_down` | [shared storage](/guide/shared-storage#monitoring) cannot be read or written: no primary database, the bucket does not answer or a database server's disk is full | for 1 minute |
| `storage_degraded` | shared storage lost its standby, a server, a node that mounts, or its backup or copy is late; an alert per problem | for 5 minutes |
| `dns_record_failed` | a domain with [managed DNS records](/guide/domains#managed-dns-records) has A records flotila did not create, or the provider refuses changes (resolved when the name is in sync or no longer managed) | 10 min |
| `log_match` | log lines of apps and databases matching a rule's text, level and service within its window ([log rules](#log-rules); no built-in rule) | the rule's count, at once |
| `metric` | a value of an app's own Prometheus metrics: a metric, a function and a window, at or above the threshold or below it ([metric rules](/guide/app-metrics#alert-rules); no built-in rule) | the rule's threshold, for 5 minutes |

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

### Runbooks

A rule's **runbook** says what to do when it fires. It is either an
http(s) URL (your wiki, a document in the repository) or a heading of the
firing app's or database's [notes](/guide/ui#notes): `notes` for the notes
as a whole, `notes#<heading>` for one heading, where the heading's anchor is
its text in lowercase with dashes (`## On call: restart order` is
`notes#on-call-restart-order`; the **#** next to a heading in the Notes card
copies the reference). Notes need a rule about apps or databases (not
`node_down`, `disk_high`, `backup_check_failed`); an alert about something
else, such as an uptime check, gets the default link. Other schemes
(`javascript:`, `data:`) are refused, and links open with
`rel="noopener"`.

A rule without a runbook, built-in or your own, links to its alert's
section of the [runbooks guide](/guide/runbooks) on this site
(`https://flotila.dev/guide/runbooks#service-down`).

The link is resolved when the alert fires and goes with it everywhere:

- in **notifications** of every channel kind as a `Runbook:` line of the
  text (not in the resolution), as `.Runbook` in [message
  templates](#message-templates), as `runbook` in the webhook's JSON, as
  PagerDuty's `links`, an Opsgenie detail, a Teams card's button and
  Pushover's link (when there is no acknowledge link); a notes link needs
  `FLOTILA_PUBLIC_URL` or the on-call public URL to be sent outside the UI;
- on the **Alerts** list (firing alerts) and in the rules table;
- in the **inbox** next to the alert, in the **incident** it opens (and on
  the acknowledge page);
- on an app's **Diagnose** tab and a database's **Health** card, next to
  the firing alert.

[Inbound alerts](#inbound-alerts) bring their own: Alertmanager's and
Grafana's `runbook_url` annotation, or `runbook` in the generic format
(http(s) only).

```sh
curl -X PUT $FLOTILA/api/alerts/rules/shop-crash -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"crash_loop","threshold":3,"project":"shop","runbook":"notes#crash-loop"}'
```

### Database health

Every postgres, mysql and mariadb database is measured once a minute, through
the same exec into its servers that the [query insights](/guide/database-insights#query-insights)
use (one control-plane replica at a time, under a lease):

- **connections**: client connections against `max_connections` (postgres:
  `pg_stat_activity`'s client backends; mysql and mariadb: `Threads_connected`),
  for `db_connections`;
- **the oldest transaction**: the client session with the oldest open
  transaction, or running statement outside one, and its age (postgres:
  `xact_start` in `pg_stat_activity`, so a session left *idle in transaction*
  counts; mysql and mariadb: InnoDB transactions and the process list), for
  `db_long_transaction`. Backups' dumps (one long transaction by design) and
  VACUUM, ANALYZE and REINDEX are left out;
- **replication lag** of each replica of a database with replicas, in
  seconds (a postgres replica that applied all the WAL it received is
  caught up, even when the primary has been idle for a while), for
  `db_replication_lag`.

The latest measurement is kept in `flotila/db-health/<db>`; a measurement
older than 5 minutes is not alerted on. The database's page shows it in the
**Health** card on its overview: the connections in use, the oldest
transaction (its session, user and state; the statement for deployers), the
replicas' lag, the threshold of the rule in force for each (the lowest of the
enabled rules in the database's scope), and its firing and pending alerts.
End a long transaction under the database's Insights → Connections.

Rules work like those of the other alerts: a lower connection threshold for
one project, say, or a longer transaction allowed in a reporting database:

```sh
curl -X PUT $FLOTILA/api/alerts/rules/reports-long-tx -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"db_long_transaction","threshold":7200,"project":"shop","environment":"production","app":"reports"}'
```

The measurement is also in the API: `GET /api/addons/{id}/health`.

### Log rules

A `log_match` rule watches [central logs](/guide/logs): it counts the lines
of the apps and databases in its scope that contain a **text** (any case)
and/or are at a **level** or worse (error, warning, info), optionally of
one **service** of the rule's app, within a **window** (1 minute to a
day). At the threshold (lines, default 1) it fires, and the notification
carries the newest three lines; it resolves when the count drops under
the threshold. There is no built-in rule: each rule says what it looks
for. Like the log search, flotila builds the query from these fields, so
a rule never runs LogsQL of its own (and only reads app and database
logs, not the platform's). A [saved log search](/guide/logs#saved-searches)
becomes a rule in one step (its **Alert** button on the Logs page).

```sh
curl -X PUT $FLOTILA/api/alerts/rules/shop-payments -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"log_match","threshold":5,"project":"shop","environment":"production","app":"api",
       "log":{"text":"payment declined","level":"error","window_seconds":600},"channels":["shop-team"]}'
```

The rule is checked with the other alerts (about every 20 s) by one
query per rule; while central logs cannot be reached its state stays as
it was.

### Muting

**Mute** an alert that is firing (just that one) or a whole rule for an
hour, a day, a week. Muted alerts are still tracked and recorded in the
history (marked muted), they are just not sent, and neither is their
resolution. End a silence early with Unmute.

### Where alerts go and where they come from

New channels get all alerts with the failure events; existing channels keep
their events until you add the alerts (Notifications → edit). A webhook
receives `"resolved": true` on the message that closes an alert and the
`"rule"` that fired it. Project filters apply to service alerts; node
alerts have no project, so only channels without a project filter get
them.

Every event a channel could get is also in the [event log](/guide/events),
which programs can read with a cursor or receive through a project's
signed [webhooks](/guide/events#webhooks) (in order, retried).

`memory_high`, `disk_high`, `error_rate`, `latency_high` and the `slo_*` alerts come from the
Prometheus that runs for app autoscaling (job `flotila-autoscaler`, service
`flotila-prometheus`, see [metrics history](/guide/ui#metrics-history)); the
node ones need Nomad's `telemetry { prometheus_metrics = true,
publish_node_metrics = true }` (bootstrap.sh sets both; existing clusters:
re-run it on each node). Without that Prometheus (`APP_AUTOSCALING=false`)
they are not checked, and the other alerts still are. When a source cannot
be read for a while, its alerts stay as they were: an outage of Prometheus
does not send "resolved". Database disk use is not measured yet.

## On-call and escalation

Channels send an alert to a place; **on-call** sends it to a person and
keeps going until someone takes it. Three pieces, per project, on the
**On-call** page:

- **Schedules**: who is on call when. A schedule has one or more
  **layers**: users taking turns (a handoff every *N* days from a start,
  weekly = 7), optionally only on some days and hours (`22:00`–`06:00`
  for nights; a window past midnight belongs to the day it starts). A
  later layer wins where it applies, so a nights layer sits above the
  weekly rotation. **Overrides** put someone on call for a stretch
  (swapping a shift, covering a holiday); deployers can add them, admins
  edit the rest. Times are in the schedule's time zone.
- **Escalation policies**: who is paged in which order. Level 1 is paged
  at once, each next level after its delay (minutes) unless someone
  acknowledged. A level pages schedules (their on-call user), users or
  channels. After the last level the policy can **repeat** (up to 5
  times).
- **Contact methods**: each user sets how to reach them on their
  **Account** page (Slack, Discord or Teams webhook, Telegram, ntfy,
  webhook, or an email address sent through an email channel's SMTP
  server), and can send a test. Admins can set them for others. A URL on
  a private network needs an admin to allow `contacts` under
  [outbound requests](/guide/hardening#outbound-requests); channels set
  up by admins may reach private networks.

An alert rule gets a policy under **Escalation**. When it fires, an
**incident** opens and the first level is paged; the message has an
**Acknowledge** link (opening it shows the incident; the button
acknowledges, no sign-in needed). Acknowledging, there or on the On-call
page, stops the escalation and tells everyone paged so far. When the
alert clears, the incident resolves and they hear that too; a deployer
can also resolve it by hand. The rule's channels still get the alert as
before.

A Slack channel paged as a target, with a signing secret, also gets an
**Acknowledge** button that acknowledges as the linked flotila user (a
deployer of the project); see [Slack buttons](#slack-buttons).

Links need the address flotila is reached at: `FLOTILA_PUBLIC_URL`, or
**Public URL** in the On-call settings. Without it messages have no link.

```sh
curl -X PUT $FLOTILA/api/oncall/schedules/shop--primary -H "Authorization: Bearer $TOKEN" \
  -d '{"time_zone":"Europe/Bratislava","layers":[{"users":["ana","ben"],"start":"2026-12-07T09:00:00+01:00","rotation_days":7}]}'
curl -X PUT $FLOTILA/api/oncall/policies/shop--urgent -H "Authorization: Bearer $TOKEN" \
  -d '{"levels":[{"targets":[{"type":"schedule","name":"shop--primary"}]},
                 {"delay_minutes":10,"targets":[{"type":"user","name":"cto"}]}]}'
curl -X PUT $FLOTILA/api/alerts/rules/shop-down -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"service_down","project":"shop","escalation":"shop--urgent"}'
```

### Calendar export

Shifts can go into a calendar app, so people see when they are on call
next to their other plans. Both calendars are iCalendar files (`.ics`)
from the past week to 90 days ahead, with layers and overrides resolved
the same way pages are: one event per shift, marked as free time.

- **A schedule's calendar**: **Calendar (.ics)** on the schedule in the
  On-call page downloads every shift of the schedule with who is on call.
  It needs a sign-in (any viewer of the project), so it is a file to
  import, not a feed to subscribe to:
  `GET /api/oncall/schedules/{id}/calendar.ics`.
- **Your own feed**: **On-call calendar** on the Account page makes a
  secret URL with *your* shifts across every schedule of the projects you
  see. Calendar apps (Google Calendar "From URL", Apple Calendar
  "Subscribe", Outlook "Subscribe from web") read it without signing in
  and refresh it on their own (the feed asks for hourly). The URL is shown
  once; flotila keeps only its hash. **New URL** replaces it (the old one
  stops working at once) and **Remove** turns the feed off. A deleted or
  disabled account's feed stops answering, and projects the user loses
  access to drop out of it.

The feed's link starts with flotila's public address (as acknowledge
links do), so set **Public URL** when flotila sits behind a proxy.

```sh
curl -o primary.ics $FLOTILA/api/oncall/schedules/shop--primary/calendar.ics -H "Authorization: Bearer $TOKEN"
curl -X POST $FLOTILA/api/me/oncall/calendar -H "Authorization: Bearer $TOKEN"
# {"enabled":true,"created":"…","url":"https://flotila.example.com/oncall/ical/fcal_….ics"}
```

### Inbound alerts

Teams that already run Prometheus' Alertmanager or Grafana alerting can
page through the same schedules and policies instead of a second pager.
An **inbound alert endpoint** (On-call page, **Inbound alerts**; the
project's admin) is a secret URL `/hooks/alerts/<token>` in one format
that pages one escalation policy of the project. The URL is shown once
when it is made; deleting the endpoint stops it.

- A **firing** alert opens an incident and pages the policy's first
  level, then escalates like any other incident. The same alert again
  (same endpoint and fingerprint or `dedup_key`) updates the open
  incident's text without paging again; firing after it was resolved
  opens a new one.
- A **resolved** alert resolves its incident and tells everyone paged.
- The call is answered `202` at once and the incidents are opened in the
  background; at most 1 MiB and 100 alerts per call (more are dropped and
  noted). The endpoint keeps its 5 last payloads, shown under
  **Payloads**, with what each did and any error.

**Alertmanager** (`format: alertmanager`): a webhook receiver. Each
alert's `fingerprint` tells alerts apart; the title is the `alertname`
label, the text the `summary` and `description` annotations, the
severity the `severity` label.

```yaml
receivers:
  - name: flotila
    webhook_configs:
      - url: https://flotila.example.com/hooks/alerts/fal_…
        send_resolved: true
        max_alerts: 100
route:
  receiver: flotila
```

**Grafana** (`format: grafana`): Alerting → Contact points → a
**Webhook** integration with the URL and method POST. Grafana's payload
is Alertmanager's plus panel and dashboard links (the incident links to
the panel) and the values that fired.

**Generic JSON** (`format: generic`) for anything else: one object or an
array of them.

```sh
curl -X POST https://flotila.example.com/hooks/alerts/fal_… -H 'Content-Type: application/json' \
  -d '{"title":"Queue stuck","severity":"critical","status":"firing","dedup_key":"queue-mail",
       "labels":{"queue":"mail"},"description":"no progress for 15 min","url":"https://grafana.example.com/d/q"}'
```

`status` is `firing` (the default) or `resolved`; `dedup_key` (else the
title) tells alerts apart, so send the same key to resolve it.

```sh
curl -X PUT $FLOTILA/api/oncall/inbound/shop--prometheus -H "Authorization: Bearer $TOKEN" \
  -d '{"format":"alertmanager","policy":"urgent"}'   # → {"endpoint","token","url"}
```

Incidents, acknowledgements and resolutions are in the
[event log](/guide/events) (`incident_opened`, `incident_acknowledged`,
`incident_resolved`).

### Incident timelines and postmortems

Every incident keeps a **timeline**: when it opened and by what (a rule
or an inbound alert endpoint), each page (the level, who, how: the
contact method or channel kind, and whether it went out or the error),
escalations to the next level, updates of the alert, the
acknowledgement and who gave it, the resolution, and **notes** that
responders add (deployers of the project, also after the incident is
resolved). A timeline keeps its first entry and the newest ones, up to
200 entries; when older ones were dropped, the page says how many.

The **Incidents** page lists them with filters (project, state: open,
unacknowledged, acknowledged, resolved or all, and the last 7, 30 or 90
days or any time), 25 to a page, and shows per project **MTTA** (mean
time from opened to the first acknowledgement, of the acknowledged ones)
and **MTTR** (opened to resolved, of the resolved ones) over 30 or 90
days. Project [digests](#digests) show the same two numbers for their
period.

An incident's page has its timeline, a box for notes and its
**postmortem**: summary, impact, root cause (Markdown: headings, lists,
bold, italics, code and links, shown as text, never as HTML) and action
items with an owner and a done box, as a **draft** or **published**. The
project's admins write it; everyone who sees the project reads it.

**Publish to a status page** writes the postmortem in short (plain text,
up to 2000 characters, editable before sending) to a
[status page](/guide/uptime) of the same project: as a new incident,
resolved, or as an update of one of the page's incidents. Publishing
again to the same incident rewrites the update written before instead
of adding another; a new update or incident reaches the page's
subscribers like any other.

```sh
curl -X POST $FLOTILA/api/oncall/incidents/shop--inc-7f3a91c2/notes -H "Authorization: Bearer $TOKEN" \
  -d '{"text":"Rolled back to v41; errors stopped."}'
curl -X PUT $FLOTILA/api/oncall/incidents/shop--inc-7f3a91c2/postmortem -H "Authorization: Bearer $TOKEN" \
  -d '{"summary":"Checkout returned 502 for 3 minutes.","impact":"About 40 failed orders.",
       "root_cause":"A config map with a wrong upstream.","status":"draft",
       "action_items":[{"text":"Validate config maps in CI","owner":"ana"}]}'
curl -X POST $FLOTILA/api/oncall/incidents/shop--inc-7f3a91c2/postmortem/publish -H "Authorization: Bearer $TOKEN" \
  -d '{"page":"shop-status","title":"Checkout errors"}'
curl "$FLOTILA/api/oncall/incidents/stats?days=90&project=shop" -H "Authorization: Bearer $TOKEN"
```

Resolved incidents are kept for 90 days; an incident with a postmortem
is kept until the postmortem is deleted.
