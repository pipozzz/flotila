---
title: Features
description: What flotila does, with screenshots of the UI on its demo data, grouped as in the UI.
sidebar: false
aside: false
outline: false
pageClass: features-page
---

<!-- Screenshots: node docs/brand/screenshots.mjs --showcase (docs/public/screenshots/features). -->

# Features

<p class="feat-lead">What flotila does, grouped like the UI's sidebar. The screenshots are the UI on its demo data, and each card links to the guide page with the details.</p>

<nav class="feat-toc" aria-label="Groups">
<a href="#deliver">Deliver</a> <a href="#databases">Add-ons</a> <a href="#edge">Edge</a> <a href="#observe">Observe</a> <a href="#respond">Respond</a> <a href="#security">Security</a> <a href="#team">Team</a> <a href="#as-code">As code and terminal</a> <a href="#cluster">Cluster</a>
</nav>

<section class="feat-new" aria-labelledby="whats-new">
<h2 id="whats-new">What's new</h2>
<ul>
<li><a class="ver" href="https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md">0.68</a> <span>PostgreSQL 18, and <code>flotila addon backups</code> and <code>restore -all</code> for whole backups.</span> <a href="/guide/cli#restoring-a-backup">More</a></li>
<li><a class="ver" href="https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md">0.67</a> <span>A terminal UI: <code>flotila ui</code> shows apps and add-ons live, with logs, a shell, deploy and rollback by key.</span> <a href="/guide/cli#terminal-ui">More</a></li>
<li><a class="ver" href="https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md">0.66</a> <span>The CLI does what the UI does: create and edit records in your editor, <code>flotila api</code> for any API route, and JSON output everywhere.</span> <a href="/guide/cli#create-edit-and-delete">More</a></li>
<li><a class="ver" href="https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md">0.65</a> <span>Databases and services are now called add-ons, and index advice creates the missing index for you.</span> <a href="/guide/databases">More</a></li>
<li><a class="ver" href="https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md">0.64</a> <span>Cost anomalies the same day, restore drills for volume backups, and dashboards in TV mode.</span> <a href="/guide/costs">More</a></li>
<li><a class="ver" href="https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md">0.62</a> <span>HTTP caching and country rules at the edge.</span> <a href="/guide/edge">More</a></li>
</ul>
<p><a href="https://github.com/pipozzz/flotila/blob/main/CHANGELOG.md">The full changelog</a></p>
</section>

<h2 id="deliver">Deliver</h2>

<p class="feat-intro">From a push or an image to running instances, with a way back at every step.</p>

<div class="feat-grid">
<article class="feat">
<a class="feat-shot" href="/guide/builds"><img class="shot-light" src="/screenshots/features/builds-light.webp" width="964" height="600" alt="Git builds" loading="lazy"><img class="shot-dark" src="/screenshots/features/builds-dark.webp" width="964" height="600" alt="Git builds" loading="lazy"></a>
<h3><a href="/guide/builds">Git builds</a></h3>
<p>Dockerfile or Railpack builds with BuildKit on every push, from GitHub, GitLab, Gitea or any git server over SSH. Each build keeps its log and SLSA provenance, the scan adds an SBOM, and watch paths skip the builds nobody needs.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/canary"><img class="shot-light wide" src="/screenshots/features/canary-light.webp" width="964" height="520" alt="Canary and blue-green deploys" loading="lazy"><img class="shot-dark wide" src="/screenshots/features/canary-dark.webp" width="964" height="520" alt="Canary and blue-green deploys" loading="lazy"></a>
<h3><a href="/guide/canary">Canary and blue-green deploys</a></h3>
<p>A new version takes a share of the traffic at the edge and waits to be promoted; a firing alert aborts it. The deploy card follows the build, the release command and the rollout.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/concepts#deploy-history"><img class="shot-light wide" src="/screenshots/features/deploys-light.webp" width="964" height="560" alt="Deploy history" loading="lazy"><img class="shot-dark wide" src="/screenshots/features/deploys-dark.webp" width="964" height="560" alt="Deploy history" loading="lazy"></a>
<h3><a href="/guide/concepts#deploy-history">Deploy history</a></h3>
<p>Every deploy records what changed, setting by setting, and the commits between builds. Roll back to an earlier deploy or undo the last change.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/promote#release-pipelines"><img class="shot-light" src="/screenshots/features/pipeline-light.webp" width="952" height="591" alt="Release pipelines" loading="lazy"><img class="shot-dark" src="/screenshots/features/pipeline-dark.webp" width="952" height="591" alt="Release pipelines" loading="lazy"></a>
<h3><a href="/guide/promote#release-pipelines">Release pipelines</a></h3>
<p>Images move from one environment to the next on their own after a soak time with no firing alert, a passed verification and the SLO burn under a limit.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/approvals"><img class="shot-light" src="/screenshots/features/approvals-light.webp" width="964" height="620" alt="Deploy approvals" loading="lazy"><img class="shot-dark" src="/screenshots/features/approvals-dark.webp" width="964" height="620" alt="Deploy approvals" loading="lazy"></a>
<h3><a href="/guide/approvals">Deploy approvals</a></h3>
<p>Changes to a protected environment wait for one to three approvers, and approving replays the request exactly as it was asked. Freezes hold deploys in set windows.</p>
</article>
</div>

<p class="feat-more"><b>Also:</b> <a href="/guide/previews">Pull request and branch previews</a> · <a href="/guide/templates">Templates</a> · <a href="/guide/deploy-button">Deploy button</a> · <a href="/guide/github">GitHub</a> · <a href="/guide/gitlab">GitLab and Gitea</a> · <a href="/guide/registries">Private registries</a> · <a href="/guide/rollouts">Rollouts and image watches</a> · <a href="/guide/promote">Compare, promote and clone</a> · <a href="/guide/verification">Deploy verification</a> · <a href="/guide/scheduled-deploys">Scheduled deploys</a> · <a href="/guide/freezes">Deploy freezes</a> · <a href="/guide/env">Env groups and references</a> · <a href="/guide/config-files">Config files</a> · <a href="/guide/sidecars">Sidecar and init tasks</a> · <a href="/guide/cron">Cron jobs</a> · <a href="/guide/app-autoscaling">App autoscaling</a> · <a href="/guide/scheduled-scaling">Scheduled scaling</a> · <a href="/guide/sleeping">Sleeping idle apps</a> · <a href="/guide/pausing">Pausing and archiving</a> · <a href="/guide/bulk-actions">Bulk actions</a> · <a href="/guide/import">Imports from Heroku, Render, Kubernetes</a></p>

<h2 id="databases">Add-ons: databases and services</h2>

<p class="feat-intro">Postgres, MySQL, MariaDB, MongoDB, Redis, Valkey, ClickHouse and libSQL, plus S3, NATS, RabbitMQ, Qdrant, Meilisearch and Redpanda, with backups and the tools to look inside.</p>

<div class="feat-grid">
<article class="feat">
<a class="feat-shot" href="/guide/database-insights"><img class="shot-light" src="/screenshots/features/insights-light.webp" width="964" height="600" alt="Query insights" loading="lazy"><img class="shot-dark" src="/screenshots/features/insights-dark.webp" width="964" height="600" alt="Query insights" loading="lazy"></a>
<h3><a href="/guide/database-insights">Query insights</a></h3>
<p>The slowest and most frequent queries, the largest tables, unused indexes and open connections you can cancel. Also for MySQL, MariaDB, MongoDB and Redis.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/database-insights#sql-console"><img class="shot-light" src="/screenshots/features/console-light.webp" width="964" height="640" alt="SQL console" loading="lazy"><img class="shot-dark" src="/screenshots/features/console-dark.webp" width="964" height="640" alt="SQL console" loading="lazy"></a>
<h3><a href="/guide/database-insights#sql-console">SQL console</a></h3>
<p>Queries run in the primary as a read-only role; an admin of the project can tick Allow writes. Every query lands in the audit log, and Explain draws the plan as a tree.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/database-insights#schema-browser"><img class="shot-light" src="/screenshots/features/schema-light.webp" width="964" height="640" alt="Schema browser" loading="lazy"><img class="shot-dark" src="/screenshots/features/schema-dark.webp" width="964" height="640" alt="Schema browser" loading="lazy"></a>
<h3><a href="/guide/database-insights#schema-browser">Schema browser</a></h3>
<p>Schemas and tables with row estimates and sizes, then a table&#x27;s columns, indexes, checks and foreign keys both ways.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/database-backups"><img class="shot-light" src="/screenshots/features/backups-light.webp" width="964" height="640" alt="Backups you can restore" loading="lazy"><img class="shot-dark" src="/screenshots/features/backups-dark.webp" width="964" height="640" alt="Backups you can restore" loading="lazy"></a>
<h3><a href="/guide/database-backups">Backups you can restore</a></h3>
<p>restic backups to S3-compatible storage with retention, a copy in a second repository, pinned snapshots, and an alert when a backup is much smaller or slower than usual.</p>
</article>
</div>

<p class="feat-more"><b>Also:</b> <a href="/guide/database-engines">Engines and extensions</a> · <a href="/guide/database-services">S3, NATS, RabbitMQ and other services</a> · <a href="/guide/database-replicas">Replicas, failover and a pooler</a> · <a href="/guide/database-replicas#point-in-time-recovery">Point-in-time recovery</a> · <a href="/guide/database-replicas#major-version-upgrades">Major and minor version upgrades</a> · <a href="/guide/database-users">Database users and temporary credentials</a> · <a href="/guide/database-backups#restore-drills">Restore drills</a> · <a href="/guide/database-backups#restoring-single-tables">Restoring single tables</a> · <a href="/guide/database-backups#dumps">Dumps</a> · <a href="/guide/database-backups#importing-an-external-database">Importing an external database</a> · <a href="/guide/database-insights#maintenance">Maintenance: vacuum, analyze, reindex</a> · <a href="/guide/volumes">Volumes and their backups</a> · <a href="/guide/disaster-recovery">Disaster recovery</a></p>

<h2 id="edge">Edge</h2>

<p class="feat-intro">Caddy on the edge nodes takes the traffic, so requests never pass through flotila.</p>

<div class="feat-grid">
<article class="feat">
<a class="feat-shot" href="/guide/edge"><img class="shot-light" src="/screenshots/features/edge-light.webp" width="964" height="680" alt="Edge nodes and TLS" loading="lazy"><img class="shot-dark" src="/screenshots/features/edge-dark.webp" width="964" height="680" alt="Edge nodes and TLS" loading="lazy"></a>
<h3><a href="/guide/edge">Edge nodes and TLS</a></h3>
<p>Routes go to healthy instances only, and certificates come from Let&#x27;s Encrypt or your own upload. The Edge page checks every domain with a TLS handshake.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/edge#access-control"><img class="shot-light" src="/screenshots/features/edge-routes-light.webp" width="972" height="700" alt="Rules per route" loading="lazy"><img class="shot-dark" src="/screenshots/features/edge-routes-dark.webp" width="972" height="700" alt="Rules per route" loading="lazy"></a>
<h3><a href="/guide/edge#access-control">Rules per route</a></h3>
<p>Rate limits, a WAF with the OWASP Core Rule Set, CORS, security headers, redirects and rewrites, body limits and client certificates, set per service.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/domains"><img class="shot-light" src="/screenshots/features/domains-light.webp" width="952" height="700" alt="Custom domains" loading="lazy"><img class="shot-dark" src="/screenshots/features/domains-dark.webp" width="952" height="700" alt="Custom domains" loading="lazy"></a>
<h3><a href="/guide/domains">Custom domains</a></h3>
<p>A TXT record proves a domain belongs to the project; a wildcard is proven at its apex. flotila can also keep the A records at your DNS provider.</p>
</article>
</div>

<p class="feat-more"><b>Also:</b> <a href="/guide/edge#tcp-and-udp-services">TCP and UDP services</a> · <a href="/guide/edge#routing">Path routing</a> · <a href="/guide/edge#access-control">Sign-in in front of an app</a> · <a href="/guide/domains#the-apps-domain">The apps domain</a> · <a href="/guide/domains#registration-expiry">Registration expiry</a> · <a href="/guide/sleeping">Sleeping idle apps</a> · <a href="/guide/badges">Status badges</a></p>

<h2 id="observe">Observe</h2>

<p class="feat-intro">Logs, traces, metrics and profiles of every app, in one place and scoped to the projects you see.</p>

<div class="feat-grid">
<article class="feat">
<a class="feat-shot" href="/guide/logs"><img class="shot-light" src="/screenshots/features/logs-light.webp" width="964" height="640" alt="Central logs" loading="lazy"><img class="shot-dark" src="/screenshots/features/logs-dark.webp" width="964" height="640" alt="Central logs" loading="lazy"></a>
<h3><a href="/guide/logs">Central logs</a></h3>
<p>The output of every app and database, kept after the instances are gone. Search, live tail, and saved searches that turn into alerts.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/tracing"><img class="shot-light wide" src="/screenshots/features/traces-light.webp" width="964" height="420" alt="Tracing" loading="lazy"><img class="shot-dark wide" src="/screenshots/features/traces-dark.webp" width="964" height="420" alt="Tracing" loading="lazy"></a>
<h3><a href="/guide/tracing">Tracing</a></h3>
<p>OpenTelemetry spans in a waterfall, with log lines linked by trace ID. Deploys set the OTEL_* env while the collector runs.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/profiling"><img class="shot-light" src="/screenshots/features/profiles-light.webp" width="964" height="640" alt="Continuous profiling" loading="lazy"><img class="shot-dark" src="/screenshots/features/profiles-dark.webp" width="964" height="640" alt="Continuous profiling" loading="lazy"></a>
<h3><a href="/guide/profiling">Continuous profiling</a></h3>
<p>Pyroscope collects CPU and memory profiles; the Profiles tab draws a flame graph and compares two time ranges.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/traffic"><img class="shot-light" src="/screenshots/features/traffic-light.webp" width="964" height="640" alt="Traffic analytics" loading="lazy"><img class="shot-dark" src="/screenshots/features/traffic-dark.webp" width="964" height="640" alt="Traffic analytics" loading="lazy"></a>
<h3><a href="/guide/traffic">Traffic analytics</a></h3>
<p>Requests, status classes, latency, top paths and referrers per app, read from the edge&#x27;s access log. Nothing to add to the app.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/ui#dashboards"><img class="shot-light" src="/screenshots/features/dashboards-light.webp" width="964" height="700" alt="Dashboards" loading="lazy"><img class="shot-dark" src="/screenshots/features/dashboards-dark.webp" width="964" height="700" alt="Dashboards" loading="lazy"></a>
<h3><a href="/guide/ui#dashboards">Dashboards</a></h3>
<p>A project&#x27;s own grid of panels: metrics history, custom app metrics, checks, SLOs, log counts and live usage, arranged by dragging.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/logs#error-tracking"><img class="shot-light wide" src="/screenshots/features/errors-light.webp" width="964" height="240" alt="Error tracking" loading="lazy"><img class="shot-dark wide" src="/screenshots/features/errors-dark.webp" width="964" height="240" alt="Error tracking" loading="lazy"></a>
<h3><a href="/guide/logs#error-tracking">Error tracking</a></h3>
<p>Error lines and stack traces grouped by exception and top frames, with hourly counts, the version that introduced them and an alert for new ones and regressions.</p>
</article>
</div>

<p class="feat-more"><b>Also:</b> <a href="/guide/service-map">Service map</a> · <a href="/guide/ui#metrics-history">Metrics history</a> · <a href="/guide/app-metrics">Custom app metrics</a> · <a href="/guide/slo">Service level objectives</a> · <a href="/guide/log-drains">Log drains</a> · <a href="/guide/dora">DORA metrics</a> · <a href="/guide/rightsizing">Right-sizing</a> · <a href="/guide/tracing#traces-of-the-control-plane">Traces of the control plane</a> · <a href="/guide/events">Events</a></p>

<h2 id="respond">Respond</h2>

<p class="feat-intro">Alerts, on-call paging, incidents, uptime checks and status pages.</p>

<div class="feat-grid">
<article class="feat">
<a class="feat-shot" href="/guide/notifications#incident-timelines-and-postmortems"><img class="shot-light" src="/screenshots/features/incidents-light.webp" width="964" height="640" alt="Incidents" loading="lazy"><img class="shot-dark" src="/screenshots/features/incidents-dark.webp" width="964" height="640" alt="Incidents" loading="lazy"></a>
<h3><a href="/guide/notifications#incident-timelines-and-postmortems">Incidents</a></h3>
<p>Each incident&#x27;s timeline of pages, escalations, acknowledgements and notes, postmortems, and response times per project.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/notifications#on-call-and-escalation"><img class="shot-light" src="/screenshots/features/oncall-light.webp" width="964" height="820" alt="On-call" loading="lazy"><img class="shot-dark" src="/screenshots/features/oncall-dark.webp" width="964" height="820" alt="On-call" loading="lazy"></a>
<h3><a href="/guide/notifications#on-call-and-escalation">On-call</a></h3>
<p>Schedules with layers and overrides, escalation policies, acknowledgement in the UI or from a link, and a calendar feed of your own shifts.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/uptime"><img class="shot-light wide" src="/screenshots/features/uptime-light.webp" width="964" height="540" alt="Uptime checks" loading="lazy"><img class="shot-dark wide" src="/screenshots/features/uptime-dark.webp" width="964" height="540" alt="Uptime checks" loading="lazy"></a>
<h3><a href="/guide/uptime">Uptime checks</a></h3>
<p>HTTP, TCP, DNS and multi-step checks from the control plane or from every edge node, TLS certificate expiry, and heartbeats for jobs.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/uptime#status-pages"><img class="shot-light" src="/screenshots/features/status-page-light.webp" width="964" height="680" alt="Status pages" loading="lazy"><img class="shot-dark" src="/screenshots/features/status-page-dark.webp" width="964" height="680" alt="Status pages" loading="lazy"></a>
<h3><a href="/guide/uptime#status-pages">Status pages</a></h3>
<p>Public or private status pages with incidents, scheduled maintenance, subscribers, feeds and your own domain.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/troubleshooting#diagnose-an-app"><img class="shot-light" src="/screenshots/features/diagnose-light.webp" width="964" height="640" alt="Diagnose an app" loading="lazy"><img class="shot-dark" src="/screenshots/features/diagnose-dark.webp" width="964" height="640" alt="Diagnose an app" loading="lazy"></a>
<h3><a href="/guide/troubleshooting#diagnose-an-app">Diagnose an app</a></h3>
<p>One click checks instances, the last deploy, health, memory, CPU, the edge, databases, env and alerts, and says what to do about what it finds.</p>
</article>
</div>

<p class="feat-more"><b>Also:</b> <a href="/guide/notifications#alerts">Alerts and silences</a> · <a href="/guide/notifications#channels">Notification channels</a> · <a href="/guide/notifications#digests">Digests</a> · <a href="/guide/notifications#inbound-alerts">Inbound alerts</a> · <a href="/guide/runbooks">Runbooks</a> · <a href="/guide/notifications#personal-notifications">Personal notifications and inbox</a> · <a href="/guide/concepts#why-a-deploy-failed">Why a deploy failed</a> · <a href="/guide/troubleshooting">Troubleshooting</a></p>

<h2 id="security">Security</h2>

<p class="feat-intro">Image scans, a security checklist per app, policies and access reviews.</p>

<div class="feat-grid">
<article class="feat">
<a class="feat-shot" href="/guide/scanning"><img class="shot-light" src="/screenshots/features/security-light.webp" width="964" height="640" alt="Image scanning" loading="lazy"><img class="shot-dark" src="/screenshots/features/security-dark.webp" width="964" height="640" alt="Image scanning" loading="lazy"></a>
<h3><a href="/guide/scanning">Image scanning</a></h3>
<p>Trivy scans the apps&#x27; images inside the cluster and keeps an SBOM of each; a deploy policy can block images above a severity.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/security-checklist"><img class="shot-light" src="/screenshots/features/security-checklist-light.webp" width="972" height="640" alt="Security checklist" loading="lazy"><img class="shot-dark" src="/screenshots/features/security-checklist-dark.webp" width="972" height="640" alt="Security checklist" loading="lazy"></a>
<h3><a href="/guide/security-checklist">Security checklist</a></h3>
<p>A score per app: non-root, read-only root filesystem, dropped capabilities, pinned or signed images, the last scan, committed secrets. Safe fixes apply in one click.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/access#access-review"><img class="shot-light" src="/screenshots/features/access-review-light.webp" width="952" height="700" alt="Access review" loading="lazy"><img class="shot-dark" src="/screenshots/features/access-review-dark.webp" width="952" height="700" alt="Access review" loading="lazy"></a>
<h3><a href="/guide/access#access-review">Access review</a></h3>
<p>Everyone and everything that can touch a project, flagged when unused for 90 days, without two-factor or never expiring. Export it as CSV and mark it reviewed.</p>
</article>
</div>

<p class="feat-more"><b>Also:</b> <a href="/guide/signatures">Image signatures and provenance</a> · <a href="/guide/policies">Guardrail policies</a> · <a href="/guide/hardening">Hardening</a> · <a href="/guide/hardening#two-person-rule">Two-person rule</a> · <a href="/guide/hardening#lockdown">Lockdown</a> · <a href="/guide/network-isolation">Network isolation between projects</a> · <a href="/guide/access">Just-in-time access</a> · <a href="/guide/terminal-recording">Terminal recording</a> · <a href="/guide/builds#secret-scanning">Secret scanning of builds</a> · <a href="/guide/hardening#jobs-changed-outside-flotila">Jobs changed outside flotila</a></p>

<h2 id="team">Team</h2>

<p class="feat-intro">Roles per project, sign-in that fits your company, and a record of every change.</p>

<div class="feat-grid">
<article class="feat">
<a class="feat-shot" href="/guide/sign-in"><img class="shot-light wide" src="/screenshots/features/users-light.webp" width="964" height="560" alt="Users, roles and SSO" loading="lazy"><img class="shot-dark wide" src="/screenshots/features/users-dark.webp" width="964" height="560" alt="Users, roles and SSO" loading="lazy"></a>
<h3><a href="/guide/sign-in">Users, roles and SSO</a></h3>
<p>Viewer, deployer and admin per project or team. Passkeys, two-factor, OpenID Connect, GitHub and SAML sign-in, and SCIM provisioning.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/events"><img class="shot-light" src="/screenshots/features/events-light.webp" width="964" height="640" alt="Event log and audit streaming" loading="lazy"><img class="shot-dark" src="/screenshots/features/events-dark.webp" width="964" height="640" alt="Event log and audit streaming" loading="lazy"></a>
<h3><a href="/guide/events">Event log and audit streaming</a></h3>
<p>Deploys, builds, alerts and every API write in a hash-chained log with what changed in each write, streamed to syslog, S3 or an HTTP endpoint.</p>
</article>
</div>

<p class="feat-more"><b>Also:</b> <a href="/guide/sign-in#roles-in-projects-and-teams">Teams and roles in projects</a> · <a href="/guide/sign-in#invites">Invites</a> · <a href="/guide/sign-in#token-scopes">API token scopes</a> · <a href="/guide/sign-in#token-expiry">Token expiry and IP allowlists</a> · <a href="/guide/sign-in#step-up-re-authentication">Step-up re-authentication</a> · <a href="/guide/sign-in#dormant-accounts-and-unused-tokens">Dormant accounts</a> · <a href="/guide/approvals">Deploy approvals</a> · <a href="/guide/trash">Trash for deleted apps</a></p>

<h2 id="as-code">As code and in the terminal</h2>

<p class="feat-intro">The UI, the CLI, Terraform and a YAML file all go through the same API.</p>

<div class="feat-term">
<TerminalUi />
<h3><a href="/guide/cli#terminal-ui">Terminal UI</a></h3>
<p><code>flotila ui</code> lists projects, apps and add-ons with live state, CPU and memory. One key opens logs, a shell or the app in the browser, deploys or rolls back; deploys and rollbacks ask first.</p>
</div>

<div class="feat-grid">
<article class="feat">
<a class="feat-shot" href="/guide/ui#show-as-code"><img class="shot-light" src="/screenshots/features/show-as-code-light.webp" width="632" height="724" alt="Show as code" loading="lazy"><img class="shot-dark" src="/screenshots/features/show-as-code-dark.webp" width="632" height="724" alt="Show as code" loading="lazy"></a>
<h3><a href="/guide/ui#show-as-code">Show as code</a></h3>
<p>Any app, database or form as flotila.yaml, CLI commands, curl or Terraform, with secret values left out.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/as-code"><img class="shot-light" src="/screenshots/features/plan-light.webp" width="964" height="680" alt="Plan and apply" loading="lazy"><img class="shot-dark" src="/screenshots/features/plan-dark.webp" width="964" height="680" alt="Plan and apply" loading="lazy"></a>
<h3><a href="/guide/as-code">Plan and apply</a></h3>
<p>A flotila.yaml shows what it would change before anything changes. GitOps follows the file in a repository and comments the plan on pull requests.</p>
</article>
</div>

<p class="feat-more"><b>Also:</b> <a href="/guide/gitops">GitOps</a> · <a href="/guide/as-code#terraform">Terraform provider</a> · <a href="/guide/cli">The CLI</a> · <a href="/guide/cli#scripts">JSON and exit codes for scripts</a> · <a href="/guide/cli#calling-the-api">Any API route from the CLI</a> · <a href="/guide/ci">Keyless deploys from CI</a> · <a href="/guide/mcp">MCP for AI agents</a> · <a href="/guide/as-code#from-docker-compose">From docker-compose</a> · <a href="/guide/import">Imports from Heroku, Render, Kubernetes</a> · <a href="/reference/api">HTTP API</a></p>

<h2 id="cluster">Cluster</h2>

<p class="feat-intro">Nodes, health checks, capacity, autoscaling and costs of your own servers.</p>

<div class="feat-grid">
<article class="feat">
<a class="feat-shot" href="/guide/cluster"><img class="shot-light" src="/screenshots/features/cluster-light.webp" width="964" height="640" alt="Cluster health" loading="lazy"><img class="shot-dark" src="/screenshots/features/cluster-dark.webp" width="964" height="640" alt="Cluster health" loading="lazy"></a>
<h3><a href="/guide/cluster">Cluster health</a></h3>
<p>Nodes, Raft servers and the platform&#x27;s health checks (certificates, disks, backups, components), each with what to do about it.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/cluster#capacity"><img class="shot-light wide" src="/screenshots/features/capacity-light.webp" width="972" height="354" alt="Capacity" loading="lazy"><img class="shot-dark wide" src="/screenshots/features/capacity-dark.webp" width="972" height="354" alt="Capacity" loading="lazy"></a>
<h3><a href="/guide/cluster#capacity">Capacity</a></h3>
<p>What each node pool has left, its largest free node and when it fills at the current growth. A save warns before a deploy that will not fit.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/autoscaling"><img class="shot-light wide" src="/screenshots/features/autoscaling-light.webp" width="964" height="560" alt="Cluster autoscaling" loading="lazy"><img class="shot-dark wide" src="/screenshots/features/autoscaling-dark.webp" width="964" height="560" alt="Cluster autoscaling" loading="lazy"></a>
<h3><a href="/guide/autoscaling">Cluster autoscaling</a></h3>
<p>Hetzner Cloud servers or DigitalOcean droplets join a node pool when it runs out of room and leave when it is idle.</p>
</article>
<article class="feat">
<a class="feat-shot" href="/guide/costs"><img class="shot-light wide" src="/screenshots/features/costs-light.webp" width="952" height="250" alt="Cost estimates" loading="lazy"><img class="shot-dark wide" src="/screenshots/features/costs-dark.webp" width="952" height="250" alt="Cost estimates" loading="lazy"></a>
<h3><a href="/guide/costs">Cost estimates</a></h3>
<p>Reserved and used cost per project, environment and app from your server prices, with budgets, alerts and monthly reports.</p>
</article>
</div>

<p class="feat-more"><b>Also:</b> <a href="/guide/install">Install</a> · <a href="/guide/production">Running in production</a> · <a href="/guide/upgrading">Upgrading</a> · <a href="/guide/components">Components</a> · <a href="/guide/placement">Placement and node pools</a> · <a href="/guide/cluster#scheduled-maintenance">Scheduled node maintenance</a> · <a href="/guide/concepts#quotas-and-usage">Quotas and usage</a> · <a href="/guide/costs#idle-apps">Idle apps</a> · <a href="/guide/disaster-recovery">Disaster recovery</a></p>

<p class="feat-end">Missing something? The <a href="/guide/getting-started">tutorial</a> gets you from a bare server to an app with a database in about fifteen minutes, and the <a href="https://github.com/pipozzz/flotila/issues">issues</a> are where new features are planned.</p>
