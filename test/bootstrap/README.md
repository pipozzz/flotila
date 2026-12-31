# bootstrap.sh test nodes

`deploy/bootstrap.sh` turns bare servers into a cluster. To test it without
renting servers, each "server" here is a privileged Debian container with
systemd and nothing else installed; bootstrap.sh installs Docker, Nomad,
Consul and flotila inside it from the vendor repositories, as on a real VPS.

```sh
test/bootstrap/up.sh                 # bs1 first node, bs2 + bs3 join as servers, bs4 as a client
NODES=1 test/bootstrap/up.sh         # only the first node
BASE=ubuntu:24.04 test/bootstrap/up.sh
test/bootstrap/down.sh
test/bootstrap/autoscale.sh          # after up.sh: fake Hetzner API for cluster autoscaling
test/bootstrap/edgedns.sh            # after up.sh (3+ nodes): edge DNS against a fake Cloudflare API
test/bootstrap/crowdsec.sh           # after up.sh: CrowdSec at the edge (ban by a scan, 403, unblock, manual block)
test/bootstrap/cluster.sh            # after up.sh (NODES=3): cluster page API, join, drain, remove
test/bootstrap/netiso.sh             # after up.sh (NODES=3): network isolation off/audit/enforce between two projects
test/bootstrap/storage.sh            # alone, without up.sh: the join command of a shared storage database server on a bare machine
test/bootstrap/security.sh           # after up.sh (NODES=1 is enough): outbound guard, capped tokens,
                                     # SQL console client commands, cp uploads, terminal recording
test/bootstrap/upgrade.sh            # after up.sh (NODES=4 NOMAD_VERSION=2.1.0 CONSUL_VERSION=2.1.0): rolling upgrades
test/bootstrap/upgrade-release.sh    # alone: two servers on release FROM (0.26.0), upgraded to VIA (0.27.0),
                                     # then to the checkout, while a probe requests an app through the edge
test/bootstrap/fresh.sh              # alone: three servers as a new user builds them (backups, registry,
                                     # an uploaded site built and run on every node, edge, --rotate-token)
test/bootstrap/hostbinds.sh          # alone: one node without Docker bind mounts: a volume backed up and
                                     # restored through its alias, volume usage, --host-binds (LOGS_MAX_DISK_MB=1000 on a small disk)
test/bootstrap/upgrade-binds.sh      # alone: two servers on release FROM (0.31.0) with an app's volume backups,
                                     # postgres, central logs and CrowdSec, upgraded node by node to the checkout
                                     # (no bind mounts): groups, health check, alias backups, an old snapshot restored
test/bootstrap/single.sh             # alone (not after up.sh): one node with only a public address:
                                     # preflight, single-node mode on flotila0, summary, restart, --private-ip
```

- Network `10.88.0.0/24` (bs1 = 10.88.0.11 …; not n1…: test/ha uses those names). The checkout is mounted
  read-only at `/root/flotila` (`--src`); the flotila images are built from
  it and pushed to a local registry (10.88.0.50, host port 35000), which
  nodes reach as `127.0.0.1:5000` through a socat unit, so no release or
  GHCR access is needed. Everything else (Docker, HashiCorp apt
  repo, Caddy's ACME) needs internet.
- Re-running bootstrap.sh on a node must change nothing:
  `docker exec bs1 sh /root/flotila/deploy/bootstrap.sh` (the checkout is
  mounted, so edits apply without rebuilding).
- Join command with a fresh introduction token:
  `docker exec bs1 sh /root/flotila/deploy/bootstrap.sh --join-command`.
- Nomad CLI on a node: `docker exec -it bs1 bash -l` (sets `NOMAD_ADDR`
  and `NOMAD_CACERT`), then
  `export NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token)`.

## Results (2026-12-24, CrowdSec agent waits for the Local API (#650), `crowdsec.sh`; Debian 12, Nomad 2.1.1, Consul 2.1.1)

`NODES=1 LOGS_MAX_DISK_MB=1000 up.sh` (`BS1_ARGS=--skip-preflight` on a host with 7.8 GB free), then `crowdsec.sh` twice from a clean state.

| Scenario | Result |
|---|---|
| `PUT /api/crowdsec` | the agent's prestart `wait-lapi` waited 15 s for the Local API in Consul and exited 0; the agent started once: `Total Restarts = 0`, no failed allocation (new check in the script) |
| Ban | the agent read the edge's lines after 15 s, the scan banned at once (`http-probing`, `http-admin-interface-probing`), 403; unblock, manual block and turn-off OK, both runs |
| Not covered | the Local API moving to another node (the agent's wrapper waits for the URL instead of exiting: one node only) |

## Results (2026-12-24, upgrading v0.31.0 to no bind mounts, `upgrade-binds.sh`; Debian 12, Nomad 2.1.1, Consul 2.1.1)

Two servers from v0.31.0's bootstrap.sh (`LOGS_MAX_DISK_MB=1000`), an app with `backup.kind: volumes` (busybox writing `/data/f`), postgres with backups, central logs and CrowdSec; then the checkout's bootstrap.sh on bs1, then on bs2 (#639).

| Scenario | Result |
|---|---|
| v0.31.0 | binds on both nodes; log collector `collector` and CrowdSec `agent` on both; the backup binds the volume's host path; app and database snapshots |
| bs1 re-run (15 s) | every replica on the checkout, bs1 without binds, bs2 still with; `host_binds` warn; bs1 runs `collector-docker-volume` + `agent-docker-volume`, bs2 still the bind groups |
| bs2 re-run (4 s) | `host_binds` ok; both nodes on the `*-docker-volume` groups; CrowdSec healthy with 2 agents |
| Apps | the app's and the database's allocations from before the upgrade still running; the row there |
| Volume backup | re-rendered with the alias `flotila-vol-<id>`, no bind; a new snapshot at the same path `/data/files/data/f` (one path set for old and new), the old snapshot still listed; database backup runs |
| Restore of the snapshot taken on v0.31.0 | succeeded, the file back to v1 |
| Found and fixed | (1) CrowdSec's jobs were registered only by `PUT /api/crowdsec`, so the agents kept v0.31's bind-only group and failed once binds were off: they are now in the platform jobs' re-render (spec hash in their meta). (2) After bs2's re-run Nomad started the `*-docker-volume` groups there but left the old `collector` and `agent` allocations running (a node meta change does not stop allocations of a system job's group whose constraint no longer holds): two collectors storing every line twice. The re-render tick now stops such an allocation once the node runs its own group (stopped about 4 min after). (3) The alias of bs2's volume, created right after bs2's client restarted, was still `pending` after the 5 s `ensureAlias` waited: the run failed and the backup job kept its bind for the 30-minute retry, so the first backup after the upgrade failed. It now waits up to 30 s |
| Notes | above 90% host disk Nomad removes finished allocations at once and the backup listing fails ("the allocation's files are gone"): run it with free space |

## Results (2026-12-23, security checks of v0.27, `security.sh`; Debian 12, Nomad 2.1.1, Consul 2.1.1)

One node (`NODES=1 LOGS_MAX_DISK_MB=1000 up.sh`), central logs on; 107 checks ok on a fresh cluster with the fix below. Targets: a busybox httpd in bs1's Docker on the host network, reached on bs1's private address, on loopback and on 203.0.113.10 (a public-looking address on bs1's loopback that redirects with 302).

| Scenario | Result |
|---|---|
| Outbound guard, default | a project webhook, an http and a tcp uptime check and a log drain at 10.88.0.11 refused with 422 "a private network; an admin can allow it…"; a check of 203.0.113.10 redirecting to 10.88.0.11 saved, its run down with the same reason |
| `outbound_private` webhooks, checks, log_drains | all four saved; the webhook's test delivery answered 200, both checks up, the drain's test send ok, the redirect followed (up) |
| Still refused with them allowed | 127.0.0.1, 169.254.169.254, Nomad 4646/4647 and Consul 8500/8300/8301 (webhook, http and tcp check, http and syslog drain): 422; redirects from 203.0.113.10 to loopback, the metadata address and Nomad's port: down, each with its reason |
| Redirect from a public address | covered without the internet by the address on bs1's loopback; DNS rebinding (a name that changes) not covered here (netguard's unit tests) |
| Tokens | a deployer-capped token and a project-limited token get 403 creating a token (also a viewer one); a token made by a 1 h token without an expiry gets the parent's expiry (also through `/api/users/{self}/tokens`), a 30-day one 422 |
| SQL console | postgres: `\! id`, `\d`, `\c`, `\copy`, `\o`, `\i`, with leading spaces or a newline: 422; `SELECT 1; \! id` sent to the server, not run; mariadb: `system id`, `SYSTEM id;`, `pager cat`, `tee /tmp/x`, `\!`, `\P`, `\T`, a second line `system id`/`pager cat`: 422; `SELECT 1; system id` not run; SELECTs answer |
| cp | upload of a plain file 200; tars with `../x`, `a/../../x`, `/tmp/abs-escape`, a symlink to `/etc` (absolute and `../../etc`) with a file under it, a hard link to `../../etc/passwd`: 422, nothing written outside the target; GET download and `flotila cp` both ways work |
| Terminal recording | `terminal.require_recording` with central logs: `flotila exec` runs, "this session is recorded", a `terminal_session` event; `flotila-logs` stopped: exec 412 at once; started again |
| Found and fixed | log drains answered 500 "saved, but the collector's config: 403 (Permission denied)", and a database dump 403: the control plane's ACL policy (`deploy/acl/flotila-cp.hcl`) had no `flotila-system` paths for the log collector's variable nor for dump, import, upgrade and pin jobs (the integration test runs without ACLs). Added; `TestControlPlanePolicyVariablePaths` checks each variable the control plane writes against the policy |
| Notes | the first mariadb `SELECT 1` right after the database started once answered 200 without rows (not reproduced in 20 later tries; the script waits for the row) |

## Results (2026-12-23, network isolation, `netiso.sh`; Debian 12, Nomad 2.1.1, Consul 2.1.1)

| Scenario | Result |
|---|---|
| Two projects (nginx web linked to its redis), a job in `flotila-system`, an unknown job in `default`; caches and webs spread over bs1-bs3 | dry run lists both projects, the unknown job and its warning; with off every connection reaches |
| Audit | every node applied in 3-15 s; every connection still reaches; the agents reported 18 + 9 connections that enforce would drop within their 2-minute report |
| Enforce | every node applied in 3 s; a web to the other project's redis and the unknown job time out (same node and across nodes); own links, the platform job and the edge (200) keep working; 22 rules on the cache's node |
| A new deployment of a web | its first connection to its redis succeeds (the classification window did not show) |
| `systemctl restart docker` on the cache's node | the hook back at once, the restarted cache reachable from its own project, still not from the other |
| Off | every node off in 3 s, no `FLOTILA-ISO` rule left on any node, cross-project connections reach again |
| Notes | one audit run saw the unknown job's connection fail once (not repeated in three later runs); three Docker restarts within 30 min exhaust a database's restart attempts (Nomad's policy, not isolation), so the script warns |

## Results (2026-12-23, v0.28 isolation changes; Debian 12, Nomad 2.1.1, Consul 2.1.1)

Run on main with the join token (#572) and management token (#578) branches merged in.

| Scenario | Result |
|---|---|
| `fresh.sh`: three servers as a new user builds them | everything passed except the Raft snapshot, which failed in the new `flotila-ops` job (below); after the fix the forced run's `save` and `upload` tasks both exit 0 |
| `upgrade-release.sh` `FROM=0.26.0 VIA=0.27.0`, then the checkout | every replica on the new version, the row, a new backup; the snapshot job moved to `flotila-ops` and the old one in `flotila-system` removed, no Nomad token left in `flotila-system`, the Components card healthy; 11 of 1825 probe requests failed during the edge restarts |
| `dr.sh` | recovered in 310 s: app, secret, rows, basic auth, backups after recovery |
| `cluster.sh` (NODES=3) | a client joined through `POST /api/cluster/join` with a 24 h join JWT in 30 s, app placed on it, drained and removed |
| Found and fixed | the snapshot task's `${SNAPSHOT_TOKEN:-…}` (written `$${…}` in HCL) was interpolated again by Nomad at task start and ran as an empty command: it now uses `$SNAPSHOT_TOKEN`, and `deploy/jobs_test.go` refuses `$${X}` in task arguments unless X is a Nomad variable. Nomad's JWT auth method refused the join key ("data does not contain any valid RSA or ECDSA public keys"): join tokens are now ES256 with a P-256 key, regenerated by bootstrap.sh when the stored one is Ed25519 |
| Test scripts | `upgrade-release.sh` recorded the web allocations while the second one was still starting ("same web allocations" failed although nothing restarted): it now waits for two running; `cluster.sh` uses the jq container like the other scripts when the host has none |

## Results (2026-12-22, upgrades through releases, `upgrade-release.sh`; Debian 12, Nomad 2.1.1, Consul 2.1.1)

| Scenario | Result |
|---|---|
| Two servers from v0.23.0's bootstrap.sh and GHCR images; an app (count 2, domain, secret, postgres + redis links), postgres with backups | version v0.23.0, first backup |
| bootstrap.sh v0.24.1 on bs1 (`--version 0.24.1`), then on bs2 without options | 31 s + 3 s; every replica on v0.24.1, not read-only, the same two app allocations (not restarted), the row, a new backup, the build registry installed on the existing cluster; 4 failed requests (2 s) while bs1's edge restarted with its new image |
| The checkout on bs1, then bs2 | 10 s + 4 s; every replica on the new version, the same app allocations, the row, a new backup, platform jobs re-rendered for the version; 10 failed requests (5 s) during the edge restart |
| Found and fixed | bs2, joined before the cluster had a registry, never got its address (v0.24.1 left its `daemon.json` absent): a join node's re-run now reads the registry's Consul service (`flotila-registry` on port 5000); the checkout's re-run wrote `["10.88.0.11:5000","127.0.0.0/8"]` |

## Results (2026-12-22, disaster recovery, `dr.sh`; Debian 12, Nomad 2.1.1, Consul 2.1.1)

| Scenario | Result |
|---|---|
| One node with an app (secret, basic auth, database link) and postgres, backups to a REST server; node destroyed; `--restore latest` + a second node | recovered in 314 s: the app, its secret and `DATABASE_URL`, the rows, basic auth at the edge (401/200), 2 nodes, registry, central logs and metrics running, backups after recovery |
| Before the fixes | the build registry, central logs and metrics stayed `pending` forever: their replacements (sticky, migrating disk) waited for the purged node (`Node.GetNode` permission denied); bootstrap.sh now stops them and restarts the client once. Listing backups failed with "invalid character 's'": the host's disk over Nomad's 80% GC threshold removed the listing job's logs at once; clients now use 90% and the API names the cause |

## Results (2026-12-22, three servers, `fresh.sh`; Debian 12, Nomad 2.1.1, Consul 2.1.1)

| Scenario | Result |
|---|---|
| `up.sh` NODES=3 with a restic REST server and `--admin-allow private` | 243 s; 3 Raft servers, 3 nodes ready; summary: health with 0 failures, no NO BACKUPS box |
| Build registry out of the box | zot running on bs1's private address, answers 401 to anonymous requests from bs2; every node's `daemon.json` lists it and 127.0.0.0/8 |
| Static site uploaded (`source.upload` + `static`), count 3, spread over nodes | built in the cluster, pushed to the registry, pulled and healthy on all three nodes |
| Edge on every node | the site over https through 10.88.0.11, .12 and .13 |
| Backups | Raft snapshot in the REST repository; the repository in `GET /api/backups/repository` |
| `--rotate-token` | new token in the file, the API answers it, the old one 401 |
| First minutes: events and alerts | only the build and deploy; `disk_high` pending from the host's real disk use; certificates fail for `.localhost` (Caddy's internal CA, no ACME), staging certificates now warn (#545) |
| Not covered | admin UI refused from a public address (the test has none), bs4 as a client (covered 2026-12-10) |

## Results (2026-12-22, single node, `single.sh`; Debian 12, Nomad 2.1.1, Consul 2.1.1)

| Scenario | Result |
|---|---|
| `--preflight` alone; busy port 80; logs store larger than the disk | exit 0 with single-node detected and DNS only warned, nothing installed; port 80 fails naming `socat`; disk fails with the `LOGS_MAX_DISK_MB` fix |
| Install with only a public address | 101 s; single-node mode, flotila0 10.250.0.1/32, client `reserved`; summary with URL, sign-in, health (Raft and edge "expected with one server"), the NO BACKUPS box and alerts to set up |
| Before the fix (v0.24.0) | 1014 s and flotila unhealthy: writing `insecure-registries` and `systemctl reload docker` dropped Docker's built-in 127.0.0.0/8, so images from a loopback registry failed to pull until Docker restarted; bootstrap.sh now lists 127.0.0.0/8 itself |
| Listeners, edge | only 80/443 beyond loopback and 10.250.0.1; edge https `/healthz` 200 |
| Re-run, `--join-command`, restart of the server | re-run without restarts; join command refused naming `--private-ip`; flotila0 and flotila back after the restart |
| `--private-ip` on a new private network | mode `multi`, Nomad server on the private address, flotila healthy, join command printed |

## Results (2026-12-10, Debian 12, Nomad 2.1.1, Consul 2.1.1)

| Scenario | Result |
|---|---|
| First node from bare Debian (`NODES=2`) | Docker, Nomad, Consul, gossip keys, ACL bootstrap; flotila healthy in Consul, edge answers https `/healthz` 200 |
| bs2 joins with the printed join command | 2 Nomad servers (Raft), both nodes `ready` |
| Re-run on bs1 without flags | 2 s, agents not restarted, flotila job unchanged |
| Listening ports on bs1 | Nomad, Consul serf/RPC and task ports only on 10.88.0.11; Consul HTTP/DNS on 127.0.0.1; only Caddy on `*:80`/`*:443` |
| Docker inside the node | needs `/var/lib/docker` and `/var/lib/containerd` on a volume (overlay on overlay fails); up.sh does that |

## Results (2026-12-10, mTLS, firewall, pinned versions; Debian 12, Nomad 2.1.1, Consul 2.1.1)

| Scenario | Result |
|---|---|
| `up.sh`: bs1 + bs2, bs3 (servers) + bs4 (client) with `--join-token`/`--pin` | 3:45 min; 3 Nomad servers, 4 nodes `ready`, 4 Consul members; flotila healthy, edge https `/healthz` 200 |
| Nomad API | plain HTTP answers 400 (HTTPS only); wrong `--pin`: curl aborts (exit 90); join bundle without the join token: 403 |
| Consul RPC | servers with certificates, bs4 gets its certificate by auto-encrypt; catalog reads over RPC work on bs4 |
| Firewall from another network (bs1 attached to a second bridge) | port 443 answers 200; a listener on 9999 is unreachable; cluster traffic on eth0 unaffected |
| Re-run on bs1 with `RESTIC_*` and `--acme-production` | agents not restarted; `ACME_CA` removed from the edge variable; `backup.env` written (quotes escaped) |
| Forced `flotila-snapshot` (Nomad API via the task socket) | `nomad operator snapshot save` ok, restic snapshot stored |
| Re-run on bs4 (client) | agents not restarted |
| Node bootstrapped by the previous bootstrap.sh, then this one | stays without TLS (HTTP 200, no restart), gets the firewall, join command keeps `--keys`/`--intro-token` |


## Results (2026-12-10, Consul ACLs)

| Scenario | Result |
|---|---|
| `up.sh` with Consul ACLs (deny by default) | 4 nodes, flotila and edge healthy; edge https 200, certificates written to `flotila/caddytls/` with the edge token |
| Anonymous Consul requests | catalog read 200, DNS works; KV write 403, KV read returns nothing, service register 403 |
| Edge token | KV write in `flotila/caddytls/` 200, anywhere else 403 |
| Task tokens (workload identity, role `nomad-default-tasks`) | catalog read 200, KV read nothing (setup's default KV read removed) |
| Template without a `consul {}` block (before the fix) | Nomad sends `X-Consul-Token: invalid-token`: edge stuck on `Missing: catalog.services`; hence `consul {}` in the edge and in rendered tasks that look up services |
| Redis + app with a database link through the API | both deployments successful; the app task has a Consul token and `REDIS_URL` with the database's Consul address |
| Re-run on bs1 | ACL objects unchanged, agents not restarted, edge 200 |
| First node with `--version 0.1.0` (release without Consul ACL support) | warning, cluster built with TLS but without Consul ACLs; flotila and edge up |
| `NODES=1 up.sh` with the checkout (`--src`) | Consul ACLs on (anonymous KV write 403), edge https 200 |


## Results (2026-12-10, cluster autoscaling)

`NODES=1 up.sh`, then `autoscale.sh` (fake Hetzner API on 10.88.0.5 that
turns a created "server" into a bs container running its user data), and a
group `workers` (pool `default`, min 2, max 3, cooldown 60 s, drain 60 s).

| Scenario | Result |
|---|---|
| First node writes `flotila/cluster/join` | token, pin, script URL; re-run on bs1 keeps the same token |
| Group with min 2, one node (bs1) | `up: 1 node(s), min 2`: server created; user data joins it as a client of `default` in ~30 s (`--intro-token` made by the control plane with its workload identity) |
| Autoscaled node | client bundle only (`nomad-ca`, `nomad-client(-key)`, `consul-ca`: no server keys), `EDGE=false`, firewall drops `169.254.169.254` from containers |
| App with 3 × 2500 MHz (one instance blocked) | `desired 3 (CPU 71%, 1 blocked)`: third server created, joined, the instance placed |
| App deleted | after the cooldown: `desired 2 (CPU 6%)`, the autoscaled node with the fewest allocations drained, its server deleted and the node purged; stays at min 2 |
| min = max = 0 (PUT without `desired`) | desired moved to 0; last autoscaled node drained and deleted; bs1 (manual) kept; then DELETE of the group 204 (409 while it had a server) |
| Autoscaling join token | reads `bootstrap/join-client` (200), not `bootstrap/join` or `bootstrap/join-intro` (403) |
| Manual `--client` join with `--join-command` | client bundle + 24 h introduction token from `bootstrap/join-intro`; joined |
| Manual client in pool `batch` | with a default join command: rejected (introduction tokens are pool-bound); with `--join-command --node-pool batch`: joined in pool `batch` |
| Cloud account with the fake's "bad" token | 422 "Hetzner Cloud did not accept it"; with another token: stored, `token_set`, token never returned |
| `GET /api/clouds/hz/options` | locations, server types (with prices), images, network 1 with zone `eu-central` |
| Group cpx42 in `ash` on network 1 | 422: "cpx42 is not sold in ash", "cluster has no subnet in us-east" |
| Group in account `hz` (min 2), then min = max = 0 | server created and joined (2 ready); account delete refused while used (409); server drained and deleted; group and account deleted |

## Results (2026-12-10, app autoscaling)

`NODES=1 up.sh` (install.sh runs `flotila-autoscaler`: Nomad Autoscaler 0.6.0
and Prometheus v3.16.0), then an app `traefik/whoami` with domain
`web.bs.localhost` and `autoscale {min 1, max 4, requests_per_second 2,
cooldown_seconds 30}`; load with curl through the edge (~15 requests/s).

| Scenario | Result |
|---|---|
| Prometheus targets | edge (Caddy metrics on the private IP) up; Nomad over HTTPS with the CA from the job's variable: 415 until `telemetry { prometheus_metrics = true }`, which bootstrap.sh now sets; then up |
| Caddy labels | per-host counter is under `handler="subroute"`, not `reverse_proxy`: the query filters by host only |
| Autoscaler | starts with workload identity over the task API socket, reads the policy from Nomad |
| Load ~15 requests/s on 1 instance | ~12/s per instance: `1 → 4` ("capped count from 7 to 4") within 30 s, then ~4/s per instance |
| PATCH env during the load | redeploy kept count 4; `GET /api/apps` shows count 4 |
| Load stopped | after cooldown: `4 → 1` ("capped count from 0 to 1"); events listed by `GET /api/apps/{id}/scaling` |

## Results (2026-12-10, edge access rules)

`NODES=1 up.sh`, app `traefik/whoami` with domain `web.bs.localhost`,
`redirect_from: [www.web.bs.localhost]`, `basic_auth: [ops]`; requests with
curl on bs1 through the edge.

| Scenario | Result |
|---|---|
| No credentials / wrong password | 401 / 401 |
| Right password | 200 |
| `www.web.bs.localhost/x?y=1` | 308 to `https://web.bs.localhost/x?y=1` |
| `allow_ips: [203.0.113.0/24]` (curl from 127.0.0.1) | 403, also without credentials (allowlist before the password prompt) |
| `allow_ips: [127.0.0.1, 203.0.113.0/24]` | 200; stored as `127.0.0.1/32` |
| `GET /api/apps/…` | `basic_auth: [{user: ops, password_hash: $2a$10$…}]`, no password |

## Results (2026-12-10, alerts)

`NODES=1 up.sh`; a webhook channel to an unreachable URL (the control
plane logs each attempt with its event); alert state read from
`flotila/notify-state`.

| Scenario | Result |
|---|---|
| Control plane finds Prometheus | Nomad service `flotila-prometheus` in `flotila-system` |
| Disk use | missing until `telemetry { publish_node_metrics = true }` (bootstrap.sh now sets it); then `/dev/vda1` 64% on bs1, below the 90% threshold |
| busybox with 60 MB in `/dev/shm`, `memory_mb` 64 | 91% of reserved: pending at 15:23:56, `memory_high` sent at 15:28:57 (5 min) |
| Same service with `memory_mb` 256 | `memory_high` resolved and sent (15:31:25) |
| busybox `sh -c "sleep 2; exit 1"` | `crash_loop` sent ("crashed 3 times in 15m"). First version counted a failed instance without its restarts, so the count dropped below 3 when the second instance failed and the alert resolved by itself: fixed, the alert stays while the service keeps crashing |
| `node_down` | not tried (one node) |

## Results (2026-12-11, client IP behind a proxy)

`NODES=1 up.sh`, app `traefik/whoami` on `web.bs.localhost` with
`allow_ips: [203.0.113.7]`; curl on bs1 (from 127.0.0.1) through the edge,
edge variable changed with the other keys kept.

| Scenario | Result |
|---|---|
| No `TRUSTED_PROXIES`, `X-Forwarded-For: 203.0.113.7` | 403 (header ignored) |
| `TRUSTED_PROXIES=127.0.0.1/32`, `X-Forwarded-For: 203.0.113.7` | 200 |
| Same, `X-Forwarded-For: 198.51.100.1` / no header | 403 / 403 |
| Spoofed left entry `203.0.113.7, 198.51.100.1` | 403 (read from the right) |
| `CLIENT_IP_HEADERS="CF-Connecting-IP X-Forwarded-For"`, `CF-Connecting-IP: 203.0.113.7` | 200 |
| What the app sees | `X-Forwarded-For: 203.0.113.7, 127.0.0.1` |

## Results (2026-12-11, disaster recovery drill)

`test/bootstrap/dr.sh` (restic REST server as the backup target): a
one-node cluster with an app (secret env, basic auth, database link) and
Postgres with 2 rows; forced database backup and Nomad snapshot; bs1
destroyed; a new cluster (`bootstrap.sh ... --restore latest`, then a
second server joined), database saved again and restored through the API.

| Check | Result |
|---|---|
| Time from losing every node to restored data | 264 s (bootstrap of the new node included) |
| Apps / database records | back |
| Postgres rows | `boat,oar` |
| App secret env, `DATABASE_URL` | present |
| Edge basic auth | 401 without, 200 with the password |
| Second node joins the restored cluster | ready (2 nodes) |
| Backups from the new cluster | new snapshot in the same repository |

Found and fixed on the way: after `snapshot restore` the new node's
management token is unknown (ACL bootstrap reset), its client is rejected
(re-introduction with a fresh identity), the old node's volume is still
held by its "running" allocation (purge the old nodes first), and a
database restore started before the database passes its health check
found no address (the API now answers 409 until it does).

## Results (2026-12-11, TCP services at the edge)

`NODES=1 up.sh` (edge image with caddy-l4); apps `traefik/whoami` as TCP
services, raw TCP from bs1 (an HTTP/1.0 request over `/dev/tcp`).

| Scenario | Result |
|---|---|
| `tcp_port: 10080`, 2 instances | answered through the edge; 8 connections spread 3/5 over both |
| Second service `tcp_port: 10081`, `allow_ips: [203.0.113.0/24]` | first listener unchanged; from 127.0.0.1 the connection is closed |
| Same with `127.0.0.1` added | answered |
| Third app on port 10080 | 409 `tcp_port 10080 is used by demo--prod--echo` |
| Environment copy prod → qa | copies got the free ports 10000 and 10001, both answer; prod unchanged |
| App deleted | its port stops listening, the others keep working |
| Firewall | `tcp dport 10000-10999 accept` on the edge node |

## Results (2026-12-11, snapshot job on `hashicorp/nomad:2.1`)

`dr.sh` again with the snapshot job's image moved from `nomad:1.11` to
`nomad:2.1` (the CLI of the Nomad that bootstrap.sh installs) and app/DB
removal through `purgeJob` (stop, wait for the evaluation, purge): all
checks pass, recovered in 251 s.

## Results (2026-12-11, private registry credentials)

One bs node; a `registry:2` with htpasswd on bs1 (127.0.0.1:5001, anonymous
requests get 401) holding `priv/whoami:1`, removed from the node's Docker.

| Step | Result |
|---|---|
| App on the private image, no credentials | alloc fails: `no basic auth credentials` |
| `PUT /api/registries/127.0.0.1:5001` (no redeploy) | next pull succeeds, edge returns 200 |
| `GET /api/registries` | host, username, `has_password: true`, `apps: 1`; no password |
| `DELETE /api/registries/127.0.0.1:5001` | the task's copy `nomad/jobs/<app>/web/app` is removed |

## Results (2026-12-11, release v0.3.0 from flotila.dev)

The published release, as a user installs it: two bs nodes from
`Dockerfile.node`, no `--src`, no local images or registry (Debian 12,
Nomad 2.1.1, Consul 2.1.1).

| Step | Result |
|---|---|
| bs1: `curl -fsSL https://flotila.dev/bootstrap.sh \| sh -s -- --domain admin.bs.localhost --email … --acme-staging` | 167 s; downloads flotila v0.3.0, job `flotila` runs `ghcr.io/pipozzz/flotila:0.3.0` (2 allocations) |
| Join command bs1 prints | `curl -fsSL https://flotila.dev/v0.3.0/bootstrap.sh \| sudo sh -s -- --join … --join-token … --pin …` |
| bs2 runs it (`--server`) | 59 s; 2 Nomad servers (Raft), both nodes `ready` |
| Edge | https `/healthz` 200 on bs1 and bs2 (bs2 after its Caddy image pull, ~30 s) |
| `GET /api/system` with the token from `/etc/flotila/flotila-token` | `version: v0.3.0`, schema 2, not read-only; without a token 401 |

## Results (2026-12-11, upgrade v0.2.0 → v0.3.0 as in docs/guide/upgrading.md)

Released artifacts only (flotila.dev, GHCR). bs1 (first node, backups to a
restic REST server) and bs2 (client) installed with
`flotila.dev/v0.2.0/bootstrap.sh --version 0.2.0` (without `--version` it
installs the latest release), an app with a secret and a domain.

| Step | Result |
|---|---|
| bs1: `bootstrap.sh --version 0.3.0` | 10 s; API v0.3.0, schema 2; domain and backups kept; edge image 2.11-1 → 2.11-2; `flotila-autoscaler` added |
| bs2: `bootstrap.sh` without options | 17 s; firewall opens 10000-10999 (bs1 too) |
| App during the upgrade | still 200, job not changed (1 version) |
| App redeployed with a `tcp_port` | new job version, env kept, TCP 10080 through bs2's edge answers |

## Results (2026-12-11, edge DNS; Debian 12, Nomad 2.1.1, Consul 2.1.1)

`NODES=3 up.sh`, then `edgedns.sh` (fake Cloudflare API on 10.88.0.6).

| Scenario | Result |
|---|---|
| Re-run with `--public-ip` on every node | node meta `flotila_public_ip` set, Nomad restarted cleanly |
| PUT with a wrong token | 422 `Cloudflare did not accept it` |
| First sync by the loop | A records `edge.bs.test` = all 3 addresses after 10 s |
| `docker pause bs3` | the loop removed it 46 s later (`node down`, 2 failures); bs1, bs2 stay |
| `docker unpause bs3` | back in DNS after 15 s |
| DELETE /api/edge/dns | records left as they were |
| 2 nodes, pause one (a server) | no quorum: nothing changes (the script now needs 3 nodes) |

## Results (2026-12-11, cluster page; Debian 12, Nomad 2.1.1, Consul 2.1.1)

`NODES=3 up.sh`, then `cluster.sh`.

| Scenario | Result |
|---|---|
| GET /api/cluster with the control plane's ACL token | 3 nodes ready, all servers; Raft healthy, quorum 2, survives 1 failure (autopilot via `operator` read) |
| bs5 joins with the command flotila prints (`--client --no-edge`) | bootstrap.sh 65 s, ready right after |
| bs1-3 paused, app deployed | runs on bs5 after 6 s |
| Drain bs5 (300 s deadline), bs1-3 eligible again | app running on bs1 after 15 s; bs5 ineligible, drain done |
| Remove bs5 while running | 409 |
| `docker stop bs5` | down after 24 s; DELETE 204, 3 nodes left |

## Results (2026-12-11, rolling upgrades; Debian 12)

`NODES=4 NOMAD_VERSION=2.1.0 CONSUL_VERSION=2.1.0 up.sh`, then `upgrade.sh`.

| Scenario | Result |
|---|---|
| Node agents after bootstrap.sh | all 4 report (agent 1), bs1 as the first node |
| Nomad and Consul 2.1.0 → 2.1.1 | order bs2, bs3, bs1 (the leader last), bs4; 96/65/50/50 s per node, 264 s in all; every node 2.1.1, Raft healthy |
| An app with 2 instances during it | the same allocations before and after (not restarted) |
| Nomad 9.9.9 (does not exist) | the first node fails in 7 s with apt's message; the upgrade stops, the rest pending |
| flotila (bootstrap.sh of the mounted checkout) | bs1 first, then bs2-4, 48 s; agents running again, app untouched |

## Results (2026-12-11, central logs; Debian 12, Nomad 2.1.1, Consul 2.1.1)

| Scenario | Result |
|---|---|
| `NODES=1 up.sh` with `extra_labels` in the docker plugin and install.sh running `flotila-logs` + `flotila-log-collector` | both jobs running, collector started once (no restarts); containers carry `com.hashicorp.nomad.job_name` |
| `GET /api/logs/status`, `GET /api/logs?scope=platform` through the control plane (ACLs, mTLS) | `available: true`; lines of `flotila-autoscaler` with service, task, alloc, node and level (`level=INFO` → info) |

## Results (2026-12-11, CrowdSec at the edge; Debian 12, Nomad 2.1.1, Consul 2.1.1, ACLs and mTLS)

`NODES=2 up.sh` (edge image built from `deploy/caddy` with the bouncer), then `crowdsec.sh`.

| Scenario | Result |
|---|---|
| `PUT /api/crowdsec` (community off) | Local API healthy in about 15 s, an agent on both edge nodes reading the `caddy-<alloc>` containers' output, the edge's Caddyfile gets the bouncer 10 s later |
| 203.0.113.50 (via `X-Forwarded-For`, `TRUSTED_PROXIES` = the bs network) scans 22 paths | banned by the agent (`http-probing`, `http-admin-interface-probing`) at once; the edge answers 403 within 15 s (404 before); another client still 404 |
| Unblock through the API | every decision on the address removed; let through within 5 s |
| Block 198.51.100.0/24 by hand | 198.51.100.9 gets 403 within 15 s |
| Turn off | the edge drops the bouncer (20 s), both jobs purged |
| Before the fix: the bare HTTP port answered unknown paths with an empty 200 | scans there looked harmless; now 404 |
| 2026-12-24, one node (#637): no ban after the scan, 1 run in 4 on main | the agent's first start fails (no Local API in Consul yet, `LOCAL_API_URL` empty) and Nomad restarts it about 16 s later, while the API already counts it running; the agent reads only lines written after it connects, so the scan was missed in whole or part. A test bug: the script now sends `/healthz` requests until bs1's agent has read lines from the edge (5-25 s), then scans; 5 runs in a row banned at once |
