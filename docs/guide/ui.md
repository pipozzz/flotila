# UI, metrics and terminal

Embedded in the binary, no CDN. The UI is Svelte + Tailwind in `web/`, built
to `internal/server/ui/dist` by the Dockerfile (`cd web && npm ci && npm run
build` for a local binary; `npm run dev` proxies to `FLOTILA_URL`). A binary
built without it serves the previous single-file UI, which for this release
also stays at `/legacy/`. It covers an overview of the fleet, a map of each
environment, rollouts, a command palette, light, dark and high-contrast themes, and
projects with their environments, apps and databases per environment, create/edit
(image or git repo), instances with health, builds with live logs, one-click
rollback to any successful build, webhook URL + secret. A rollback sticks: the
reconciler only auto-deploys builds newer than the last one it handled.

The Metrics page of every app and database shows **live metrics** (CPU and memory per
instance against its limit, refreshed every 3 s), a **history** of the
metrics over a time range, and **logs** (one instance or all of them,
tailing live; what Nomad keeps on the node, rotated files); older lines and
search across instances and apps are in the [central logs](/guide/logs).
JSON and logfmt lines are shown as a level, a message and fields you can
open, with a level filter, wrap and relative times, the same on the Logs tab
and the Logs page, which also shows the lines around a line and copies links
to a line or a time range ([Reading log lines](/guide/logs#reading-log-lines)).

Metrics need `telemetry { publish_allocation_metrics = true }` in the Nomad
client config (since Nomad 1.10.2 clients do not collect per-allocation usage
without it); otherwise the numbers stay at 0.

The **Account** page has your API tokens, the CLI's `flotila login`
command, the [MCP](/guide/mcp) connection for AI agents and a download of
the API's [OpenAPI description](/reference/api#openapi)
(`/api/openapi.json`, every route with its role and token scope, for
client generators and API tools).

## Navigation

The sidebar starts with **Overview** and your **Projects** (each opens its
environments, with the worst health of each as a dot, and its dashboards),
then the pages grouped by what you do there:

| Section | Pages |
| --- | --- |
| Deliver | Rollouts, Watches, Approvals, Templates |
| Observe | Logs, Traces, Uptime, Events |
| Respond | Incidents, On-call, Security, Access |
| Admin (admins only) | Setup (until it is finished), Users, Notifications, Cluster, Edge, Components, Autoscaling, System |

Every section header is a button that collapses it (Enter or Space with the
keyboard); which ones are collapsed is remembered in the browser, and the
section of the page you are on opens by itself. A collapsed section still
shows the counts it holds (approvals waiting, your elevated access).

Pages of parts that are not set up yet are left out, so a fresh cluster
shows what can be used: **Logs** without central logs and **Traces**
without tracing running (both installed on the Components page),
**Autoscaling** without a cloud account or autoscaling group,
**Approvals** without a protected environment and **Access** without a
just-in-time access policy in a project you can see (both in the project's
settings). Pages that only list what exists stay out while they would be
empty: **Rollouts** and **Watches** until there is a rollout or an image
watch you can see, **On-call** until a project you can see has a schedule
or an escalation policy, **Incidents** until it has an incident. The facts come from `GET /api/system` (`features`, read again at
most once a minute as you move around); when one cannot be read the page is
shown. **Show N more pages** at the end of the sidebar shows the left-out pages in
their sections, marked "not set up" (or "none yet" for the pages that list
what exists); the browser remembers it until **Hide N unused pages**. The
command palette always lists every page, and a page you open shows in the
sidebar while you are there. Approvals and Access also show up while something waits
there. What your role may open is unchanged: the Admin section is for
admins only.

## Pinned and recent items

Pin what you open often: the pin button next to the name of an app, a
database, an environment (on its page), a project (in its settings), a
dashboard or a saved log search, or **Pin this …** in the command
palette's group for the page you are on. Pinned items show at the top of
the sidebar under **Pinned**, with the health of apps and databases, and
first in the command palette; the button (or **Unpin this …**) takes them
out again. A pin of something that was removed stays, struck out, until you
unpin it.

Pins are kept per user on the server (`flotila/user-prefs/<user>`,
`GET/PUT /api/me/prefs`), so they follow you to every browser and device;
at most 50. What you see decides what shows: a pin in a project you no
longer see is left out, not deleted, and comes back with the access. The
install token has no pins.

Under **Recent** the sidebar lists the apps, databases and environments
you opened last (5, not counting pinned ones and the page you are on);
the palette shows 8, together with the search results you opened.
Recent items stay in this browser (local storage): they change with every
page, which is not worth a write to the cluster each time. **Clear recent
items** in the palette forgets them.

## List views

An environment's **List** (the Map/List switch at the top) is a table of
its apps and databases that you shape:

- **Columns**: Type, Status, Instances, Domains / node, Labels,
  Image / commit, CPU and Memory (used now / reserved, from live usage),
  Cost / month (the estimate of what it reserves, with prices set under
  Project settings → Cost), Last deploy and Environment. CPU, memory and
  cost are read only while such a column shows (or the list is sorted by
  it).
- **Sorting**: click a column's header; again for the other way. Apps come
  before databases, rows without a value last. Sorted by Status, the
  worst state comes first.
- **Grouping**: by status, by environment or by the value of a label (each
  label key of the apps is offered), with the count of each group.
- **Scope**: this environment, or **All environments** of the project at
  once (each row then names its environment).
- **Filter**: words that must all appear in the name, a domain, the image,
  the environment or a label (`tier=web`).

The view is in the address
(`#/p/shop/production?view=list&cols=status,cpu,cost&sort=-cost&group=label:tier&scope=project&q=api`),
so a link opens the same list, and the environment tabs keep it.
**Save view…** keeps the current view under a name for your account
(`views` in `GET/PUT /api/me/prefs`, next to your pins; at most 20): the
view menu opens it on any environment's list, in any browser, and marks it
*(changed)* once you change it, to save again or as a new view. Signed in
with the install token, saved views stay in the browser.

The checkboxes of the bulk actions work in every view: *Select every app*
takes the apps the filter shows, across groups and environments. With
many apps the list shows 50 rows at a time (*Show more*, *Show all*).

## Inbox

The bell at the right of the header is your inbox: its name says how many
items are unread ("Inbox, 3 unread"), a dot with the count shows it. It
opens a panel with the newest items: first what waits for you (approvals
you may give, admin actions waiting for a [second
admin](/guide/hardening#two-person-rule), access requests to decide,
incidents that paged you), then
events grouped by day, each a link to its app, database, approval,
incident or account page. Opening an item marks it read; **Mark all read**
marks everything; **See all** opens the whole list at `#/inbox` with older
events on demand. The panel is a dialog: focus moves in, Tab stays inside,
Escape or a click outside closes it and focus returns to the bell.

It checks every 30 seconds while the tab is visible and never makes a
sound. What it lists follows your [personal
notifications](/guide/notifications#in-app-inbox) (or a default of your own
deploys without any); the command palette finds it as **Inbox**.

## Announcements

Cluster admins tell everyone what is coming ("cluster maintenance Saturday
22:00") with an announcement: a banner under the header of every page
while it is active. **System → Announcements** lists them (active,
scheduled and recently ended) and **New announcement** makes one:

- a **title** (one line) and optional **details** in Markdown, rendered
  without HTML like [notes](#notes); the banner shows the title and opens
  the details on **More**;
- a **level**: info, warning or critical (critical banners are announced
  to screen readers at once); the most severe come first;
- **shown from** (now or later) **until** a time, or until removed;
- **who sees it**: everyone signed in, or the users who see one of some
  projects;
- **dismissible** (the default): the user's × hides it on every browser
  and in the CLI, remembered in their preferences on the server; turn it
  off for what everyone must keep seeing;
- **also on the sign-in page** (only for everyone): its title and details
  above the sign-in form, to anyone who opens it, so do not put anything
  internal there;
- **also send it to notification channels**: the channels picked, or
  every channel, get it as `announcement_created` whatever they subscribe
  to; channels subscribed to `announcement_created` get every one anyway.

Every announcement is an `announcement_created` [event](/guide/events).
[Scheduled node maintenance](/guide/cluster#scheduled-maintenance) and
[upgrades](/guide/cluster#upgrades) can announce themselves (the
**Announce it to every user** box): the banner shows from then until the
window ends, is cancelled, or the upgrade finishes (at most a day).

The [CLI](/guide/cli#announcements) checks for them before a command, at
most once an hour per server and account, and prints on stderr the ones it
has not shown yet (again after a day); `FLOTILA_NO_ANNOUNCEMENTS=1` turns
that off; `flotila announcements` lists them. They are kept in
`flotila/announcements` (at most 50, 56 KiB in all, details up to 4 KiB;
ended ones go after 7 days, or first when the list is full); the API is in the
[reference](/reference/api).

## Share links

Pasting screenshots of logs into a chat loses the text and the context. A
share link is a frozen copy instead: **Share** on the
[Logs](/guide/logs) page (the current search of one project, up to 1000
lines, newest first), on a trace's waterfall (the spans of one project),
on a deploy in an app's **Deploys** tab (that deploy's diff and commits)
and on an error group in the **Errors** tab (its latest occurrence)
makes one. Pick how long it works (1 hour to 7 days, default a day), an
optional title and who may open it:

- **signed-in members of the project** (the default): anyone who can see
  the project in flotila (viewer or more); others are asked to sign in;
- **anyone with the link**, only when an admin allows
  [public share links](/guide/hardening#share-links).

The link (`/s/fsh_…`) is shown once. It opens a read-only page without
the rest of the UI: no scripts, no other projects, the time the snapshot
was taken and when the link expires. The snapshot is made on the server
by the same code as the live view, as you (so it holds only what you may
see), with the apps' secret values masked again; the instance and node
of each log line are left out. It never changes afterwards. `?format=json`
on the link answers the snapshot as JSON.

Making a link needs the deployer role in the project. **Account → Share
links** lists yours with their views and expiry; **Project settings →
Notifications & reports → Share links** lists every link of a project for
its admins. Either revokes a link at once. Expired links are purged within
ten minutes. A snapshot is kept compressed in
`flotila/share-data/<hash>/<n>` (at most 512 KiB; a search that does not fit
keeps its newest lines), the record in `flotila/shares/<hash>` keyed by the
token's hash; a project takes at most 200 live links. From the
[CLI](/guide/cli#share-links): `flotila share logs|trace|deploy|error`.

## Project settings

A project's settings (the gear on an environment's page, for the project's
admins) are split into sections, each with its own address
`#/p/<project>/settings/<section>`: a list on the left on wide screens, a
**Section** menu on narrow ones.

| Section | Address | What is there |
| --- | --- | --- |
| General & environments | `general` | description, environments (add, copy, expire, tear down), compare and promote, service map, environment schedules, pinned backups |
| Domains & certificates | `domains` | domain verification and DNS records, own certificates |
| Env & secrets | `env` | env groups, env matrix, secret stores, sealed values, stale secrets |
| Deploy safety | `safety` | deploy approvals (protected environments), freezes, policies, image signatures, release pipeline, just-in-time access, terminal sessions (recording, reasons, approvals) |
| Previews | `previews` | pull request and branch previews |
| Cost & usage | `cost` | quotas and usage, live usage, cost estimate and budget, monthly cost reports, right-sizing, idle apps, traffic, delivery performance (DORA) |
| Notifications & reports | `notify` | digest, webhooks, status badges |
| Integrations | `integrations` | CI trust rules, log drains, GitOps, build registry logins |
| Danger zone | `danger` | trash, delete the project |

The old address `#/p/<project>/settings` opens General, and an unknown
section does too. A card has an address of its own below its section
(`#/p/shop/settings/safety/freezes` opens Deploy safety at the freezes), so
links from elsewhere (an app's env groups, a license policy, an
environment's schedule) land on the card. The command palette finds every
section and card by name: type "Freezes", "Budget" or "Webhooks".

A section shows the features the project uses. The others, such as freezes,
image signatures or log drains, are listed under **More features** at its
end, each with a line on what it does: click one to open it. A link to a
card or the command palette opens it too, and `?all` at the end of a
section's address shows every card.

## The Overview

The headline counts what needs your attention: apps and databases that are
down or degraded. Below it, one line lists every app and database not
running normally by state ("1 degraded · 1 deploying · 2 asleep"), and the
**Fleet status** list shows the same ones in three groups: *Needs
attention*, *In progress* (deploying, updating, awaiting a build,
restoring) and
*Asleep, stopped or paused* (on purpose). The bars under the healthy apps
and databases are red when one is down, amber when one is degraded, blue
while changes are under way and green otherwise. *Updating* means that a
deploy is starting instances next to running ones, for example after
raising their number; an app is *Degraded* when some do not run and no
deploy is starting them, or one of the new ones failed; the instances bar is green
when every desired instance runs.

### To do

Above the numbers, **To do** lists what is worth acting on, from pages you
would otherwise have to visit one by one, the most urgent first:

- incidents that paged you, changes waiting for your
  [approval](/guide/approvals) and [access requests](/guide/access);
- apps and add-ons that are down, crash or answer with errors, by their
  firing [alerts](/guide/notifications); the button opens
  [Diagnose](/guide/troubleshooting#diagnose-an-app);
- [platform health checks](/guide/cluster) that fail or warn (cluster
  admins; while the setup checklist is open, it shows them instead);
- a database to [move to another node](/guide/placement#move-a-database),
  when its node's disk is 85% full or the node was taken out of service
  (project admins); the button opens the move with a node chosen that has
  room;
- services that ran out of memory or need more CPU or memory than they
  reserve ([right-sizing](/guide/rightsizing)), and per project the ones that
  reserve more than they use;
- [secrets older than the project allows](/guide/env) (project admins);
- add-ons with a newer minor version, and apps with a newer version of their
  [template](/guide/templates#update-an-app-from-its-template).

Each item has a button: it opens the page where you decide, or makes the
change at once (*Set 500 MHz, 640 MB*) with **Undo** in the message that
follows. A change made this way is an ordinary change of the app: approvals,
freezes, quotas and policies apply. You see only the projects you have access
to. The list hides when there is nothing to do; *Check again* reads the
sources now (otherwise at most every 5 minutes, health checks every 10).

## First run and the empty Overview

bootstrap.sh ends with a link that makes the first admin account and leads
to the **Setup** page. While nobody has an account, the sign-in page opens
on the install token;
signing in with it leads to the **Setup** page: your admin account (with
an authenticator app or a passkey), the backup repository, a notification
channel, the build registry and the first project, each with **Skip for
now**. Steps are done when the cluster has the thing, wherever it was set
up. Until every step is done or skipped, admins see a **Setup checklist**
on the Overview (with the [health checks](/guide/cluster#health-checks)
that fail or warn) and **Setup** in the sidebar with its progress; **Hide**
on the checklist ends both (the page stays in the command palette). See
[First-run setup](/guide/getting-started#first-run-setup).

With no project yet, the Overview shows three ways to start instead of
empty counters: **New project**, **From a template** and **Install the
CLI** (the install command to copy, and `flotila login` with this
address). People without the admin role are told to ask an admin for a
project.

The demo (`?mock&fresh`) walks through all of it: any token of 8 or more
characters is the install token, and the steps follow what you set up.

### The live demo

[flotila.dev/demo](https://flotila.dev/demo/) is the UI of the newest
version on sample data: signed in as an admin of a busy cluster, or on an
empty one that walks the first run. Everything happens in the browser. The
page's policy refuses every connection, so nothing typed there is sent
anywhere, and a reload starts over. Links that would need a control plane
or one of the made-up domains say so instead of opening.

`npm run demo-site` in `web/` builds it into `web/dist-site/`
(`web/vite.site.config.js`), and the docs build copies it to `/demo/`. The
site is published again with every release and every change of the UI on
`main`. `node test/ui/demo.mjs` checks the built demo in headless Chrome.

### The first run, scripted

`test/ui/first-run.mjs` walks the first 15 minutes of a new user in
headless Chrome: the install token, the admin account with an
authenticator app, the backup repository, a project, an app from a
template, a second domain, a postgres database linked to the app, one
variable changed on the Settings tab, a backup now and a restore drill. It clicks buttons and fills fields by
their visible text and labels, so changed wording breaks it on purpose,
and it fails on a console error, a failed request, text that does not
appear in time, a lost focus where it checks one, or visible
`undefined`, `null`, `NaN`, `[object Object]` or `${`:

```sh
(cd web && npm ci && npm run build)
node test/ui/first-run.mjs                    # the demo, ?mock&fresh
node test/ui/first-run.mjs --screens /tmp/fr  # and a PNG per step
```

It needs Node 22 and Chrome or Chromium (`CHROME` points to another
binary; the script's header has a wrapper that runs the
`chromedp/headless-shell` image instead). `--url
https://admin.example.com --token <install token>` walks a real control
plane that has no users yet, such as a node just set up with
`bootstrap.sh --single-node`; `FIRST_RUN_REPO`, `FIRST_RUN_REPO_KEY` and
`FIRST_RUN_REPO_SECRET` give it a backup repository to set up.

### Visual regression

`test/ui/visual.mjs` takes screenshots of the demo (`?mock`) and compares
them pixel by pixel with the baselines committed in
`test/ui/visual/baseline/`: the pages of the sidebar plus an app, a
database, the app form and Setup on a fresh cluster (`?mock&fresh`), in
light and dark at 1440 px and in light at 390 px (the main pages in dark
too), plus the Overview, an environment and an app in the high-contrast
themes (`hc-light`, `hc-dark`) at 1440 px, at device scale 1. The inbox panel is shot open
(`inbox-panel`: a page's `click` opens it before the shot).

```sh
(cd web && npm ci && npm run build)
(cd web && npm run visual)                  # or: node test/ui/visual.mjs
node test/ui/visual.mjs app database        # only these pages (--list names them)
node test/ui/visual.mjs --theme dark --width 1440
node test/ui/visual.mjs --theme hc-dark      # the high-contrast shots
node test/ui/visual.mjs --update            # rewrite the baselines that changed
```

A shot fails when more than its threshold (0.1% of the pixels by
default) differs by more than the per-channel tolerance (16 of 255,
`--tolerance`); the run then exits 1. Diff images (changes in red over
the faded baseline), the baseline and the new shot of every changed page
go to `test/ui/visual/out/` (`--out`), with `index.html` to look through.
A UI change that is meant to look different updates the baselines in the
same pull request with `--update`; review the new PNGs like code.

The shots are the same from run to run by construction: every shot has
its own browser context, an injected script freezes `Date` at
2026-12-01 10:00 UTC (time zone UTC, locale en-US), seeds `Math.random`,
never fires `setInterval` or a `setTimeout` of a second or more (polling,
the demo's progressions, toasts going away), switches off animations,
transitions and the caret, and the shot waits until no short timer is
pending, no request is in flight, the DOM stopped changing and the fonts
are loaded. Chrome rasterizes on one thread without partial tiles. Text
rendering still differs between Chrome builds and systems, so make and
check baselines with the same browser: the reference is the
`chromedp/headless-shell:160.0.8195.45` image through the wrapper in
`test/ui/first-run.mjs`'s header (`CHROME=./chrome-docker`).

CI does not run it yet. Wired up, it would be one job after the UI build
in `.github/workflows/ci.yml`: build the UI, run `node test/ui/visual.mjs`
with `CHROME` set to that wrapper (Docker is on GitHub's runners), and
upload `test/ui/visual/out/` as an artifact when it fails.

## Narrow screens

The main pages work on a phone (360-430 px wide) without scrolling
sideways:

- **Tabs.** The app's and database's tabs are one bar that scrolls
  sideways on its own; the open tab is kept in view. Its pages are a
  second row under it.
- **Tables to cards.** The app and database list of an environment
  (List view) shows a card per row: the name, then each column you chose
  as a line with its name. The header row stays as a bar for sorting and
  selecting all.
- **The primary action stays.** On the app and database pages the header's
  buttons (Deploy or Redeploy, Back up now, the **⋯** menu) stick under the
  top bar while the page scrolls. Forms keep their Save bar at the bottom.
- **Touch targets.** Buttons, fields, tabs and the top bar's buttons are at
  least 44 × 44 px.
- **Dialogs fill the screen**, with the buttons at the bottom; so does the
  command palette.

Desktop layouts do not change: everything above is in `max-sm:` utilities
and the `width < 40rem` block at the end of `web/src/app.css` (no colours).
A table can opt in to the card layout with the class `stack-sm` and a
`data-label` on its value cells; a `grid` without columns of its own gets one
column of the available width on a phone, so a long select option or path
cannot widen the page.

`test/ui/narrow.mjs` checks it: it loads the main pages of the demo
(`?mock`), the app and database pages with each of their tabs, at 390 px and
fails on any page wider than the screen, naming the box that sticks out (and
the innermost one inside it, usually the cause); dialogs must fill the
screen.

```sh
(cd web && npm ci && npm run build)
node test/ui/narrow.mjs                     # 390 px
node test/ui/narrow.mjs --width 360         # another width
node test/ui/narrow.mjs app logs            # pages whose name has these words
node test/ui/narrow.mjs --targets           # also list touch targets under 44 px
node test/ui/narrow.mjs --shots DIR         # full-page screenshots to look at
```

The visual baselines at 390 px (`*-light-390.png`, the main pages in dark
too) show how the pages look.

## Install as an app

The UI installs as an app on a phone (home screen) or a computer (dock,
Start menu), in its own window without the browser's bars: handy for alerts,
approvals and acknowledging a page. **Account → Install as an app** has an
**Install flotila** button when the browser offers one, otherwise the steps
(Safari on iPhone and iPad: **Share → Add to Home Screen**; Chrome and Edge:
the menu's **Install flotila**; Android: **Add to Home screen**). Browsers
install only over https.

- **Manifest.** `/manifest.webmanifest` names the app, its icons (192 and
  512 px, a maskable one, the SVG logo; `/icons/apple-touch-icon.png` for
  iOS), the start page `/#/`, standalone display, and shortcuts to the
  Inbox and Incidents. The theme colour follows the light or dark system
  setting.
- **Service worker.** `/sw.js`, scope `/` (served with
  `Service-Worker-Allowed: /` and `Cache-Control: no-cache`). It stores only
  the app shell: the build's hashed files under `/assets/` (listed into the
  worker by the build), the icons, the manifest and `/offline.html`. It
  never stores API responses or the page itself, and does not touch any
  other request: `/api/`, `/ws`, `/hooks/`, `/status/`, `/badge/`, `/dl/`,
  `/_flotila/`, `/legacy/` and everything else go to the network as if there
  were no worker, so sign-in, cookies, the edge's admin allow list and the
  status pages work as before. Requests with an `Authorization` header and
  other origins are left alone too.
- **Offline.** When the network is down, opening flotila shows an offline
  page with a **Try again** link instead of the browser's error. Nothing
  works offline beyond that: the data always comes from the control plane.
- **Updates.** Each release builds a new worker. A tab or installed app
  that sees one shows a toast **A new version of flotila is ready** with
  **Reload to update**; the new version takes over only then. Open apps
  look for a new release every 30 minutes.
- A control plane built without the UI (the legacy page only) serves a
  `/sw.js` that removes a worker installed earlier.
- Going back to a release before the installable UI leaves the worker in
  place (it still passes everything but its own files to the network); a
  browser's site settings (*Clear site data*) remove it.

The worker is `web/sw.js`; `test/ui/pwa.test.mjs` checks the manifest and
its rules (`node --test test/ui/pwa.test.mjs`, after a UI build also the
built `sw.js`).

## Accessibility

The UI aims at WCAG 2.1 AA and works without a mouse:

- **Keyboard.** Every control is a real button, link or field in the tab
  order, with a visible focus ring (the accent outline, or the field's
  glow). "Skip to content" is the first stop. The tabs of an app, a
  database and a project's environments move with the arrow keys. Dialogs take focus
  when they open, keep Tab and Shift+Tab inside, close on Escape and give
  focus back to the button that opened them, or to the first control of
  its card when that button is gone (after turning on two-factor sign-in,
  "Set up" becomes "Turn off"). The command palette (⌘K, Ctrl+K or `/`)
  does the same. On narrow screens the menu is out of the tab order until
  it is opened; opening moves focus in and Escape closes it. The headers'
  **⋯** menus are menu buttons (`aria-haspopup`, `aria-expanded`): Enter,
  Space or ↓ opens one on its first item, ↑ on its last; the arrow keys,
  Home, End and a first letter move; Escape closes it and focus returns to
  the button.
- **Names and roles.** Icon-only buttons have an `aria-label`, fields a
  label, tabs `role=tab` with `aria-selected`, toggles ("Show past",
  section headers, "More events") `aria-expanded`, show/hide of a secret
  `aria-pressed`, the sidebar's current page `aria-current`. Brand
  monograms next to a name are hidden from screen readers.
- **Announcements.** Toasts are read out from a live region that is
  always on the page; a failure is an alert. Deploy progress on the app
  page says when a step changes state (build, approval, rollout,
  verification; "Deploy done", "Deploy failed at …"), the newest build's
  status when it changes, and a rollout's page its status and how many apps
  are done. Nothing is read out when a page opens, only changes.
- **Contrast.** Text and status colours keep 4.5:1 on every surface and on
  their own tinted chips in both themes: the design tokens in
  `web/src/app.css` (`--muted`, `--faint`, `--accent`, `--ok`, `--warn`,
  `--bad`, `--info`) were chosen for it, so new UI that uses them stays
  readable. Status is never colour alone (an icon and a word). The
  high-contrast themes go to 7:1 (WCAG AAA), see [Appearance](#appearance).
- **Motion.** Transitions, animations (the environment canvas's flowing
  links, pulsing dots, spinners) and smooth scrolling are off when the
  system asks for reduced motion or **Reduce motion** is chosen in
  Account → Appearance.

### Appearance

**Account → Appearance** chooses how the UI looks; each setting applies at
once:

- **Theme:** System (follows the system's light or dark setting), Light or
  Dark. The sun/moon button in the sidebar's footer and the command
  palette ("Light theme", "Dark theme", "System theme") switch it too.
- **Contrast:** System, Normal or High. High contrast is a variant of the
  light and of the dark theme: white or black surfaces, black or white
  text, borders that stand out, no soft shadows, a thicker focus ring,
  and every text colour at 7:1 or more (WCAG AAA) on the surfaces and on
  the tinted chips. System turns it on when the browser asks for more
  contrast (`prefers-contrast: more`, e.g. Windows contrast themes or
  macOS "Increase contrast"). The command palette has "High contrast
  on/off".
- **Motion:** System (follows `prefers-reduced-motion`) or Reduce, which
  turns off transitions, animations and smooth scrolling in flotila even
  when the system allows them. The command palette has "Reduce motion".

With a user account the choice is stored with your preferences on the
server (`appearance` in `GET/PUT /api/me/prefs`, next to your pins), so
it follows you to other browsers and devices; each browser also keeps a
copy so the first paint already has the right colours. Signed in with the
install token it is kept in the browser only.
- **Charts.** A chart is an image with its title as the name, a summary of
  each series (now, lowest, highest) and a table of up to 24 points for
  screen readers; uptime bars name their period, the flame graph is
  driven with the arrow keys and describes the frame in focus.

### The accessibility check

`test/ui/a11y.mjs` checks the demo (`?mock`) in headless Chrome, in the
light and the dark theme and in their high-contrast variants (`hc-light`,
`hc-dark`, where text must reach AAA: 7:1, 4.5:1 for large text): every page of the sidebar, the projects'
environments and dashboards, the account page, project settings, an app
and a database with each of their tabs, the app and database forms and
Setup on a fresh cluster.

```sh
(cd web && npm ci && npm run build)
node test/ui/a11y.mjs                       # everything, about 5 minutes
node test/ui/a11y.mjs --theme dark users    # one theme, pages whose name has "users"
node test/ui/a11y.mjs --theme hc-dark       # high contrast, dark
node test/ui/a11y.mjs --no-keyboard         # static checks only
node test/ui/a11y.mjs --list                # the pages and dialogs it visits
```

On each page an injected script and the accessibility tree
(`Accessibility.getFullAXTree`) find: controls and images without an
accessible name, `<img>` without `alt`, duplicate ids, a missing `<main>`
or `<h1>`, ARIA references to missing elements, tabs outside a tablist or
without `aria-selected`, menus without items, disclosures (a chevron, a
"Show …" button) without `aria-expanded`, click handlers on elements the
keyboard cannot reach, no live region, and text under the WCAG AA
contrast ratio, computed from the text's colour over the backgrounds
behind it (opacity included; disabled controls, text on images and the
text of a `role=img` skipped). In the light theme it then presses Tab
through each page: every visible control must be reached, look different
with focus, and not be off screen (also at 390 px, with the menu). The
main dialogs (command palette, new project, add user, pause, clone and
delete an app, delete a database, revoke a token, two-factor setup) are
opened with Enter (the shortcuts list and the page's actions with **?**
and **.**) and checked for focus moving in, Tab staying inside,
Escape and where focus goes back.
opened with Enter and checked for focus moving in, Tab staying inside,
Escape and where focus goes back; so are the **⋯** menus of the app,
database and environment headers (focus on the first item, ↓ and End
move, Escape returns focus to the button).

It exits 1 on any violation not in `test/ui/a11y-allow.json`, a list of
`{rule, page, match, reason}` (page and match are substrings of the
reported page and element); every entry needs a reason, and an entry that
no longer matches anything fails the run too, so the list stays honest.
Chrome comes from `CHROME` like the other scripts in `test/ui/`.

## Large fleets

The UI stays quick with hundreds of apps and databases:

- **Lists answer in one pass.** `GET /api/apps`, `/api/addons` and
  `/api/projects`, which every open tab polls every 10 seconds, read each
  record once and take statuses from one job list; the project list no
  longer reads the whole fleet once per project. The app list carries each
  app's database links, so an environment's map needs no request per app.
- **Long tables show 50 rows** with *Show more* and *Show all* (the
  Security page's apps and licenses, an environment's [list](#list-views)), and their filters apply after a
  short pause in typing. The Overview lists the first 8 things that need
  attention, the worst first, with *Show all*.
- **Events** page back 50 at a time, and the **command palette** searches
  on the server (30 results).

`?mock&large` is a demo of 30 projects, about 300 apps, 100 databases and
10,000 events (one environment holds 60 apps), and `test/ui/perf.mjs`
walks it in headless Chrome. For each page it prints the time until the
page settles, the API calls it made and the long tasks on the main thread:

```sh
(cd web && npm ci && npm run build)
node test/ui/perf.mjs            # ?mock&large
node test/ui/perf.mjs --small    # the normal demo, to compare
```

Measured on `?mock&large` (the demo answers each call after 180 ms):

| Page | Before | After |
| --- | --- | --- |
| Environment map, 60 apps | 1274 ms, 65 API calls, 364 ms long tasks | 152 ms, 0 calls, 149 ms |
| Environment list, 60 apps | 65 API calls | 0 calls |
| Overview | 346 ms, 131 ms long tasks, 228 rows | 275 ms, no long task, 151 rows |
| Security (scans and licenses) | 638 ms, 653 rows | 453 ms, 155 rows |

On the server, with 30 projects, 300 apps and 100 databases, one poll of
the project list read about 30,000 variables and now reads about 460; the
app list read three variables and two jobs per app and now one variable
per app and one job list.

## Loading, empty and error states

Every page and card shows the same three states:

- **Loading**: grey blocks in the shape of what comes (rows, tiles or
  text lines), so the page does not jump when the data arrives.
- **Empty**: one sentence on what the page holds and how to start, with
  the button or the guide that does it (a filter that matches nothing
  offers to clear it).
- **Error**: what did not load, the API's own message, what it means and
  **Retry**. A list that loaded before keeps showing its older copy under
  a one-line error. The error says what to do by kind: a 403 names the
  role it takes (*Needs the admin role*, with *Ask for access* when
  [just-in-time access](/guide/access) is on) or the API token's missing
  scope; a 412 or 409 that somebody changed it meanwhile (reload, then
  change it again); a 423 the [deploy freeze](/guide/freezes) and that a
  project admin can override it; a 503 while flotila is
  [read-only](/guide/upgrading) that saving comes back in a moment, and
  other 503s (Nomad without a leader, a component not running) to try
  again shortly. A page for admins opened by someone else says which
  role it takes instead of falling back to the overview, and a rollout,
  watch, check, status page, incident or autoscaling group that does not
  exist (404) says so with a link back to its list. Inside a card or a
  dialog the error is one line with Retry, and a form whose settings did
  not load is not shown, so saving cannot overwrite them with empty values.

The demo can answer with errors and slowly, to see these states without
breaking a cluster:

```text
?mock&fail=^/api/rollouts:500              every call to the path answers 500
?mock&fail=^/api/(apps|addons)/[^/?]+/:503    sub-resources of apps and databases
?mock&fail=^PATCH /api/apps/:423           only PATCHes (the method, a space, the path)
?mock&fail=^/api/users:403&fail=^/api/teams:403s   several rules; 403s: a token scope
?mock&slow=5000                            every answer 5 s late (the loading states)
```

`fail=<regex>:<status>` matches the path with its query, or the method,
a space and the path, and answers with a body like the server's: 403
(a role; `403s` a token scope), 404, 409, 412 (`etag_mismatch`), 423 (a
freeze with its window), 500 (a Nomad RPC error) and 503 (reads: no
cluster leader; writes: read-only, which also raises the banner). The
shared pieces are `ErrorState.svelte` (with `lib/errors.js`, which turns
an API error into a title and a next step), `Skeleton.svelte` and
`EmptyState.svelte` in `web/src/components/`.

## App and database forms

**A new app** starts with a short form: where the code comes from, a name,
the port, domains, a size, add-ons and variables. It fills in what it can
read:

- from an **image**: its port, volumes and health check
  ([What the image says](/guide/concepts#what-the-image-says)), and a name;
- from a **git repository** flotila can read: the stack, the port, a name,
  and the database the code expects, added with one button.

Everything else has a default. **Show all settings** opens the full form,
and so does picking a setting in the search or adding a service. Editing an
app always shows the full form.

The app and database forms show the basic settings first. For an app
that is the source (image or repository), and per service the name,
type, port, health path, domains, instances, size, CPU, memory and
command. For a database it is the kind, version, memory and backups
(schedule, daily copies, restore drill). Everything else folds into
groups named like the guide pages:

- **App, source:** *Build settings* (Dockerfile, context, config file,
  watch paths, images kept, build arguments and secrets, platforms,
  cache) and *Release and labels*.
- **App, per service:** *Edge* (path, access rules, maintenance and
  error pages, headers, CORS, limits, client certificates, redirects,
  sleeping), *Scaling* (autoscaling and scheduled scaling), *Deploy*
  (start timeout, new versions and verification, start after, graceful
  shutdown), *Health and metrics* (custom health check, Prometheus
  metrics, SLOs), *Runtime* (memory burst, GPU, disk, service env,
  sidecars), *Volumes and files* and *Placement*.
- **Database:** *Retention and recovery* (weekly and monthly copies,
  the second repository, point-in-time recovery) under Backups. Under
  More settings: *Extensions*, *Connection pooler*, *Configuration
  and insights*, *Credentials and masking*, *Updates and refresh* and
  *Placement*.

A group opens by itself when it holds a setting that differs from the
default, and its header counts them ("3 set"; hover for the names).
When a save fails validation, the groups with an error open and are
marked, and the page scrolls to the first error. A new app or database
starts with every group closed.

**Find a setting** at the top of each form searches the labels of all
settings, folded or not (for example `cors`, `gpu`, `pooler`). Pick one
with the mouse or the arrow keys and Enter: its service and group open,
the page scrolls to the field, focuses it and highlights it briefly.
The groups' headers are buttons with `aria-expanded`, so they work with
the keyboard and screen readers.

## Show as code

Clicked through a form once and want to script it? **Show as code** at
the bottom of the app, database, new project, env group, alert rule and
uptime check forms (and in the "⋯" menu of the app and database pages,
for the saved record) opens a dialog with what the form describes in up
to four forms, each with a copy button:

- **flotila.yaml**: the shape [`flotila export`](/guide/as-code) writes,
  with the project's own settings around the record, so
  `flotila apply -f flotila.yaml` changes only what the form changes
  (apps, databases and env groups the file leaves out are kept unless you
  pass `-prune`). **Edit and plan…** opens it on the plan page, unless
  the file has `${NAME}` placeholders or `$${` escapes (a literal `${`
  in a value), which only the CLI reads.
- **CLI**: the `flotila plan` / `flotila apply` commands for that file,
  plus `flotila env set` lines where a variable can be changed alone.
- **curl**: the API request (`PUT` to the record's route) with
  `$FLOTILA_URL` and `$FLOTILA_TOKEN`, never a real token.
- **Terraform**: a resource of the
  [Terraform provider](/guide/as-code#terraform) (`flotila_app`,
  `flotila_addon`, `flotila_project`, `flotila_env_group`). Nested
  blocks use the API's field names; settings the provider does not have
  (an app's release command and cron entries) are named in a note.

Alert rules and uptime checks are not part of `flotila.yaml`, the CLI or
the provider: their dialog shows the API request only.

**Secret values are never printed.** In `flotila.yaml` an env value
becomes `${NAME}`, which the CLI reads from its environment (the CLI tab
lists the `export NAME='<set me>'` lines); a saved value, or one the form
keeps, is `null` (keep the current value). The curl request leaves saved
and kept values out (a save without them keeps them) and has `<set me>`
for new ones; Terraform has a `sensitive` variable for every key, since the
provider sends the whole map. A value that is only a
reference (<code v-pre>${{db.URL}}</code>, <code v-pre>${{secret:vault:path#key}}</code>) is kept as it is.
A typed basic auth password is a secret like an env value (a stored one
is its hash); secret config file contents,
secret header values and secret request bodies of checks, git tokens and
heartbeat tokens are left out (a save without them keeps the stored ones).

The dialog is rendered by the server, `POST /api/as-code` (deployer, changes
nothing): `{"kind": "app", "id": "shop--production--web"}` for the saved
record, or with `"spec"` the form's body; see the
[API reference](/reference/api).

## Review before saving

Saving an existing app from its edit form first shows **Review changes**:
the server runs the same request as a dry run
(`PUT /api/apps/{id}?dry_run=true`) through every check a save makes
(validation, guardrail policies, quotas, domain and route checks, image
signatures, freezes, approvals) and stores nothing. The dialog shows:

- **What happens**: from a Nomad plan of the job the save would register,
  whether instances restart (and how many per service), are updated in
  place, start or stop, or whether nothing deploys at all (a change outside
  the job, such as a backup schedule).
- **Settings**: each setting that changes, old and new value, as in the
  [deploy history](/guide/concepts#deploy-history).
- **Environment variables**: the keys added, changed and removed (a
  service's own as `service:KEY`); values are never shown.
- **Warnings** of warn policies, an **approval** a protected environment
  would wait for, and a **freeze** in force (Save is off while the freeze
  would refuse the change).

**Back** returns to the form; **Save and deploy** (or **Send for
approval**) saves. A check that would refuse the save shows its error on
the form instead, before anything is saved. A form that creates a new
database alongside saves without the review (the database must exist for
the app's link to be checked).

The CLI has the same: `flotila env set -dry-run KEY=VALUE` (and
`env unset -dry-run`) prints what the change would do, and
`flotila plan` reviews a whole `flotila.yaml`. Dry runs are not written
to the audit log and work while the control plane is read-only.

## Concurrent edits

Two people (or a person and a script) editing the same app, database or
project do not silently overwrite each other. The edit forms remember the
version (ETag) they were filled from and save with `If-Match`; when
somebody else saved in the meantime, nothing is saved and a dialog says
so:

- **Reload** shows the current version; the edits in the form are dropped.
- **Overwrite** (app and database forms) saves the form as it is over the
  other change.
- **Save my change** (project settings, which save one setting at a time)
  applies just that setting on top of the current project.
- **Keep editing** closes the dialog and keeps the form.

The same check is open to API clients (`ETag` on GET, `If-Match` on
PUT/PATCH/DELETE, 412 on a conflict), and creating POSTs such as builds,
backups, dumps, restores, runs, imports and tokens take an
`Idempotency-Key` so a retried request runs once: see
[optimistic concurrency and idempotency keys](/reference/api#optimistic-concurrency-and-idempotency-keys).
`flotila env set` and `flotila apply` use `If-Match` too.

## Form drafts

Long forms keep a **draft** in the browser while you edit them, so a
half-filled form survives a closed tab, a reload or a click elsewhere:
the app and database forms, a new rollout, image watches, uptime checks,
deploying a template and the project's preview environments card.

- The draft is saved a moment after each change (in `localStorage`, per
  browser) and kept for 7 days. It is keyed by the form and the record,
  together with the record's version (ETag) when the form was filled.
- Opening the form again offers it: **Restore draft** puts your values
  back, **Discard** throws it away. When the record was saved since (its
  version differs), the banner says so: restoring puts your draft over the
  current version, so check it before saving.
- **Secret values are never kept**: environment variable values (the
  app's and each service's), passwords, tokens, secret config file
  contents, a backup source with its password, secret template settings
  and secret check headers or bodies stay out of the draft. The banner
  says what to enter again.
- Saving clears the draft. A conflict's **Reload** clears it too.
- Leaving a form with unsaved changes asks first: going to another page
  of the UI opens a **Leave without saving?** dialog (**Stay** or
  **Leave**; the draft is kept either way), and closing or reloading the
  tab shows the browser's own warning.

## Search and command palette

**Ctrl+K** (**⌘K** on a Mac), **/** or the search box at the top of the
sidebar opens the command palette. What you type is searched on the
server (`GET /api/search`, debounced) across projects, environments,
apps, services, domains (a domain opens its app), databases, status
pages and uptime checks, the text of app and database [notes](#notes)
(shown with the words around the match), plus users and teams for admins. Results are
exactly what the list pages would show you: a user limited to projects
or bound to some sees only theirs, a token limited to projects only those.
Matches rank exact, then prefix, then the start of a word (after `-`,
`.`, `/`, a space), then anywhere, case-insensitive; a query with `/`
also matches `project/environment/name`. At most 8 results per type are
listed.

The palette also matches its pages (overview, rollouts, logs, uptime,
users, …), creating apps and databases per environment, the theme and
sign-out. For the best app results it offers quick actions: the logs,
a shell and **Redeploy** (deployers; every instance replaced like a
deploy of the same settings, after a confirmation, through
`PATCH {"restarted": …}`), and for a postgres, mysql, mariadb or redis
database its SQL console. Arrow keys move, Enter opens, Esc closes.
With the box empty it lists your [pinned items](#pinned-and-recent-items)
first, then the **recent items** (pages and results you opened, 8, kept in
the browser's local storage; "Clear recent items" forgets them).

The same search is `flotila open TERM` in the [CLI](/guide/cli#open-in-the-browser) and
the `search` tool of the [MCP endpoint](/guide/mcp).

### Help and docs search

A small **?** beside a page's title, a card's heading or a form
section opens the matching page of these docs on flotila.dev in a new
tab (its accessible name is "Help: *topic*"). Every folded group of a
service in the app form has one (autoscaling, deploy, health, runtime,
volumes, placement), and the trickiest settings inside have their own
beside the label: scheduled scaling, new versions (canary and
blue-green), verification, start order, graceful shutdown, a custom
health check, metrics and SLOs.

The places and their docs addresses are one table,
`web/src/lib/help.js`, drawn by `HelpLink.svelte` (a form section takes
the key as `help`). The UI build checks every entry against `docs/`:
the page must exist and the anchor must be one of its headings, slugged
the way VitePress makes them (a custom `{#id}` wins, a repeated heading
gets `-1`), and every key a Svelte file names must be in the table. Renaming a docs heading that the UI links to therefore fails the
UI build; change the table with it. `node --test test/ui/help.test.mjs`
runs the same checks on their own.

The command palette also searches the docs: typing two or more letters
lists up to six matching page titles and headings under **Docs**, and
Enter opens the page at that heading on flotila.dev in a new tab. The
index (each page's title, first sentence and its second- and third-level
headings, about 45 KB) is generated from `docs/guide` and
`docs/reference` at UI build time (`web/docs-index.js`, the virtual
module `virtual:docs-index`) and loaded as its own chunk the first time
the palette opens. Nothing of it is stored in the repository; a build of
`web/` without `docs/` next to it gets an empty index, and the palette
works as before without it.

### Actions for the page you are on

On an app, a database, an environment or a project page the palette
starts with a group for that page (**This app: web**, …). Press **.**
to open the palette with that group alone (Backspace in the empty field
or the chip shows everything again). What a group holds:

- **App:** **Roll back to the previous deploy** (the newest earlier
  deploy with another image in the [deploy history](/guide/concepts):
  its build for a git app, else its image; settings stay as they are),
  **Redeploy**, **Restart** (instances restarted in place),
  **Pause**/**Resume**, **Scale** a service (a count, one PATCH), **Set an
  env variable** (`KEY=value`: one env change and a rolling deploy),
  open or copy each of its URLs, the Logs, Deploys, Shell, Builds,
  Metrics and Settings tabs, and Edit. An app that deploys another app's
  builds has no rollback here (deploy an older build of that app).
- **Database:** copy the connection command (`flotila proxy …`; for
  postgres, mysql and mariadb also `flotila addon connect …`), the SQL
  console, **Back up now**, its backups and logs, and Edit.
- **Environment / project:** a new app, a new database or an app from a
  template there (per environment on the project page).

Rollback, restart and pause ask first; scaling and env changes ask for
their value in a small dialog. Everything goes through the same API calls
as the app page, so roles, approvals of protected environments and deploy
freezes apply (a refused change says why in the dialog). Actions a viewer
may not run are not listed.

### Keyboard shortcuts

| Keys | What it does |
| --- | --- |
| **Ctrl+K** / **⌘K** | Open or close the command palette |
| **/** | Search (the palette) |
| **.** | The palette with this page's actions only |
| **?** | The list of shortcuts |
| **g** then **o** | Overview |
| **g** then **p** | Projects (on the overview) |
| **g** then **l** | Logs of this app or database, else central logs (of this project) |
| **g** then **e** | Events (of this project) |
| **g** then **s** | Settings of this app, database or project (when you may change them) |

The second key of a **g** pair must follow within a second. Shortcuts
are off while you type in a field or the terminal, with Alt, Ctrl or ⌘
held (except Ctrl/⌘K) and while a dialog is open. The list is in
`web/src/lib/shortcuts.js`; "Keyboard shortcuts" in the palette and its
footer open it too.
## The app page

An app's **Overview** starts with a summary, above any banner (a change
waiting for approval, a canary, a failed deploy), so the first screen
answers the usual questions:

- **Domains**, as links (with the service's path when it has one);
- **Instances** per service, running out of desired;
- **Last deploy**: when, who, and the commit and build or the image,
  linking to the **Deploys** tab;
- **Add-ons** it is linked to, linking to each;
- **Env**: how many variables it has (its own and its services'),
  linking to **Settings**.

The header has **Open** (the first domain) and one primary action:
**Deploy** for an app built from a repository (a new build of its
branch), **Redeploy** for an image (every instance replaced with the same
image and settings), **Resume** while it is paused. The rest is in the
**⋯** menu: *Edit settings*, *Redeploy without a build* (git apps),
*Restart in place*, *Pause…*, *Diagnose*, *Clone…*, *Save as template…* and *Export
definition (JSON)*. The environment's header works the same way (**New
app**; *New add-on*, *From a template*, *Import…*, *Dashboards*,
*Export as code* and *Project settings* in **⋯**) and so does a
database's (**Back up now** while backups are on, else **Edit**).

Below are six tabs. The open one lists its pages in a second row:

| Tab | Pages |
|---|---|
| **Overview** | Status, [Diagnose](/guide/troubleshooting) |
| **Deploys** | History, Builds (apps with a source), Release command, [Activity](#activity) |
| **Logs** | Logs, Errors |
| **Metrics** | Usage, Traffic (apps with a domain), Profiles |
| **Run** | One-off runs, Shell, Cron |
| **Settings** | Settings, Security, Backups (of volumes) |

Pages an app has no use for are left out. Each page has its own address
(`#/apps/<id>/builds`), and the docs name it by itself: "the Builds tab" is
*Deploys → Builds*.

On **Overview** the most common changes need no form: **−/+** for the
instances of a service, its size (the CPU and memory chip) and its
**Domains**. **−/+** only picks the number; *Scale to N* next to it applies
it. Each change is one deploy that **Undo** takes back.

On the **Settings** tab each card has an **Edit** link that opens the app
form at its section (`#/apps/<id>/edit?section=source|services|cron|addons|env|backup`),
and the Environment variables card changes one variable at a time
([Change one variable](/guide/env#change-one-variable)).

An empty environment offers three cards: **App**, **Template** and
**Database or service**. **Import…** below them covers a docker-compose file, a
Heroku app, a `render.yaml` and (for the project's admins) a `.env` file
into an env group; admins also get **Copy an environment**.

Under the summary come the services (instances, chips, scaling), then the domains,
the databases and the [notes](#notes). The charts are in the **Metrics**
tab (`#/apps/<id>/metrics`, `flotila open -metrics`): performance, the
[SLOs](/guide/slo), the [metrics history](#metrics-history),
[custom metrics](/guide/app-metrics) and [right-sizing](/guide/rightsizing).
Links from dashboards, the SLO list and the project's right-sizing card
open that tab; an app link without a tab (or with one it does not have)
opens the Overview.

### Activity

The **Activity** tab (`#/apps/<id>/activity`, `flotila open -activity`)
is one timeline of what happened to the app, newest first and grouped by
day:

- **deploys** with who, the job version, the image or commit and the
  settings that changed against the deploy before (`services[web].cpu`,
  `env.API_KEY`; values never), rollbacks, failed and verified deploys,
  scheduled deploys and a failed release command;
- **builds** that succeeded, failed or were skipped;
- **env** changes: the keys added, changed and removed (values never);
- **scale**, pause, resume, sleep and wake; **restarts** in place;
- **alerts** firing and resolving, **incidents** opened, acknowledged
  and resolved, **approvals** asked for and decided;
- **cron** runs that failed, **notes** edits and **other** API writes
  that name the app.

Nothing new is stored: the timeline is read from the app's deploy records,
its env history, its incidents and the [event log](/guide/events), so it
reaches as far back as they do (the last 30 deploys and env versions, the
newest 10,000 events of the cluster). The chips filter by kind, **Load
more** pages back and each item links to its detail (the Deploys, Builds
or Cron tab, the incident, the approvals). Anyone who sees the app sees its
activity; no log lines are shown. From the command line:

```sh
flotila activity -a shop/production/web            # the newest 50
flotila activity -kinds deploy,env -n 100          # only deploys and env changes
flotila activity -json                             # one page with its next cursor
```

AI agents get it through the MCP tool `app_activity`.

### Deploy progress

While a change rolls out, and for a while after, the Overview starts
with a **deploy progress** panel: one line when folded (what runs now,
how many new instances are healthy, how long it took), the steps when
opened:

- **Build** (apps built from a repository): queued, running with the
  last lines of its log, or failed; *Full build log* opens the
  **Builds** tab;
- **Approval** or **Freeze**, when the change waits for one
  ([approvals](/guide/approvals), [freezes](/guide/freezes));
- **Release command**, when the app has one;
- **Rollout**: the new version's healthy instances out of the desired
  ones per service, and for a [canary](/guide/canary) its share of the
  traffic and whether it waits for promotion;
- **Verification**, when a service has [`verify`](/guide/verification);
- **Done**, or **Failed** with why (the [explanation](/guide/concepts#why-a-deploy-failed) of
  the rollout: the kind, a hint and the last log lines) and the actions
  your role allows: *Build again*, *Retry the release*, *Retry* (a
  redeploy) and *Roll back…* (the **Deploys** tab).

The panel is read from the server (`GET /api/apps/{id}/progress`), so a
reload shows the same: every 2.5 s while something runs, every 15 s
otherwise, so a deploy started elsewhere (a push, the CLI, a rollout)
appears too. It stays 15 minutes after a successful deploy and a day after
a failed one; **×** dismisses a finished one in this browser. A screen
reader hears when a step changes, not every count. In the demo (`?mock`),
the web app of shop/production waits for its canary's promotion,
analytics/production/plausible shows a failed deploy, and a Deploy or
Redeploy runs through the steps in about 40 seconds.

### Diagnose

The **Diagnose** tab (`#/apps/<id>/diagnose`) runs [one
checklist](/guide/troubleshooting#diagnose-an-app) of what is wrong with
the app and what to do. A degraded or failing app shows a banner linking
to it; the command palette has *Diagnose* while the app is open. Each
check shows its status as an icon and a word, failures first, with the
finding, why it matters, an action link and, folded, the details;
**Run again** re-reads, **Copy as Markdown** copies the checklist for a
support ticket.

## The database page

A database's **Overview** starts with a summary too, above any banner:

- **Connect**: the Consul service apps reach it through and the variable
  a link sets (e.g. `DATABASE_URL`); deployers get the `flotila proxy`
  command (and `flotila addon connect` for PostgreSQL, MySQL and MariaDB)
  with a copy button. No password is shown here; the Connection card
  below loads credentials on request.
- **Used by**: the apps linked to it, each with the variable it reads,
  or *link one*, which opens the same dialog as **Link an app**.
- **Backups**: the newest run (OK or failed, and when), the last good
  one after a failure, the next scheduled run, the retention and PITR,
  linking to the **Backups** tab. It turns to a warning when the cluster
  has no backup repository, the newest run failed, or nothing succeeded
  within twice the schedule's interval. Read from
  `GET /api/addons/{id}/backups/status`, which looks at the backup job's
  runs and never starts restic.
- **Size**: the volumes' measured size and growth per day
  ([volume usage](/guide/volumes)) and, when the project has a quota,
  how full its volume quota is.
- **Version**: the kind and version, a [minor
  update](/guide/database-replicas#minor-version-updates) that is available or
  running, chips for replicas and the pooler, and for PostgreSQL, MySQL
  and MariaDB the [health](/guide/notifications#database-health) measurements:
  connections against `max_connections` and the largest replica lag.

The tabs are **Overview** (health, instances, connection, linked apps,
notes), **Insights** (the engine's queries or state, and Metrics with the
charts and volume sizes), **Data** (Schema, Browser, Console and Shell, as
the kind has them), **Backups**, **Logs** and, for deployers, **Settings**:
users and credentials, extensions and parameters, version updates and
upgrades, and deleting the database.

**Back up now** stays the header's primary action. Each part is read on
its own: one that fails says so and leaves the others.

## Notes

Every app and database has a **Notes** card on its overview: Markdown
for a runbook, its owners and useful links, up to 32 KiB. It is shown
with the same safe renderer as postmortems: headings, lists, bold,
italic, `code`, code blocks and `http(s)` links; HTML in the text is
shown as text, never run. Viewers of the project read it, deployers
edit it (**Edit**, with a preview) and the card shows who changed it
last and when.

Each save keeps the version before it: the last 10 are listed under
**History**, each can be viewed and restored (a restore is a new
version). Two people editing at once do not overwrite each other: the
editor saves against the version it started from and is told to reload
when someone else saved first (409).

Notes are found by the [search](#search-and-command-palette) (a match
in a note ranks below a match in a name), go with their app or
database when it is deleted, and are carried by
[projects as code](/guide/as-code) as `notes`.

API: `GET /api/apps/{id}/notes` and `PUT` with `{"text","version"}`,
`GET /api/apps/{id}/notes/versions/{n}`; the same under `/api/addons/{id}`
([API](/reference/api)).

## Comments

Deploys, builds, approval requests and incidents each have a comment
thread, so why something was deployed, rejected or rolled back stays
next to it instead of in chat:

- **Deploys tab**: open a deploy and use **Why this deploy**.
- **Builds tab**: the thread is under the selected build's log (an app
  that [deploys another app's builds](/guide/builds) shares that app's
  threads).
- **Approvals**: **Discuss** under a waiting change (and
  **Discussion** under decided ones).
- **Incident page**: **Notes and comments** under the timeline. Notes
  added to the timeline (`POST /api/oncall/incidents/{id}/notes`, as
  before) are listed in the same thread, marked *timeline note*.

Comments are not timeline entries: anyone who sees the project may
comment on an incident, while adding a timeline note stays with its
deployers. During a [lockdown](/guide/hardening#lockdown) only cluster
admins write comments, like other changes.

Comments are Markdown with the same safe renderer as [notes](#notes)
(HTML is shown as text, never run), up to 2 KiB each and 200 in a
thread. Everyone who sees the project reads and writes its threads;
you edit and delete your own comments, an admin of the project deletes
any (a deleted comment leaves a stub). A thread goes with its target:
the app's deploys and builds when the app is deleted, an incident when
it is purged, an approval request when it is cleaned up.

Write `@user` or `@team` to tell someone: each named user (a team's
members) who can see the project gets a *you were mentioned* notice (once
per comment: editing it does not tell them again)
through their [personal notifications](/guide/notifications#personal-notifications):
by email, or by the contact methods of a subscription to
`comment_mention`; quiet hours hold it like other notices. The mention
also shows in their [inbox](#inbox). Users who cannot see the project
are not told, and nothing is sent to channels. Every comment is a
`comment_added` event in the [event log](/guide/events).

From the CLI:

```sh
flotila comment -a shop/production/web -deploy 12                     # the thread
flotila comment -a shop/production/web -deploy 12 "Rolled back: @ops the cache"
flotila comment -incident shop--inc-1c09d4e8 -edit 2 "Root cause: the cache node"
flotila comment -approval ap-3f9c21a0b7d4 -delete 1
```

API: `GET /api/comments/{kind}/{id}` and `POST` with `{"text"}`,
`PATCH`/`DELETE /api/comments/{kind}/{id}/{comment}`; kind `deploy`
(id `<app>:<seq>`), `build` (`<app>:<build>`), `approval` or `incident`
([API](/reference/api)).

## Metrics history

Charts over the last hour, 6 hours, day, 7 or 15 days (about 240 points
each, refreshed every minute, hover for the values):

| Where | Charts |
|---|---|
| App page (Metrics tab) | per service: CPU (of what it reserves), memory, running instances, restarts; for services with domains, from the edge: requests per second, server errors (5xx) per second, latency (95th percentile), traffic in and out |
| Database page | CPU, memory, restarts |
| Cluster page (admins) | per node: CPU, memory and disk use; the edge in total: requests and 5xx per second, traffic in and out |

The history comes from the Prometheus that the
[app autoscaling](/guide/app-autoscaling) job (`flotila-autoscaler`, on by
default) runs: without it the charts say so and the live metrics still
work. It keeps 15 days (job variable `retention`), at most 1 GB on disk
(`retention_size`), on a sticky ephemeral disk: the history survives job
updates and restarts and moves with the allocation, but is lost with its
node. Memory and disk grow with the number of domains at the edge (the
latency histograms are the bulk, about 100 series per domain and status
code): a cluster with 50 domains stays under 10k series, around 150 MB of
memory and 500 MB of disk for 15 days. The job reserves 384 MB for
Prometheus.

The same history sizes each service's CPU and memory reservation: see
[Right-sizing](/guide/rightsizing).

To use a Prometheus of your own instead, set `FLOTILA_PROMETHEUS=host:port`
on the control plane; it must scrape what the job's Prometheus scrapes
(`deploy/jobs/autoscaler.nomad.hcl`: the Nomad agents' `/v1/metrics` and the
edge's metrics listener). The node charts need `publish_node_metrics = true`
and `prometheus_metrics = true` in the Nomad telemetry (bootstrap.sh sets
both). Per-node network traffic is not shown: Nomad does not report it; the
edge charts show the HTTP traffic. Database disk use is not measured yet.

### Deploy markers

The time charts of an app (Metrics, the custom metrics charts, Traffic and
the SLO burn rate) and of a database draw a thin dashed vertical line
wherever something changed it inside the chart's window, so a jump in
latency or memory can be put next to its cause. Hover near a line for what
it was, who did it, the job version, the image and the commit. **Markers**
next to the range picker turns them off and on; the browser remembers the
choice for every chart.

| Marker | Colour | What |
|---|---|---|
| Deploy | accent | a new job version: an image, a build or a settings change |
| Rollback | warning | a deploy of an image deployed before the previous one |
| Failed | red | a deploy that failed (or failed its verification) |
| Restart | grey | a redeploy that only restarts, or an in-place restart |
| Scale, Pause, Resume, Sleep, Wake | grey | counts or autoscaling bounds changed, the app paused or resumed, a service slept or woke |
| Change, Restore, Update, Failover, Refresh, Move | accent / warning | databases: a saved change, a restore, a minor version update, a failover, a refresh, a move to another node |

Nothing new is stored: an app's markers come from its
[deploy history](/guide/concepts) (the last 30 deploys, classified by what
changed against the deploy before) and, for older or other changes, from the
[event log](/guide/events) (10,000 events). The markers of a window come
from `GET /api/apps/{id}/markers?from=&to=` (and `/api/addons/{id}/markers`).

## Dashboards

A project can have up to 20 **dashboards**: a grid of panels that puts what
the project's apps, databases and checks already measure on one page, with
one time range for all of them. Open them with **Dashboards** on an
environment's page (`#/dashboards/<project>`). Everybody who sees the
project reads them; its deployers create, arrange and remove them.

| Panel | Shows |
|---|---|
| App metrics | one chart of an app's [metrics history](#metrics-history) (CPU, memory, instances, restarts, requests, 5xx, latency, traffic), optionally one service's line |
| Database metrics | CPU, memory or restarts of a database |
| Custom metric chart | a [saved chart](/guide/app-metrics) of an app's own metrics |
| Node metrics | CPU, memory or disk per node, or the edge's requests and traffic; loads for admins only, like the Cluster page |
| Uptime check | a check of the project: status, uptime over 24 hours, 7 and 30 days, response time, daily bars of 30 days |
| SLO | a web service's [objectives](/guide/slo): budget left and the burn rate |
| Log count | the lines of a [saved search](/guide/logs) shared with the project, or of an environment, app, service, level and text, counted over the range |
| Live usage | every service and database of the project (or one environment): instances, CPU and memory now |

**Edit** turns the grid into a layout editor: drag a panel by its header to
move it, drag its lower right corner to resize it (12 columns; the panels
below move out of the way), and use **Add panel** to pick what it shows.
The keyboard works too: focus a panel's handle and move it with the arrow
keys (Shift + arrows resizes). **Save** stores the layout; when somebody
else saved the dashboard meanwhile, the save is refused and the dialog
offers to reload it. Each panel loads on its own, shows its own error (the
API's message) and is refreshed every minute while the page is visible.

Panels name what they show by environment and name, never by a query: the
control plane builds every PromQL and LogsQL query itself from the names,
like the pages the panels come from, and only inside the dashboard's
project. Names are checked when the dashboard is saved and again whenever it
is read: a panel whose app, database, check, saved chart or search was
deleted says so and loads nothing until it is changed. Node panels are
added or changed by admins only (a deployer may still move or keep them),
and a log count needs a token's `logs` scope.

A dashboard is stored in `flotila/dashboards/<project>/<id>` (at most 50
panels and 64 KiB) and goes with the project in [`flotila.yaml`](/guide/as-code):

```yaml
dashboards:
  overview:
    title: Overview
    range: 6h
    panels:
      - {kind: app_metric, environment: production, app: web, chart: requests, x: 0, y: 0, w: 6, h: 4}
      - {kind: check, check: storefront, x: 6, y: 0, w: 6, h: 4}
      - {kind: log_count, environment: production, log: {level: error}, x: 0, y: 4, w: 12, h: 3}
```

Left out, `dashboards` keeps the project's dashboards; listed, plan and
apply create and update the ones it names, and `--prune` removes the others.
The API is in the [reference](/reference/api) (`/api/projects/{project}/dashboards`).

### TV mode

**TV mode** on a dashboard opens it full screen for a TV in the office
(`#/tv/<project>/<dashboard>`): no sidebar or header, large type that grows
with the screen's width, dark unless the address ends in `?theme=light`, the
time and date, and a strip of the project's alerts that are firing now (read
from the project's [event log](/guide/events): an alert's newest event
decides). The panels refresh themselves every minute; the dashboard and the
alerts are read again every 30 seconds. When flotila cannot be reached, a
banner says so and the page keeps the last data and retries every 10 seconds.

To show several dashboards in turn, list them in the address:
`#/tv/shop/overview?rotate=on-call,checkout&every=30s` shows `overview`,
then `on-call` and `checkout`, each for 30 seconds (`every` takes seconds
or minutes such as `2m`, between 10 seconds and an hour).

TV mode uses the session of whoever opens it: sign in on the TV's browser
with an account that sees the project, ideally one with only the viewer
role in it. **Exit** goes back to the dashboard.

## Terminal

App and database pages have a **Terminal** card: a shell (bash, else sh) in a
running instance, through `nomad alloc exec` over a websocket, with a real TTY
(resize, `top`, `vi`). Deployers can open one in apps of their projects; a
database shell is admin-only. Each session is written to the audit log with
its user, instance and duration. Images without a shell (distroless, scratch)
cannot be entered.
