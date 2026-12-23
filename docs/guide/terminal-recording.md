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
