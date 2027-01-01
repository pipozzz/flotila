# Command line

The `flotila` binary is also the client: sign in once, then deploy, read
logs and open a shell without the UI. It talks to the same API with an API
token, so it can do what the token's user can (role and projects).

Install it on Linux or macOS (amd64 or arm64) with:

```sh
curl -fsSL https://flotila.dev/cli.sh | sh
```

The script downloads the latest release's binary from GitHub, checks it
against the release's `SHA256SUMS` and installs it into `/usr/local/bin`
(with sudo when that is not writable). `FLOTILA_BIN_DIR=~/.local/bin`
installs it elsewhere, `FLOTILA_VERSION=v0.23.0` picks a release. Or get
the archive from the [releases](https://github.com/pipozzz/flotila/releases)
yourself (`flotila_<version>_<os>_<arch>.tar.gz`, checksums in
`SHA256SUMS`), or `go install github.com/pipozzz/flotila/cmd/flotila@latest`.
To update it later, run [`flotila upgrade`](#upgrading-the-cli).
A step-by-step first deploy with the CLI is in the
[tutorial](/guide/getting-started#_4b-deploy-from-the-command-line).

## Help

```sh
flotila help                  # every command in one line, grouped
flotila help deploy           # usage, flags and examples (also: flotila deploy -h)
flotila help addon users      # ... of a subcommand
flotila help environment      # environment variables, app names, exit codes
```

A wrong flag or argument prints the mistake, the command's usage in one line
and where its help is; a mistyped command suggests the closest one.

## Sign in

```sh
flotila login https://admin.example.com   # approve in the browser
flotila whoami
```

### Browser login

`flotila login` prints a code such as `BCDF-GHJK` and opens the UI's
**Sign in the CLI** page (`#/cli-auth?code=…`). Sign in there if you are not
yet (two-factor sign-in included), check that the page shows the same code
and the computer you are on, and **Approve**. The CLI gets an API token of
your account named `cli@<host>`, valid for 90 days (or less: pick 7 or 30
days, and optionally [scopes](/guide/sign-in#token-scopes), on the page; the
cluster's [maximum token lifetime](/guide/sign-in#token-expiry) caps it).
**Deny** sends it away. The token is on your **Account** page like any other,
where you revoke it.

- `-no-browser` only prints the link (a remote machine over SSH: open it on
  your own computer).
- `-token` asks for a token made in the UI (**Account → API tokens**)
  instead; a token piped into `flotila login URL` is read the same way.
- A request lasts 10 minutes and is collected once (a token approved at
  the last moment waits 2 more minutes for the CLI, then it is revoked). The code is shown on
  both sides so you approve the login you started; only the CLI that made
  the request can collect the token: it holds a secret the server keeps
  only as a hash, and the token is sealed to a key that never leaves the
  CLI. A token cannot approve a login: it takes a browser session.
- The approval is in the [event log](/guide/events) as `cli_login` and in
  the audit log.

`login` checks the token and stores the URL and token in
`~/.config/flotila/config.json` (mode 0600; `FLOTILA_CONFIG` picks another
file). `FLOTILA_URL` and `FLOTILA_TOKEN` override it, e.g. in CI.
With the root token restricted to break-glass use, `FLOTILA_BREAK_GLASS`
gives the reason every call needs ([Hardening](/guide/hardening#break-glass-only)).
`flotila logout` deletes the file; revoke the token in the UI to end it.

In GitHub Actions or GitLab CI no token needs to be stored at all:
`FLOTILA_OIDC=true` exchanges the job's OIDC ID token for a short-lived
one when a [CI trust rule](/guide/ci) of the project matches it, and
`flotila ci-token` prints such a token for other tools.

## Set up an app

`flotila init` turns the directory you are in into an app (the
[deploy button](/guide/deploy-button) does the same for a repository's
address, in the UI):

```sh
flotila init                                   # asks for project, environment, name, domain
flotila init -p shop -e staging -n web -domain staging.shop.example.com -y
flotila init -no-create -o flotila.yaml        # only write the file
```

1. **The stack**: a `Dockerfile` (its first `EXPOSE` is the port, default
   8080), `package.json` (port 3000; a Vite front end with a build script
   and no start script becomes a [static site](/guide/builds#static-sites)
   built from `dist`), `go.mod` (8080), `requirements.txt` or
   `pyproject.toml` (8000), `Gemfile` (3000), `composer.json` (8080) or a
   bare `index.html` (a static site). Without a Dockerfile the build uses
   Railpack, and the app gets `PORT`. `-port` overrides the port.
2. **A database**: `DATABASE_URL`, `REDIS_URL`, `MONGODB_URL` … in
   `.env.example` (or `.env.sample`, `.env.template`, `.env.dist`), else a
   postgres, mysql, mariadb, mongo, redis or valkey image in a compose file. It
   offers to create one named `db` and link it (`-db KIND` picks one,
   `-db none` skips it).
   The domain: `-domain`, else (when the cluster has an [apps
   domain](/guide/domains#the-apps-domain)) the app's name under it, such
   as `web-production-shop.apps.example.com`, offered as the default;
   `-domain auto` asks for that name explicitly.
3. **The source**: the `origin` remote as an https URL (SSH remotes are
   rewritten) and the current branch. A private repository needs a token
   or a [GitHub](/guide/github) / [GitLab](/guide/gitlab) connection in
   the app's settings. Without a remote (or with `-upload`) the app has
   no repository (`source.upload`) and is built from this directory,
   right away and with every `flotila deploy -dir .`.

It writes `flotila.yaml` ([projects as code](/guide/as-code); `-o` another
file, `-o ''` none) and adds `.flotila/` to `.gitignore`, creates the project
(with that environment) if it is missing, the database and the app,
[links](#link-a-directory) the directory to the app, and prints the domain's URL. An app
that exists already is left alone. `-y` asks nothing: flags, then the
defaults (the directory's name for app and project, `production`).

## Link a directory

`flotila link` remembers in `.flotila/link` (in this directory) which app
it is, so commands run here (and in its subdirectories) need no `-a`:

```sh
flotila link                       # pick the app from a list
flotila link shop/production/web   # or name it
flotila link -p shop -e staging    # only that project and environment's apps to pick from
flotila status                     # App shop/production/web (from .flotila/link), then its instances
flotila unlink
```

The file holds the server's URL, project, environment and app (no token);
signed in to another server, the link is not used (a warning says so).
A command that takes the app from the link or `flotila.yaml` names it on
stderr first. It belongs to
your checkout, not the repository: `flotila init` adds `.flotila/` to
`.gitignore`, `flotila link` suggests it.

## Apps

An app is named `<project>/<environment>/<name>` (or its ID
`<project>--<environment>--<name>`) with `-a`. Without `-a` a command takes
`FLOTILA_APP`, else the directory's [link](#link-a-directory), else the only
app of `./flotila.yaml` (when it has exactly one).

```sh
flotila apps -p shop                       # state, instances, image, domains
flotila apps pause shop/staging/web -suspend-cron   # every service to 0, a maintenance page
flotila apps resume shop/staging/web       # the counts it had when paused
flotila apps scale shop/staging/web -s web -size m   # a size preset's CPU and memory
flotila apps bulk -action redeploy -env shop/staging   # one action on many apps
flotila apps deploy-key shop/staging/web   # git over SSH: the public key, the pinned host key
flotila projects archive shop -reason "contract paused"   # pause everything, read-only
flotila projects unarchive shop            # databases first, then the apps
flotila trash shop                         # deleted apps and databases kept in the trash
flotila trash restore shop/staging/web     # bring one back (domains and ports re-checked)
flotila trash purge shop/staging/cache -data   # remove it for good now, volumes too
export FLOTILA_APP=shop/production/web

flotila status                             # instances: service, state, health, version, node
flotila logs -f                            # every running instance, prefixed
flotila logs                               # nothing runs: the last output of the newest instance
flotila logs -s worker -n 65536            # one service, the last 64 KiB
flotila exec                               # a shell in the first running instance
flotila exec -s worker -i 3f2a9c1d         # a given service or instance (from status)
flotila exec -- node -v                    # one command, its exit status passed on
flotila exec -- cat big.csv > big.csv      # in a pipe or script: no terminal, stderr apart
flotila logs -task otel -f                 # a sidecar or init task of the service
flotila exec -task otel                    # a shell in a running sidecar
flotila exec -reason "INC-142: stuck queue"  # why (a project may require it)
```

A project may ask why, or in a protected environment for an approval, before
`exec`, `cp`, `proxy` and `db query -write`: `-reason "…"` (or
`FLOTILA_REASON`) gives it, and without a grant the command asks for one and
waits until it is approved (`-minutes`, `-no-wait`; see
[Reasons and approvals](/guide/terminal-recording#reasons-and-approvals)).

`flotila logs search` reads [central logs](/guide/logs) instead: lines of
many apps (or, for admins, `-scope platform`) by `-p`, `-e`, `-app`,
`-s`, `-level`, `-q`, `-trace` and `-range`, newest 200 (`-n`) printed
oldest first. `-save NAME [-shared]` keeps the filters as a [saved
search](/guide/logs#saved-searches), `-list` lists them and `-saved NAME`
runs one (other flags change it for that run).

```sh
flotila logs search -p shop -level error -q timeout -range 6h
flotila logs search -saved "Shop errors" -json
```
`apps pause` keeps the job, volumes and backups; see
[Pausing apps](/guide/pausing).
`apps deploy-key` prints an SSH repository's deploy key to add to the git
host and the host key pinned at the first fetch; `-rotate` makes a new key,
`-pin` pins the host's current key again; see
[Git over SSH](/guide/builds#git-over-ssh).
`apps scale -size NAME` sets a [size preset](/guide/concepts#size-presets)'s
CPU and memory on the services (`-s` one; `-count N` too), `-list` shows
the sizes with their monthly cost and how many fit the quota.
`apps bulk -action A` runs redeploy, restart (in place), pause, resume,
scale (`-count SVC=N`), env-set (`-set K=V`) or env-unset (`-unset K`) on
the apps given and/or every app of `-env PROJECT/ENV` (at most 50), each
as its own request; see [Bulk actions](/guide/bulk-actions).

`exec` is a real terminal (resizes with the window); piped input works
too, and the remote shell's exit code becomes `flotila`'s. When the
session is [recorded](/guide/terminal-recording), `exec` says so first.

`flotila addon exec` does the same in a database's or service's container (the
primary; for admins):

```sh
flotila addon exec shop/production/main            # a shell
flotila addon exec shop/production/main -- df -h   # one command
```

### Create, edit and delete

Apps, add-ons (databases and services) and projects have the same four
commands: `list`, `create`, `edit`, `delete`.

```sh
flotila projects create shop -e production,staging
flotila apps create shop/production/web -image ghcr.io/shop/web:1.4 -port 8080 -domain auto -size s
flotila apps create shop/production/api -repo https://github.com/acme/shop -path api -port 3000   # builds and deploys
flotila addon create shop/production/db -kind postgres -link web   # DATABASE_URL in the app
flotila addon create shop/production/cache -kind redis -backup off  # not backed up
flotila apps create shop/production/worker -f worker.yaml          # everything else: a file

flotila apps edit shop/production/web      # YAML in $VISUAL or $EDITOR (without a name: the linked app)
flotila addon edit shop/production/db
flotila addon scale shop/production/cache  # its size; -memory 512 -max-memory 400mb changes it
flotila projects edit shop                 # settings and environments (adds them, never removes one)

flotila apps list -p shop -json            # also addon list, projects list
flotila apps delete shop/production/web    # shows what depends on it, asks for the name
flotila apps delete shop/staging/web -addons   # with the add-ons only it uses
```

A new add-on is backed up every day at 03:00 UTC and the backups are kept for
14 days, as in the UI; `-backup "30 1 * * *"` sets another time, `-backup off`
none. A file (`-f`) says it itself.

`edit` opens the record as [`flotila export`](/guide/as-code) writes it,
prints the plan, asks (`-yes` does not) and saves only that record. An
unchanged file does nothing. When the server refuses the file, or someone
else changed the record meanwhile, the file opens again with the reason on
top. Close it unchanged to give up: the command then says where the file is.

Env values never leave the server: `KEY: null` keeps the stored value, a
text replaces it and a removed line removes the variable. Other fields taken
out of the file are cleared or go back to their default. Apps of preview
environments cannot be edited this way.

`create` never changes something that exists. The file of `-f` (`-` for
stdin) has the shape `edit` shows, with `${NAME}` read from the environment
as in `flotila apply`. `-link` names the variable after the add-on
(`DB2_DATABASE_URL`) when the app has the usual one already.

`delete` moves an app or add-on to the [trash](/guide/trash); `flotila trash
purge` removes it for good. A project must be empty first. Roles, approvals,
freezes and policies apply to all of them as in the UI.

### What an image says

`flotila image inspect IMAGE` prints an image's config as the cluster reads
it from the registry: digest, platform, size, user, ports, volumes,
entrypoint and command, env names and what an app would take from it
([details](/guide/concepts#what-the-image-says)). `-json` prints the whole
answer, `-p PROJECT` is needed for images of the build registry.

### Security checklist

`flotila security [APP]` prints the app's [security checklist](/guide/security-checklist):
score and grade, each check of the image and of every service with what
was found, and what to do. `-fix` applies the fixes that are safe as is
(no-new-privileges, the security headers preset) as one PATCH, so
approvals, freezes and policies apply. `flotila security -p PROJECT [-e ENV]`
lists the project's apps by score, lowest first; `-json` prints the answer.

### Activity

`flotila activity [APP]` prints the app's [timeline](/guide/ui#activity),
newest first and grouped by day: deploys with who, the commit or image
and the settings that changed, rollbacks, builds, env changes (key names
only), scaling, pauses, restarts, alerts, incidents, approvals, failed cron
runs and notes edits. `-kinds deploy,env` keeps some kinds, `-n` sets how
many (default 50), `-before CURSOR` continues where the last page ended
(the command prints it) and `-json` prints the answer.

### Events

`flotila events` prints the [event log](/guide/events), newest first:
`-p PROJECT`, `-type audit,deploy_failed`, `-name ID` (one app or
database) and `-field PATH` (writes that changed a setting whose path
contains it) filter, `-n` sets how many (default 50), `-before SEQ` pages
back and `-json` prints the answer. `-diff` prints what each write
changed ([change sets](/guide/events#what-changed-in-each-write); secret
values only as changed).

### Share links

`flotila share` makes a [share link](/guide/ui#share-links) and prints it
(once):

```sh
flotila share logs -a shop/prod/web -level error -range 6h   # an app's error lines
flotila share logs -p shop -q timeout -limit 1000            # a whole project
flotila share trace 4bf92f3577b34da6a3ce929d0e0e4736 -p shop
flotila share deploy -a shop/prod/web -to 42                 # deploy #42 against #41
flotila share error 0123456789abcdef -a shop/prod/web
flotila share list [-p shop]                                 # yours, or the project's (admin)
flotila share revoke 5a1e0c9d3b7f
```

`-expires` sets how long it works (`1h` to `7d`, default `24h`), `-title`
the page's heading, `-public` makes it open without a sign-in (only while
an admin allows public links), `-json` prints the answer.

### Terminal UI

`flotila ui` shows your projects and environments with their apps and
add-ons live in the terminal, and works on the selected one by a key.
`-p shop -e production` starts with that project and environment.

```text
 flotila  admin.example.com  jana (deployer)                   ! 1 alert firing
 shop / production                                             updated 12:03:04
────────────────────────────────────────────────────────────────────────────────
  PROJECTS        │  NAME                STATE        INST    CPU MHz    MEM MB
  All projects   5│▸ api                 ● running     1/1     60/200   128/256
  blog           1│  web                 ◐ degraded    3/4    135/800  390/1024
    production   1│  main postgres       ● running     1/1     40/200   180/256
  shop           4│
▸   production   3│
    staging      1│
                  │
────────────────────────────────────────────────────────────────────────────────
 ↵ show  l logs  s shell  d deploy  r rollback  o open  / find  ? help  q quit
```

| Key | |
| --- | --- |
| `↑` `↓` or `k` `j`, PgUp, PgDn, Home, End | move or scroll |
| `tab`, `←` `→` | switch between the projects and the apps |
| `enter` | show a project or environment; an app's services, instances, last deploys and firing alerts |
| `a` | list every firing alert (cluster admins) |
| `l` | logs of the running instances, or of the instance selected on the details; `/` shows only lines with a text, `G` follows again |
| `s` | a shell in the first running instance, or the selected one; the list is back when it ends |
| `d` | deploy: build a git app, redeploy any other |
| `r` | roll back to the previous build or image, as [`flotila rollback`](#deploy-and-roll-back) does |
| `o` | open it in the browser |
| `/` | filter the list by name, kind or state; `esc` clears the filter |
| `?` | all keys |
| `q`, `esc` | back; `q` quits from the list, Ctrl-C from anywhere |

Deploy and rollback ask first and name the app, the environment and what is
deployed. They go
on on the server when you quit. What the server answers is shown as it
comes: a missing role, a [freeze](/guide/freezes), a change that waits
for an [approval](/guide/approvals); a shell asks for a reason where the
project [requires one](/guide/terminal-recording#reasons-and-approvals).

The state refreshes every 3 seconds, and every 15 when you press no key
for two minutes or read logs. While the server does not answer, the last
data stays with the mark *stale since*. The number of firing alerts is
for cluster admins. The log page keeps the last 5000 lines. It needs a
terminal of at least 60x12, uses the terminal's own colours and none with
`NO_COLOR`.

### Live usage (top)

`flotila top` shows a table of services and databases that redraws every
two seconds: instances running of desired, CPU (MHz) and memory used now
against what they reserve (with the extra a [`memory_max_mb`](/guide/concepts#memory-above-the-reservation)
allows after `+`), restarts of the current instances and the state. The
first line sums it up. One API request per refresh
([`GET /api/usage`](/reference/api)), scoped to the projects you see.

```sh
flotila top                                # every project you can see, busiest CPU first
flotila top -p shop -e production -sort mem
flotila top -sort restarts -n 10s          # -n: a duration or seconds (at least 500ms)
flotila top -once                          # print one table and exit (also when piped)
flotila top -p shop -json                  # the rows as JSON, for scripts
```

`-sort` is `cpu` (the default), `mem`, `restarts` or `name`. Lines are cut
to the terminal's width; Ctrl-C quits and shows the cursor again. CPU and
memory used come from the metrics (Components → Autoscaler and metrics);
without them those columns show `-` and the table says why. The project
page's **Live usage** card shows the same rows.

### Overviews

Tables of what the UI shows, for a quick look from the terminal. Each
takes `-json` for scripts (the API's fields).

```sh
flotila deploys -a shop/prod/web           # the last 30 deploys: when, who, image, commit, changes
flotila domains -p shop                    # domains, their app and certificate
flotila checks -p shop                     # uptime checks, their state and uptime
flotila checks pause shop/homepage         # or: resume, run (checks now), delete
flotila rollouts                           # rollouts and how far they are; ID for the apps
flotila rollouts pause 20270101-081921     # or: resume, abort
flotila watches check nightly -dry-run     # image watches: new tags now
flotila alerts                             # firing alerts and silences (cluster admins)
flotila alerts rules                       # the rules in force
flotila alerts silence memory_high -for 2h -reason "load test"
flotila alerts silence shop/prod/web       # one firing alert, for an hour
flotila alerts unsilence 5f0e2a91
flotila incidents                          # open on-call incidents
flotila incidents ack shop--inc-1a2b3c4d   # or: resolve
flotila costs -p shop                      # reserved and used per app and add-on, cost a month
flotila metrics -a shop/prod/web -range 24h
```

- `deploys` marks the running deploy as current. For why one failed, see
  `flotila activity` or `flotila doctor -a APP`.
- `domains` shows certificate states to cluster admins only; without `-p`
  they also see domains that belong to no app (redirects, status pages).
- `incidents ack` and `resolve` need the deployer role in the project, and
  the `admin` scope when the API token is limited to scopes.
- `costs` needs the cluster's [prices](/guide/costs) for amounts; without
  them it prints CPU and memory only.
- `metrics` (ranges `1h`, `6h`, `24h`, `7d`, `15d`) prints the value now,
  the average and the maximum per service, on a terminal with a sparkline.
  It needs the [metrics history](/guide/ui#metrics-history); requests,
  errors and latency are there for services with a domain.

### Copying files

`flotila cp SRC DST` copies files to or from a running instance. One side
is in the container, the other is local:

```sh
flotila cp shop/production/web:/app/logs ./logs        # a directory out
flotila cp ./config.json shop/production/web:/app/     # a file into /app/
flotila cp ./seed shop/production/web/worker:/tmp/seed # another service, a new name
flotila cp shop/production/web:3f2a9c1d:/tmp/dump.sql . # one instance (from status)
flotila cp db:shop/production/pg:/var/log/pg.log .     # a database (admins)
flotila cp shop/production/web:/etc - | tar -tv        # the tar stream on stdout
tar -c data | flotila cp - shop/production/web:/srv    # a tar stream from stdin
```

The container side is `[db:]project/environment/name[/service][:instance]:/path`:
`db:` for a database (its primary), `/service` for a service other than the
first, `:instance` for one instance (at least 8 characters of its ID; by
default any running one). The path is absolute.

- **Out of the container**: when the local destination is an existing
  directory, the file or directory goes into it under its own name;
  otherwise it is created with the destination's name.
- **Into the container**: when the remote path is an existing directory or
  ends with `/`, the local file or directory goes into it (the directory is
  created when missing); otherwise it lands under the remote path's name.
  Files belong to the user the container runs as.
- Directories, file modes, modification times and symlinks are kept.
  Nothing from the container is written outside the local destination:
  absolute names, `..` and entries through a symlink of the archive
  (compared without case, as on macOS) are refused (the same rules apply
  on the server to what you upload), and nothing is written through a
  symlink that leads out of the destination, one already there included.
- `-max` (default `1G`) stops a copy that gets larger; `-q` hides the
  progress line on stderr; `-task NAME` copies in a
  [sidecar](/guide/sidecars) of the service instead of the app's task.
- The image needs a shell and `tar` (busybox, alpine and debian based ones
  have them; a distroless image answers "tar not found in the container").

Copies need the same role as `exec` (deployer for apps, admin for
databases). Each one is [recorded](/guide/terminal-recording): a
`file_copy` event with who, where, which path and how many bytes (never the
content), and in a project that requires recording, copies are refused
while recording is not possible. The terminal in the UI has a **Files**
button for the same: download a path as a `.tar`, upload files into a
directory.

## Shell completion

`flotila completion bash|zsh|fish` prints a completion script for the
commands, subcommands and flags, and for app, database, project and
environment names where a command takes one (`-a`, `db dump`, `-p`,
`proxy`…). Install it once:

```sh
# bash (~/.bashrc)
source <(flotila completion bash)
# zsh (~/.zshrc, after compinit)
source <(flotila completion zsh)
# fish
flotila completion fish > ~/.config/fish/completions/flotila.fish
```

The names come from the API with the signed-in server and token (as
`flotila login` stored them, or `FLOTILA_URL` and `FLOTILA_TOKEN`), so you
see only what your token can see. Each list is cached for a minute in your
cache directory (`~/.cache/flotila` on Linux). Without a server, or when
the API does not answer within a few seconds, names are simply not
completed; errors are never printed into the command line.

## Open in the browser

```sh
flotila open                       # the UI's overview
flotila open shop/prod/web         # the app's page (its performance charts)
flotila open shop/prod/web -logs   # the Logs tab; -deploys, -activity: those tabs
flotila open -site                 # https:// and the app's first domain (FLOTILA_APP)
flotila open shop/prod/web -print  # print the URL instead
flotila open shop.example.com      # a search term: the page of what it names
flotila open checkout -logs        # the Logs tab of the app the term names
```

The app is the argument, `-a`, or `FLOTILA_APP`. An argument that is not
an app ID (`project/environment/name`) is a search term
([`GET /api/search`](/guide/ui#search-and-command-palette)): the only
result, or the only exact match (an app before other types), is opened:
a project, environment, database, domain (its app), status page, check
and so on. With `-logs`, `-deploys`, `-activity`, `-metrics` or `-site` only apps
count. When several match, the command lists them and opens nothing. The browser is started
with `xdg-open` (Linux), `open` (macOS) or `rundll32` (Windows); when that
fails the URL is printed. `-metrics` opens the app's Metrics tab.

## Version

`flotila version` prints the CLI's release and, when signed in, the
control plane's. `-check` adds the result of the control plane's daily
[update check](/guide/upgrading#what-s-new-and-the-update-check): each
newer release with its Breaking / action needed text; it exits 1 when one
is out. `-json` prints JSON.

## Upgrading the CLI

`flotila upgrade` (or `flotila self-update`) replaces the running binary
with the release the control plane you are signed in to runs (`GET
/api/system` answers it as `cli.recommended`). `-version v0.55.0` installs
that release instead, `-latest` the newest GitHub release (no sign-in
needed). `-check` only prints the CLI's release and the target and exits 1
when they differ.

```sh
flotila upgrade            # the control plane's release
flotila upgrade -latest    # the newest release on GitHub
flotila upgrade -check     # report only
```

It downloads the release's `flotila_<version>_<os>_<arch>.tar.gz` and
`SHA256SUMS` from GitHub over HTTPS only (redirects to any other host are
refused, sizes are capped), checks the archive's SHA-256 against
`SHA256SUMS`, writes the new binary next to the old one, runs its
`version` and only then renames it over the old one, so a failed or
interrupted upgrade leaves the old binary as it was. Releases are built
for Linux and macOS (amd64, arm64); the checksums are not signed yet, so
the check catches a broken or truncated download, not a compromised
release. When the binary's directory is not
writable (`/usr/local/bin`), run it with `sudo` or reinstall with the
install script. It does not go below the CLI's own release unless
`-force` is given. `-base-url` reads the releases from a mirror with the
same layout (`BASE/latest`, `BASE/download/<version>/<file>`) over https
(plain http only on localhost); downloads may then also come from the
mirror's host, and its `SHA256SUMS` is trusted like GitHub's.

Once a day, any command signed in to a control plane on a newer minor
release than the CLI prints one line on stderr suggesting `flotila
upgrade` (a stamp in the user's cache directory);
`FLOTILA_NO_UPDATE_CHECK=1` turns that off.

## Doctor

`flotila doctor` (admins) prints the [platform health
checks](/guide/cluster#health-checks) with a fix for each problem and
exits 0 when all pass, 1 with warnings, 2 with failures, so a cron job or
CI can run it. `-q` prints only what is not ok, `-json` the report.

`flotila doctor -a APP` [diagnoses one app](/guide/troubleshooting#diagnose-an-app)
instead: its instances, last deploy, health, memory, CPU, edge, traffic,
databases, env references, volumes, alerts, image, freezes and error logs,
each with what to do. It exits 1 when a check fails, else 0, and takes
`-q` and `-json` too; `-a .` is the [linked](#link-a-directory) app.

## Scripts: JSON and exit codes {#scripts}

`-json` works on every command that shows or changes something. It prints
exactly one JSON document on stdout with the API's own fields; progress,
warnings and questions go to stderr:

```sh
flotila apps -p shop -json | jq -r '.[].id'
flotila deploy -a shop/prod/web -image shop:42 -wait -json | jq -r .eval_id
flotila logs -a shop/prod/web -f -json     # one object per line
```

- `logs -json` prints an object per line of output: `service`, `instance`
  (or `run` with `-run`), `task` when one was asked for, and `line`.
- An answer without a body (most deletes) is `{"ok": true}`.
- `run -json` prints the run's record and moves the command's output to
  stderr. `addon dump -json` adds the `file` it wrote.
- Commands that are a session, a file or a local step (`exec`, `ui`, `cp`,
  `proxy`, `dev`, `login`, `import`, …) have no `-json`; `flotila api`
  prints the API's answer anyway.
- `-json` does not answer questions: add `-yes` where a command has it.

| Exit code | Meaning |
| --- | --- |
| 0 | done |
| 1 | failed, also when only some of the changes of a bulk action or an apply failed |
| 2 | wrong usage: an unknown command or flag, a missing argument |
| 3 | nothing failed, but the change waits for an [approval](/guide/approvals) (a protected environment, or the [two-person rule](/guide/hardening#two-person-rule)); with `-json` the answer with the approval's ID is on stdout |

`run`, `dev` and `exec` exit with their command's own status, and
[`doctor`](#doctor) with 1 for warnings and 2 for failures.

The CLI prints no colours, except in [`flotila ui`](#terminal-ui), where
`NO_COLOR` turns them off; `flotila top` redraws only on a terminal.

## Calling the API

`flotila api` calls any [API route](/reference/api) with the server and token
the CLI already has, for what has no command of its own and for scripts:

```sh
flotila api -list webhooks                           # routes: method, path, summary
flotila api /api/apps                                # GET
flotila api /api/apps/shop--production--web/restart -d '{}'  # a body: POST
flotila api PATCH /api/apps/shop--production--web -d @patch.json -H 'If-Match: "<etag>"'
generate-spec | flotila api PUT /api/apps/shop--production--web -d -
```

The answer's body goes to stdout as it is (JSON is indented on a terminal);
`-i` prints the status and headers before it. An answer other than 2xx goes
to stderr and the command exits 1. A write held for an approval (HTTP
202) exits [3](#scripts). Only paths under `/api/` of the
configured server are accepted and redirects are not followed, so the token
never goes to another host.

## Proxy

`flotila proxy` opens a local port that tunnels to a database or an app's
service through the control plane, so `psql`, a GUI client or a debugger
reaches it without a port exposed to the internet:

```sh
flotila proxy shop/production/db           # postgres on 127.0.0.1:5432
psql "postgres://app:…@127.0.0.1:5432/app" # credentials: the database page
flotila proxy shop/production/db -p 15432  # another local port
flotila proxy shop/production/db -pool     # the connection pooler (6432)
flotila proxy shop/production/db -member 1 # a replica instead of the primary
flotila proxy shop/production/jobs -management  # a rabbitmq service's management UI (15672)
flotila proxy shop/production/vectors -grpc      # a qdrant service's gRPC API (6334; REST: 6333)
flotila proxy shop/production/olap -native       # a clickhouse service's native protocol (9000; HTTP: 8123)
flotila proxy shop/production/events       # a redpanda broker on 127.0.0.1:9092 (always 9092)
flotila proxy shop/production/web/api      # an app's service (8080 locally)
```

The local port is the usual one for the database kind (5432, 3306, 27017,
6379, …; 8080 for an app), or a free one when that one is taken: the
command prints it. `-p 0` always picks a free one. Each local connection
is its own websocket to flotila, which connects to the instance's address
in the cluster; an HA database goes to its primary. It needs the deployer
role in the project (as the credentials do), every tunnel is in the audit
log, and a tunnel closes after 30 minutes without traffic.

## Variables

```sh
flotila env                                # names only: values are write-only
flotila env set DATABASE_POOL=10 FEATURE_X=on
flotila env unset FEATURE_X
```

Each change deploys the app (as a PATCH in the UI would). `env set` and
`env unset` read the app first and send its ETag as `If-Match`: when
somebody saves the app in that moment, nothing is changed and the command
says so (HTTP 412); run it again.

`-dry-run` changes nothing and prints what the change would do: settings
and env keys that change (never values), whether instances restart, policy
warnings, and an approval or freeze in the way
([review before saving](/guide/ui#review-before-saving)):

```sh
flotila env set -dry-run LOG_LEVEL=debug
# Dry run: nothing was changed.
#   env: ~LOG_LEVEL
# Deploy: instances restart: web (2)
```

A service's own variables ([per-service env](/guide/env#per-service-env),
over the app's for that service only) take `-s SERVICE`; without it,
`flotila env` also lists them as `KEY (service worker)`:

```sh
flotila env set -s worker QUEUE=critical
flotila env unset -s worker QUEUE
flotila env -s worker                      # that service's names
```

```sh
flotila env history                        # v3  2026-12-19 10:02  eva  +SMTP_URL ~SECRET_KEY_BASE
flotila env rollback 2                     # the variables of v2 again, deployed
```

Every change of an app's variables is a version in its
[env history](/guide/env#history): who, when, which keys (never values).
`rollback` puts a version back as one more change.

```sh
flotila env stale -p shop                  # keys older than the project's secrets policy
flotila env stale -p shop -all             # every secret key with its age
flotila env stale -a shop/production/web   # when each of an app's keys last changed
flotila env rotate -schedule -p shop       # what the scheduled rotation rotates and when
```

[Stale secrets](/guide/env#stale-secrets): key names and ages (`>=` when
estimated), never values; `-json` prints the API's answer.

Import a `.env` file (or `-` for stdin) as one change: it prints each key
with `+` (new), `~` (changed) or `=` (unchanged) and its line, errors by
line (nothing is changed while there are any), then sets the variables.
Keys the file lacks are kept unless `-replace`:

```sh
flotila env import .env -dry-run           # + NEW_KEY  line 4 / ~ SECRET_KEY_BASE  line 2
flotila env import .env [-replace]
cat prod.env | flotila env import -g shop/mail -
flotila env import -s worker worker.env    # into a service's own variables
```

Environments of a project (admin): copy one, with a lifetime for demos and
QA ([ephemeral environments](/guide/concepts#ephemeral-environments)):

```sh
flotila env create shop qa-42 -from staging -ttl 8h [-data previews]
flotila env extend shop qa-42 -ttl 1d
flotila env keep shop qa-42
flotila env delete shop qa-42 [-purge] [-yes]   # shows what goes first and asks
```

[Environment schedules](/guide/pausing#environment-schedules) pause and
resume a whole environment on cron (setting one needs the project's admin,
`-now` a deployer):

```sh
flotila env schedule shop                  # every schedule of the project, the next change
flotila env schedule shop staging -pause "0 20 * * 1-5" -resume "0 7 * * 1-5" \
    -tz Europe/Bratislava [-exclude docs,status] [-suspend-cron]
flotila env schedule shop staging -now resume   # until the next entry
flotila env schedule shop staging -delete
```

Compare two environments of a project and promote apps from one to the
other ([Compare and promote](/guide/promote)); `-p` defaults to the project
of `FLOTILA_APP`:

```sh
flotila env diff -p shop staging production    # apps and databases by name; env keys, never values
flotila env matrix -p shop web                  # one app's keys across environments: set, missing, equal values
flotila env matrix copy -from staging -to production web API_KEY   # the value copied on the server
flotila promote -p shop staging production web -dry-run
flotila promote -p shop staging production [APP...] [-resources] [-env keys|values] [-no-image]
```

A project's [release pipeline](/guide/promote#release-pipelines): each app
in each stage, soaking, held and why, or waiting for an approval:

```sh
flotila pipeline status -p shop [-json]
```

Clone one app into another environment or project
([Clone an app](/guide/promote#clone-an-app)): domains only with
`-domain`, env values only for the source project's admin (`-no-values`
for keys only), links to databases of the same name in the target:

```sh
flotila apps clone [-a] shop/production/web shop/staging[/NAME] [-domain web=x.example.com]... [-values|-no-values] [-suspend-cron]
```

`-g` works on an [env group](/guide/env) instead of an app:
`project/name` for a project-wide group, `project/environment/name` for an
environment's own. `set` creates the group when there is none; the apps
whose variables change are redeployed as one rollout.

```sh
flotila env -g shop/mail
flotila env set -g shop/mail SMTP_PASSWORD=…
flotila env unset -g shop/staging/mail SMTP_HOST
```

## One-off commands

```sh
flotila run -- bin/rails console           # interactive when stdin is a terminal
flotila run -- bin/rails db:seed           # output and exit code come back
flotila run -- 'echo $DATABASE_URL | cut -c1-12'   # one argument with shell syntax: sh -c
flotila run -d -- bin/rake reindex          # start it, print its ID
flotila logs -run 5f0e2a91 -f               # its output
```

A run is a new container with the app's image, env and databases (see
[one-off runs](/guide/concepts#one-off-runs)); `-i=false` runs a command
without a terminal even from one, `-timeout 6h` lets it run longer (default
1h, at most 24h). Ctrl-C stops the run.

## Deploy and roll back

```sh
flotila deploy -image ghcr.io/acme/web:1.5.0 -wait   # an image app
flotila deploy                                       # ... the same image again (new instances)
flotila deploy -wait                                 # a git app: build its branch
flotila deploy -ref v1.5.0                           # ... or a tag or commit
flotila deploy -no-cache                             # ... every step again, without the build cache
flotila deploy -dir . -wait                          # ... or this directory as it is
flotila deploy -dir . -watch                         # ... and again after every change
flotila rollback                                     # the previous build or image
flotila rollback 20261210-141501-ab12                # or a given build of a git app
flotila undo                                         # undo the last change (-dry-run: show it)
flotila builds                                       # the builds, failed ones with why
flotila builds 20261210-141501-ab12                  # why that build failed: hint, matching log lines
flotila builds findings                              # the newest build's secret scan: file, line, rule, hash
```

`-dir` builds a local directory without a commit or push, with the app's
builder and its settings (see [Git builds](/guide/builds#from-a-local-directory)).

### Watch mode

`flotila deploy -dir . -watch` deploys the directory, then keeps watching
it and deploys again whenever a file changes:

```text
Watching . for changes (Ctrl-C to stop)…
14:02:11 #1: 38 files (0.2 MiB) → build 20261226-140211-ab12 ...... built → rollout .... version 7 is live (41s)
Watching for changes…
14:05:40 #2: 38 files (0.2 MiB) → build 20261226-140540-cd34 ... failed (12s)
build 20261226-140540-cd34 failed (its log: …)
  why: …
```

- It looks at the files the upload takes (the same list: git's view with
  `.gitignore`, `.dockerignore`, `.flotilaignore`, never `.git`) every half
  second, by size, modification time and mode; no file system events, no
  extra tools. Leave large folders the build does not need (`node_modules`)
  out with `.gitignore` or `.flotilaignore`, so each look stays cheap.
- A round starts once the files have not changed for `-debounce` (default
  `2s`), and prints one line: the upload, the build's progress and the
  deploy's result. Rounds never overlap: what changes while one runs is
  built after it, once, from the newest state (states in between are
  skipped).
- A failed build or deployment prints [why](/guide/builds#when-a-build-fails)
  and watching goes on; the next change tries again. An upload that got no
  answer, a server error or a rate limit is tried again after 10 seconds;
  a [freeze](/guide/freezes) or a source over the size limit waits for the
  next change. A refused upload (the role, an app that cannot take
  uploads, a change held for approval) ends watching.
- Ctrl-C stops after the running round (a second Ctrl-C quits at once);
  `-once-healthy` exits after the first healthy deploy (in a script: deploy,
  then run tests against it).
- Only for apps that build from uploads (`source.upload`, or a git app
  you may upload to as a deployer). A [protected environment](/guide/approvals)
  is refused: its changes wait for approvals, which does not fit deploying
  every save. Each round is a normal upload and build, so it counts
  against the [API rate limits](/guide/sign-in#rate-limits) like any other.

`-wait` follows the build, the [release command](/guide/concepts#release-command)
and the deployment, and fails when one of them fails; a failed deployment
prints [why](/guide/concepts#why-a-deploy-failed), a hint and the last log
lines of the failing instance; a failed build prints
[why it failed](/guide/builds#when-a-build-fails), a hint and the log lines
that matched.

`rollback` of a git app deploys the newest successful build before the
running one, or the build you name. An app that runs an image goes back to
the image of its newest earlier deploy with another one (`flotila deploys`
lists them) and prints which; its other settings stay as they are now. An app that
[follows another app's builds](/guide/builds#apps-that-deploy-another-app-s-builds) is refused: roll that app back.
`undo` puts back what the app's last change replaced (settings, env, scale,
image, a pause) unless the app changed since; see
[Undo the last change](/guide/concepts#undo-the-last-change).

Later, at a time ([scheduled deploys](/guide/scheduled-deploys)):

```sh
flotila deploy -image ghcr.io/acme/web:1.5.0 -at 2026-12-24T02:00:00Z -note "after the sale"
flotila deploy -at 2h                                # a redeploy two hours from now
flotila deploy -scheduled                            # the app's scheduled deploys
flotila deploy -cancel 3fa9c1e2                      # cancel one
```

`-at` takes an RFC 3339 time, a local `2026-12-24 02:00` or a duration
from now.

With a [canary or blue-green](/guide/canary) service, `-wait` returns
once the new instances are healthy and wait for promotion:

```sh
flotila canary               # the version waiting for promotion, per service
flotila canary weight 25     # 25 % of the web service's traffic to it (-s for another service)
flotila canary promote       # it becomes the version
flotila canary abort         # it goes; the previous version and settings stay
```

```sh
flotila release              # the release command's last run
flotila release retry        # run it again after fixing the cause
```

## Cron jobs

```sh
flotila cron -a shop/prod/web                      # entries: schedule, next run, last run, alert bounds
flotila cron -a shop/prod/web runs cleanup         # 30 days of runs: status, exit code, duration
flotila cron -a shop/prod/web runs cleanup -status failed -log   # failed ones with their last lines
flotila cron -a shop/prod/web run cleanup          # start a run now (deployer)
```

`runs` takes `-n` (default 20, at most 150) and `-json` (the API's answer);
see [run history](/guide/cron#run-history).

## Deploy hooks

```sh
flotila hooks -a shop/prod/web                 # the app's deploy hooks and their last call
flotila hooks -a shop/prod/web create ci       # prints the URL once
flotila hooks -a shop/prod/web create ghcr -tags 'v*' -secret   # a registry webhook: release tags, signed
flotila hooks -a shop/prod/web delete ci
```

A deploy hook is a secret URL that deploys the app when POSTed to, or
when a registry calls it after a push; see
[deploys from CI](/guide/ci#deploy-hooks) and
[registry webhooks](/guide/ci#registry-webhooks). `-tags` takes
comma-separated globs a deployed tag must match; `-secret` generates a
signing secret, printed once.

## Lockdown

```sh
flotila lockdown on -reason "INC-42: token leaked" [-scope shop] [-allow alice/3f9c2a1b] [-allow ci:shop/deploy] [-revoke-sessions] [-revoke-tokens]
flotila lockdown status [-json]
flotila lockdown off
```

Stops every change but cluster admins' while you investigate a suspected
compromise; see [lockdown](/guide/hardening#lockdown). During one, an
admin's `flotila exec`, `cp` and `proxy` need `-reason` (`db connect`: `-m`).

## Announcements

```sh
flotila announcements [-all] [-json]
```

The [announcements](/guide/ui#announcements) shown to you now; `-all` also
the ones you dismissed (cluster admins: every one, scheduled and ended
too). Other commands check at most once an hour per server and account
and print on stderr the ones not shown yet (again after a day);
`FLOTILA_NO_ANNOUNCEMENTS=1` turns that off.

## API tokens

```sh
flotila tokens                                  # your tokens: last used, expiry, limits
flotila tokens create "CI: shop" -expires 90d -projects shop -role deployer
                                                # prints the token once (stdout)
flotila tokens create deploy-bot -allow-ip 203.0.113.0/24,2001:db8::/32
                                                # usable only from these addresses
flotila tokens create ci-deploy -scope deploy,logs   # only deploys and logs (+ read)
flotila tokens allow 3f9a1c2e04 -allow-ip 198.51.100.7   # change the allowlist
flotila tokens allow 3f9a1c2e04                 # usable from anywhere again
flotila tokens revoke 3f9a1c2e04
flotila tokens -u github-ci                     # a user's tokens (admin; also create/revoke)
flotila tokens unused -days 60                  # every user's tokens idle 60 days (admin)
```

`-expires` is required when the cluster sets a maximum lifetime; see
[token expiry](/guide/sign-in#token-expiry). `-allow-ip`: see
[IP allowlists](/guide/sign-in#token-ip-allowlists).

## Users and teams

```sh
flotila users                                   # accounts, roles, teams, second factor (admin)
flotila users role ann deployer                 # the account role
flotila users disable bob                       # no sign-in, no tokens; enable takes it back
flotila users delete bob
flotila teams                                   # teams, members and the roles they give (admin)
flotila teams add shop-devs ann bob             # makes the team when there is none
flotila teams role shop-devs shop deployer      # a role in one project; none takes it away
flotila teams remove shop-devs bob
flotila teams delete shop-devs
```

New people join with an invite (below). Members of a team that comes from an
identity provider are set there.

## Invites

```sh
flotila invites                                 # pending and expired invites (admin)
flotila invites create viewer -email jana@example.com -projects shop -expires 3d
                                                # prints the single-use link once (stdout)
flotila invites create deployer -bind blog=admin -teams shop-devs -2fa
flotila invites revoke 4f1c9a0b2e3d
```

The invitee opens the link and picks a username and password, or signs in
with single sign-on; see [invites](/guide/sign-in#invites).

## A new cluster

```sh
flotila cluster create root@203.0.113.7         # one server
flotila cluster create root@203.0.113.7 root@203.0.113.8 root@203.0.113.9 \
  -domain admin.example.com -email ops@example.com
```

Runs [bootstrap.sh](/guide/install) on each fresh server over SSH; see
[several servers from your computer](/guide/install#from-your-computer).

## Nodes

```sh
flotila nodes         # state, roles, pool, reserved CPU and memory, Nomad's version (admin)
flotila nodes -json
flotila nodes add                                 # the command that joins your own machine
flotila nodes add -cloud hetzner                  # sizes and prices in a cloud account
flotila nodes add -cloud hetzner -type cpx22      # make a server there; it joins by itself
flotila nodes drain flotila-node-3fa91c           # move its instances away; resume ends it
flotila nodes remove flotila-node-3fa91c          # drained: with the server flotila made for it
```

`-pool` and `-edge` choose the node pool and run the edge on the new node. See
[Add a node](/guide/cluster#add-a-node).

## Node maintenance

```sh
flotila nodes maintenance                       # windows: scheduled, active, past (admin)
flotila nodes maintenance add fsn1-2 -duration 2h -start 2026-12-24T02:00:00Z -reason "kernel update"
flotila nodes maintenance add fsn1-3 -duration 90m -start +30m -deadline 30m
flotila nodes maintenance add fsn1-1 -duration 1h -force   # now, even with no other node
flotila nodes maintenance end nm-3c1f9a20b4e1   # end an active window now
flotila nodes maintenance cancel nm-81d0aa52c7f3
```

`NODE` is a node's name, ID or ID prefix. See
[scheduled maintenance](/guide/cluster#scheduled-maintenance).

## Node meta

```sh
flotila nodes meta fsn1-2                        # keys, values, config or API (admin)
flotila nodes meta fsn1-2 zone=fsn1-dc14 rack=r12
flotila nodes meta fsn1-2 rack-                  # remove a key
flotila nodes meta fsn1-2 flotila_public_ip=203.0.113.12 -yes   # reserved keys need -yes
flotila nodes meta fsn1-2 -json
```

`key=value` sets a key, `key-` removes it; one call makes one change.
See [node meta](/guide/cluster#node-meta).

## Maintenance

```sh
flotila maintenance on -m "Back at 14:00."            # every service with a domain
flotila maintenance on -s admin -allow 203.0.113.0/24 # one service; this office still gets in
flotila maintenance                                   # which services are in maintenance
flotila maintenance off
```

The edge answers with a maintenance page (503) instead of the app; the
instances keep running and are not restarted. Without `-m` the message set
before stays (or a generic one). See
[maintenance and error pages](/guide/edge#maintenance-and-error-pages).

## Database upgrades

```sh
flotila addon upgrade shop/production/main 18-alpine            # into main-18; follows it until checked
flotila addon upgrade shop/production/main 18-alpine -switch    # and moves the apps over
flotila addon upgrade shop/production/main 8.4 -name main-new -nowait
```

A new database with the new major version is filled from the old one
(backup first, dump and restore, row counts compared); the old one stays.
See [Major version upgrades](/guide/database-replicas#major-version-upgrades).

## Database dumps

```sh
flotila addon dump shop/production/main                        # the live database
flotila addon dump shop/production/main -backup latest -o main.dump
flotila addon dump shop/production/main -o - | gunzip | less   # mysql/mariadb SQL to stdout
flotila addon dump shop/production/main -database blog         # an app's own database inside the add-on
flotila addon dump shop/production/main -unmasked              # without the masking rules (admins)
```

Starts a dump, waits until its file is ready and downloads it through a
short-lived link. An existing file is not overwritten. A database with
masking rules dumps masked unless `-unmasked` (the project's admins);
`-masked` asks for it explicitly. See [Dumps](/guide/database-backups#dumps)
and [Masked dumps](/guide/database-backups#masked-dumps).

## Database schema

```sh
flotila addon schema shop/production/main                   # tables and views, rows, sizes
flotila addon schema shop/production/main -schema billing -q inv
flotila addon schema shop/production/main orders            # columns, indexes, foreign keys
flotila addon schema shop/production/main billing.invoices -json
```

Postgres, MySQL and MariaDB, read from the catalogs. A table is `name`
(Postgres: in `public`) or `schema.name`; the list shows 200 tables
(`-limit` up to 1000). `-database NAME`, here and in `addon query`, looks into
[an app's own database](/guide/database-users#a-database-per-app) inside the
add-on. See [Schema browser](/guide/database-insights#schema-browser).

## SQL console and explain

```sh
flotila addon query shop/production/main "SELECT id, email FROM users LIMIT 5"
flotila addon query shop/production/main -write "UPDATE users SET plan = 'pro' WHERE id = 42"
flotila addon query shop/production/main -explain plan "SELECT * FROM orders WHERE status = 'open'"
flotila addon query shop/production/main -explain analyze - < slow.sql
flotila addon query shop/production/main -list                      # saved and built-in queries
flotila addon query shop/production/main -saved "Largest tables" -p limit=5 -csv > tables.csv
```

Runs one statement in the [SQL console](/guide/database-insights#sql-console):
read-only unless `-write` (the project's admins); `-` reads it from
stdin. `-explain` prints the plan as a tree instead, the most expensive
nodes marked `*`, nodes with a hint `!` and the hints below;
`analyze` runs the statement (rolled back). `-json` prints the API's
answer, `-csv` the rows as CSV. See [Explain](/guide/database-insights#explain).
`-saved NAME` runs a [saved or built-in query](/guide/database-insights#saved-queries)
by name or ID with `-p name=value` for its parameters, with the query's
own write flag.

## Shared storage

```sh
flotila storage                     # state, problems, database servers, volumes (admin)
flotila storage primary storage-2   # before you restart the primary's machine
flotila storage add 10.0.0.32       # prints the command to run on that machine
flotila storage remove storage-1
flotila storage update              # the servers' updates, one server at a time
flotila storage backup              # the metadata, now
flotila storage copy                # the files to the backup bucket, now
```

The command of `add` lets a machine into the cluster: keep it to yourself. Setting
shared storage up and restoring it is on the *Shared storage* page; see
[Shared storage](/guide/shared-storage).

## The backup repository

```sh
flotila backups                 # both repositories, what uses them, the last test (admin)
flotila backups set s3:https://s3.example.com/acme-backups -access-key AKIA1 \
  -secret-key-file key.txt -generate-password -init
flotila backups set -region eu-central-1        # the rest stays as it is
flotila backups set -copy s3:https://s3.other.example/acme-copy -access-key K2 \
  -secret-key-file key2.txt -password-file password2.txt
flotila backups test
```

`set` changes only what is given, then tests the repository and ends with
status 1 when the test fails. The password and the secret key are read from
a file or from `FLOTILA_BACKUP_PASSWORD` and `FLOTILA_BACKUP_SECRET_KEY`. A
generated password is printed once: keep it outside the cluster. More in
[The backup repository](/guide/database-backups#the-backup-repository).

## Backups and pins

```sh
flotila addon backup shop/production/main                  # run the backup now
flotila addon backup shop/production/main -wait            # ... until it ended; status 1 when it failed
flotila addon backup shop/production/main -pin -note "before the v2.4 migration"
flotila addon pin shop/production/main 4f2a91c0 -note "kept for the audit"
flotila addon pin shop/production/main 9c03e1aa -copy      # in the second repository
flotila addon unpin shop/production/main 4f2a91c0          # the project's admins
```

`-pin` pins the backup's snapshots when it ends (in both repositories with
`backup.copy`); `pin` pins a snapshot that exists (an ID or its short ID
from `flotila addon backups` or the Backups tab). Retention keeps pinned snapshots until they are
unpinned. See [Pinned backups](/guide/database-backups#pinned-backups).

`flotila addon backups shop/production/main` lists the snapshots, newest
first, with their short IDs, sizes and pins (`-copy` for the second
repository).

## Restoring a backup

```sh
flotila addon restore shop/staging/main latest -all               # the whole database, asks first
flotila addon restore shop/staging/main latest -all -from shop/production/main
```

`-all` replaces the data of the database with the backup (the project's
admins). What was written since the backup is lost unless you run
`flotila addon backup` first. It asks for the database's name; `-yes` skips
that.

### Restoring single tables

```sh
flotila addon restore shop/production/main latest -list           # the tables in the newest backup
flotila addon restore shop/production/main 4f2a91c0 -table orders,order_items
flotila addon restore shop/production/main 4f2a91c0 -table users -original -replace
flotila addon restore shop/staging/scratch latest -from shop/production/main -table users -original
flotila addon restore shop/production/main latest -database blog -table posts   # in an app's own database inside the add-on
```

Restores chosen tables of a postgres, MySQL or MariaDB backup (the
project's admins): by default as `<table>_restored_<time>` next to the live
tables; `-original` under their own names (refused when one exists);
`-replace` with it replaces their rows after backing the live tables up.
`-from` takes the snapshot from another database of the same kind,
`-copy` from the second repository. It waits for the restore and prints
the row counts (`-nowait` returns at once). See [Restoring single
tables](/guide/database-backups#restoring-single-tables).

## Refreshing a database

```sh
flotila addon refresh shop/staging/main            # restore the source's latest backup now and follow it
flotila addon refresh shop/staging/main -nowait    # start it and return
flotila addon refresh shop/staging/main -status    # the setting and the last runs
```

Starts a refresh of a database that has `refresh` set (the project's
admins) and prints its stages until it succeeds or fails. See [Refresh
from another database](/guide/database-backups#refresh-from-another-database).

## Moving a database

```sh
flotila addon move shop/production/main -pool db              # to another node pool, and follow it
flotila addon move shop/production/main -node db-2            # to a node (one server)
flotila addon move shop/production/main -node db-2 -member 1  # one server of several
flotila addon move shop/production/main -status               # the move in progress and the last ones
flotila addon move shop/production/main -continue             # go on with one that stopped halfway
```

Copies the data while the database keeps working (the project's admins;
`-nowait` returns at once). See [Move a
database](/guide/placement#move-a-database).

## Importing a database

```sh
flotila addon import shop/staging/main postgres://u:pw@old.example.com/shop   # dump, load, follow it
echo "$OLD_DB_URL" | flotila addon import shop/staging/main -                 # the URL from stdin
FLOTILA_IMPORT_URL=… flotila addon import shop/staging/main -nowait           # or from the environment
flotila addon import shop/staging/main - -database blog < url.txt            # into an app's own database inside the add-on
flotila addon import shop/staging/main -status                                # the import in progress and the last ones
flotila addon import shop/staging/main -cancel                                # stop it
```

Fills a database from an external one (the project's admins) and prints
its stages, then the row counts per table for SQL kinds. Pass the URL on
stdin or in `FLOTILA_IMPORT_URL` to keep its password out of the shell's
history. `-skip-backup` leaves out the backup taken first. See [Importing
an external database](/guide/database-backups#importing-an-external-database).

## Temporary database credentials

```sh
flotila addon connect shop/production/main             # readonly, an hour, in psql or mysql
flotila addon connect shop/production/main -rw -ttl 30 # readwrite (the project's admins)
flotila addon connect shop/production/main -database blog   # one that an app has for itself
flotila addon connect shop/production/main -print      # print the URL and keep the tunnel open
```

Makes your own temporary user, opens a tunnel like `flotila proxy` and
starts `psql` (Postgres) or `mysql`/`mariadb` with it; when the client
exits (or Ctrl-C with `-print`) the user is revoked (`-keep`: left to
expire). See [temporary credentials](/guide/database-users#temporary-credentials).

## Running locally against the app's databases

```sh
flotila dev -- npm run dev                            # the linked app (.flotila/link)
flotila dev -a shop/staging/web -ttl 2h -- go run .   # another app, credentials for 2 hours
flotila dev -env-file .env.local -- ./manage.py runserver
flotila dev -role readwrite -- npm run migrate        # readwrite (the project's admins)
```

Runs a local command with the app's database links pointing at your
machine: for each linked Postgres, MySQL or MariaDB database it makes
your own [temporary user](/guide/database-users#temporary-credentials)
(readonly by default, `-ttl` 15m-24h, default 1h), opens a tunnel like
`flotila proxy` on a free local port and sets the link's variables
(`DATABASE_URL`, or the name the link uses, and its `env_parts` such as
`DB_HOST`) to `127.0.0.1:<port>` with that user. It prints the names it
set, never the values. When the command exits (Ctrl-C reaches the command
first) the tunnels close and the users are revoked; an unrevoked one
expires by itself.

- The app's other env values are not fetched (the API never returns
  them): put local ones in a file and pass `-env-file` (the links'
  variables win over the same names in it).
- Kinds without temporary credentials (Redis, Valkey, MongoDB, the
  services) are skipped with a line saying so; use `flotila proxy` and the
  database page's credentials for those.
- An app with a database of its own inside an add-on gets a user for that
  one.
- Links through the pooler or to the read-only replicas reach the
  primary here.
- A project whose [access policy](/guide/access) asks for an elevation
  before temporary credentials refuses until you have one, like
  `flotila addon connect`; a reason or an approved session grant is asked
  for first where the environment requires one, as for `flotila proxy`
  (`-reason` or `FLOTILA_REASON`, kept with the credentials too;
  `-minutes`, `-no-wait`).
- Put `--` before the command (its own `--` and flags then stay its own).
  The exit status is the command's (128 + the signal when one ended it).

## Database users

```sh
flotila addon users shop/production/main                       # users per app and made by hand
flotila addon users create shop/production/main metabase -role readonly -schema reporting
flotila addon users rotate shop/production/main metabase       # a new password, printed once
flotila addon users delete shop/production/main metabase       # drop it, end its sessions
```

`create`, `rotate` and `delete` are the project's admins'. `create` and
`rotate` print the user, its password and an in-cluster URL once
(`-json`: the API's answer); `-rotate-with-db` lets the database's
password rotation renew it too. See [users made by
hand](/guide/database-users#users-made-by-hand).

## Approvals

In a [protected environment](/guide/approvals) a deployer's `deploy`,
`env set`, `rollback` and the like are not applied: the command says the
change waits for an approval and exits with [3](#scripts). Approvers decide
from the command line too:

```sh
flotila approvals                          # what waits (-all: decided ones too)
flotila approvals show ap-3f9c21a0b7d4     # what it would change, old -> new
flotila approvals approve ap-3f9c21a0b7d4  # applies it (-m "comment"; -force when it is stale);
                                           # with required approvals, prints what is still missing
flotila approvals reject ap-3f9c21a0b7d4   # or withdraw your own
```

A higher role in a project for a while ([just-in-time access](/guide/access)):

```sh
flotila access request -p shop -role admin -for 2h -reason "rotate the prod database password"
flotila access                          # requests: yours and those you decide (-all: finished too)
flotila access approve ac-4f1e9a7c20b1  # or reject, revoke (end early), cancel (your pending one)
flotila access review -p shop           # who has access, how, flagged (-flag no_2fa, -csv, -attest -m NOTE)
```

During a [deploy freeze](/guide/freezes) writes fail with HTTP 423 and
the window's end. An admin of the project overrides it with
`FLOTILA_OVERRIDE_FREEZE=true` in the environment of any command.

## Projects as code

`flotila export`, `plan` and `apply` work on a whole project in a file:
see [Projects as code](/guide/as-code). They use the same sign-in.
A project that follows its file in git ([GitOps](/guide/gitops)) shows its
sync with `flotila gitops <project>`; `flotila gitops <project> sync`
checks now (`-apply`: also apply drift, admin).

Secrets for the file are sealed with the cluster's public key, on your
machine, so the file can be committed ([Sealed values](/guide/env#sealed-values)):

```sh
flotila seal -p shop DB_PASSWORD=-              # value from stdin; prints sealed:v1:…
flotila seal A=1 B=2                            # several: "KEY: sealed:v1:…" lines
flotila seal -print-key > seal.pub              # the public key, then offline:
flotila seal -key "$(cat seal.pub)" API_TOKEN=-
```

Files of other platforms convert offline into a `flotila.yaml` (warnings
on stderr):

```sh
flotila import compose -f docker-compose.yml -project shop -o flotila.yaml
flotila import heroku . -env production -o flotila.yaml   # Procfile + app.json
flotila import render render.yaml -project shop -o flotila.yaml
flotila import kubernetes -f k8s/ -f extra.yaml -o flotila.yaml
helm template shop ./chart | flotila import kubernetes -f - -project shop
```

`heroku` and `render` take `-repo URL` and `-branch B` for code the files
do not name (default: the directory's git remote and branch);
`kubernetes` reads files, directories or stdin (`-f -`) and names the
project after the manifests' namespace unless `-project` does; see
[Importing from Heroku, Render and Kubernetes](/guide/import).

## Snapshot keys

The age tools of [Raft snapshot encryption](/guide/disaster-recovery#the-snapshot-key),
in the standard age format (the `age` CLI reads the same files):

```sh
flotila snapshot keygen -o key.txt                 # a new key pair (mode 0600); prints the public key
flotila snapshot decrypt -i key.txt -o nomad.snap nomad.snap.age
flotila snapshot encrypt -r age1… -o out.age in    # what the snapshot job runs
flotila snapshot check nomad.snap                  # "encrypted" or "plain"
```

## Template registries

`flotila templates index [-dir .] [-key FILE]` and `flotila templates
keygen [-o FILE]` build and sign the `index.json` of a template registry.
They work offline, without a server: see
[Making a registry](/guide/templates#making-a-registry).

`flotila templates save project/env/app [-name N] [-values] [-replace]`
saves an app with its linked databases as a custom template (admin);
`-o FILE` (`-` for stdout) writes the YAML instead of saving it, and
`-values` puts the current values of non-secret env keys in as defaults
(project admin). See
[Save an app as a template](/guide/templates#save-an-app-as-a-template).
