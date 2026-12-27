# Terminal recording

Every terminal session into an app or a database is **recorded**, input
and output: the terminal on an app's or database's page, `flotila exec`,
and interactive [one-off runs](/guide/concepts#one-off-runs). Admins list and play the
recordings on the **Security** page, and every session leaves a
`terminal_session` entry in the [event log](/guide/events): who, which
app or database, when, for how long, and whether it was recorded.
File copies ([`flotila cp`](/guide/cli#copying-files) and the terminal's
**Files** button) are recorded too, as one line saying who copied which
path in which direction and how many bytes (never the content), with a
`file_copy` event; they are listed with the sessions.

## Where recordings go

Recordings are written while the session runs into the
[central logs](/guide/logs) (VictoriaLogs), as an
[asciicast v2](https://docs.asciinema.org/manual/asciicast/v2/) stream
in about one log entry a second. They are kept apart from the logs you
search (namespace `flotila-recordings`): log search never shows them.

- Without central logs (the component is not installed or does not
  answer), sessions still run but are not recorded; their event says
  `not recorded`.
- One session records at most 16 MB; after that the recording says it was
  cut and the session goes on.
- The terminal shows `[this session is recorded]` when it starts, and
  `flotila exec` prints `flotila: this session is recorded`.

## Playing back

**Security → Terminal sessions** (admins) lists the sessions of the
retention, newest first, with a project filter. **Play** opens a player:
pause, seek, speed (0.5× to 8×), pauses over 2 seconds shortened, and
typed input shown on demand. The download button saves the `.cast` file,
which `asciinema play` also plays.

```sh
curl -H "Authorization: Bearer $TOKEN" https://flotila.example.com/api/recordings?project=shop
curl -H "Authorization: Bearer $TOKEN" -o session.cast \
  https://flotila.example.com/api/recordings/1766180000-0a1b2c3d4e5f6a7b
```

## Retention

Recordings are listed and played for `retention_days` (30 by default; set
it on the Security page or with `PUT /api/recordings/settings`). The
central logs keep their data for their own retention (the `retention`
variable of `flotila-logs`), so set that at least as long. A recording
older than the setting answers 410 even while the logs still hold it.

## Requiring recording

A project can refuse terminals that cannot be recorded: **Require
terminal recording** in the project's settings, `terminal` in
`flotila.yaml`, Terraform's `terminal` on `flotila_project`, or the
project's PUT:

```json
{ "terminal": { "require_recording": true } }
```

With it, a terminal or a file copy is refused (412) while the central logs are not
running, and a session ends when writing its recording fails. A project
whose settings cannot be read at that moment (Nomad unavailable) counts
as one that requires recording. In the UI
a refused terminal shows as a lost connection; `flotila exec` prints the
reason.

Recordings hold everything typed and printed, secrets included: only
admins can read them.

## Reasons and approvals

The same `terminal` settings (**Terminal sessions** in the project's
settings, Deploy safety) can ask more of every session inside the
project's apps and databases: terminals and interactive runs, file
copies, `flotila proxy` tunnels and writes from the SQL console.

```json
{ "terminal": { "require_recording": true, "require_reason": true,
                "require_approval": true, "max_minutes": 120 } }
```

- **`require_reason`**: each session says why, in 3-500 characters (no
  control or invisible formatting characters). Without one the session
  is refused with 428 `reason_required`. The reason is kept in the
  recording's title, the `terminal_session` or `file_copy` event and
  the audit log. A reason may be given where it is not required; it is
  recorded the same way.
- **`require_approval`**: in the project's
  [protected environments](/guide/approvals) a session needs a **grant**
  first, else it is refused with 403 `approval_required`. A grant is a
  [just-in-time access](/guide/access) request of kind `session`: the
  user asks with a reason and 15 minutes up to `max_minutes` (default
  and at most 4 hours); an admin of the project (by account or binding,
  not by an elevation), the environment's approvers team or the access
  policy's approvers team approves it on the Access page or with
  `flotila access approve`. The grant covers that user and that app or
  database only, ends by itself, and can be revoked. Requests show in
  the approvers' inbox and as `access_requested`/`access_decided`
  notifications, like role requests. Where the project's access policy
  allows break glass, a user can approve their own request (notified as
  `access_break_glass`). The root token is not asked (it is break glass
  already, see [hardening](/guide/hardening)).

A grant's reason counts as the session's reason when none is given.

### From the CLI

`flotila exec`, `flotila cp`, `flotila proxy` and `flotila addon query
-write` take `-reason "…"` (or `FLOTILA_REASON`). In a protected
environment that requires approval, the command asks for a grant with
that reason and `-minutes` (default 60), prints the request's ID and
waits until it is approved (Ctrl-C stops waiting; the request stays).
`-no-wait` only asks.

```sh
flotila exec -a shop/production/api -reason "INC-142: stuck queue"
# Asked for approval of sessions in shop--production--api for 60 min (request ac-1f2e3d) …
# Approved by eve until 14:32.
```

### In the UI

The terminal, its Files dialog and the SQL console (with **Allow
writes**) ask for the reason before they connect, and in a protected
environment show the form that asks for approval; they open by
themselves once it is approved.

### Over the API

HTTP requests carry the reason in the header `X-Flotila-Reason` (or
base64url in `X-Flotila-Reason-Base64`); a browser's websocket sends the
subprotocol `reason.<base64url>` next to `flotila`. `GET
/api/apps/{id}/session-access` (and `/api/addons/{id}/...`) says what a
session there needs and returns the caller's grant or open request. A
grant is asked for with `POST /api/access {"kind":"session","target",
"minutes","reason"}` ([API](/reference/api)).
