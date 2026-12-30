# HA test cluster

For everyday checks use `test/integration/run.sh` (single node, automated, in CI).
This cluster is for failure scenarios: killed nodes, lost quorum, edges.

Three real nodes on one machine: each is a privileged container running a
Nomad server + client, a Consul server and its own dockerd (docker-in-docker),
on network `10.77.0.0/24`. ACLs are on; flotila is installed with
`deploy/install.sh` exactly as in production (workload identity, no static
token for the control plane). n1 and n2 are edge nodes; Caddy shares TLS
storage through Consul.

```sh
test/ha/up.sh        # build images, start n1..n3, bootstrap ACL (token in .bootstrap.json)
test/ha/down.sh
```

Host ports: Nomad API n1/n2/n3 `24646/25646/26646`, edge https n1 `28443`,
n2 `29443`. `probe.sh <host> <path> <file>` hits both edges twice a second;
`lib.sh` has `wait_healthy`.

## Results (2026-12-08)

| Scenario | Result |
|---|---|
| Kill Raft leader node (edge + control-plane replica + 2/3 app instances) | new leader 3 s; node down + rescheduled 35 s; surviving edge: web 83/84, admin 84/86 |
| Same, before fixes | node not marked down for 5 min; 25-32 failed requests on surviving edge |
| Quorum lost (2 of 3 nodes dead) | apps 114/114 and 52/52; admin reads 52/52 (stale); writes 503 + Retry-After |
| Quorum restored | healthy 5 s, no manual steps |
| Control-plane rolling update | admin API 150/150 |
| Both edges | identical TLS certificate (shared Consul storage) |
| One app instance health → 500 | gone from Consul `passing` and from the Caddyfile in ~12 s; 40/40 requests 200 |
| Databases: postgres, mysql, redis | created via API on dynamic host volumes; app user connects; linked app gets `DATABASE_URL` / `REDIS_URL` (password not in job spec) |
| Database alloc replaced (new port) | both app instances re-rendered the URL and restarted within ~20 s; data kept; web 20/20 |
| Database backups (pg_dump, mysqldump) | dump → restic snapshot OK |
| Restore postgres (990 of 1000 rows deleted) | backup → list → restore: 1000 rows back; job logs in UI |
| Restore mysql (table dropped) | mysqldump backup → restore: table and 3 rows back |
| Restore redis (key deleted, changed, added) | restore: the 3 keys of the backup, still master, survives a restart; bad snapshot id: failed, data untouched |
| Clone redis backup into another redis | 1 key → the 3 keys of the backup |
| App backup: external postgres | 3 of 5 rows deleted → restore: 5 rows |
| App backup: host path | file changed, one deleted, one added → restore on the backup's node: as in the backup |
| App volumes (2, one with uid 101) | both on one node; owner uid 101; file survives a redeploy (old alloc stopped first) and delete + re-create; `purge_data` removes them; count 2 → 422 |
| Terminal through the edge (wss) | deployer in project: shell, exit code returned; viewer 403, other project 403, alloc of another app 404, foreign Origin with cookie 401, no auth 401; API token as subprotocol OK; db shell admin only; audit lines with user and duration; xterm.js in browser: `top`, `exit` |
| Token / user used right after creation (other replica) | 200 (re-read from the leader on a stale miss; was 401) |
| Upgrade with existing apps/databases (old control plane → new) | projects `default` and `shop` registered from labels; jobs untouched (version 0), edge 200; redeploy with old-style body keeps Consul name, task group and volume (no new volume) |
| Projects → environments → app → services | app with web (2×, domain) + worker (own command): web routed, worker has no service; both get env and `REDIS_URL` / `DATABASE_URL` from their own link path; service added from the UI deploys, env kept |
| Validation | old-style new name 422 with the format; unknown project/environment 422; body project ≠ address 422; link to a database of another environment 422; removing a non-empty environment / deleting a non-empty project 409 |
| Copy environment production → staging | new empty postgres, app with env and services, link remapped to the staging database, no domains; 3/3 running |
| Project-limited deployer | sees one project; other project 403; create there 422; project settings 403 |
| Git build in the cluster (registry at 10.77.0.52) | github.com/traefik/whoami built with rootless BuildKit, pushed, deployed |
| PATCH | worker count 3, env key added and one removed (others kept), service added and removed by name; address fields 422; negative count 422 |
| PR preview (GitHub `pull_request`, signed) | opened → `pr-42` with new postgres and the app built from the branch, `pr-42-site.preview.localhost` served by the edge; synchronize → rebuild; closed → environment, jobs and volumes gone. Fork 202 ignored, bad signature 401, over `max` 202 ignored |
| MR preview (GitLab `Merge Request Hook`) | open → `pr-7` running; merge → removed with data |
| Close right after deleting the app | the database delete first saw the app in a stale read ("linked"); now retried, clean on first close |
| Environment delete | the previews source 409; without `purge_data` the data volume is kept |
| Terraform (provider via dev_overrides): project + Redis with backup + app (web + worker, secret with `: " #`, link) + watch | apply waits for health (DB 30 s, app 25 s); plan afterwards: no changes |
| Terraform: image, count, drop an env key; then change env and count outside Terraform | in-place update, plan clean; drift shown as env (sensitive) and count; apply restores; ADDED key removed |
| Terraform: import `sites--production--db1` with matching config; destroy | no changes after import; destroy in dependency order (app, database, project) |
| Terraform: new app whose health check never passes (port 81) | apply fails after Nomad's progress deadline (10 min) with "deployment of version 0 failed"; resource tainted, next plan replaces it; destroy cleans up |
| Control-plane upgrade with a data migration (image without schema versions → v2; probe reading and writing through the edge every 0.5 s) | done in 40 s; migration v0→v2 ran once with a backup first; probe 94/94 reads and 94/94 writes OK; app jobs untouched |
| Data at schema v3 (a newer release) under a v2 control plane | both edges: reads 200, writes 503 + Retry-After with the reason; back to v2: writes 200 |
| Watch `minor`, action rollout, on 5 apps labelled `template=ghost` (`traefik/whoami:v1.10`/`v1.11`) against Docker Hub | dry run: newest `v1.12` for each, `ghost:5-alpine` current (minor); check: one rollout to `v1.12` created by `watch:whoami (root)`, staging first |
| Same, rollout aborted after the canary, check again | apps "failed … not retried for v1.12"; periodic check keeps it; `retry=true` starts a new rollout → succeeded; next check: all current |
| Watch `major`, action notify | `ghost:5-alpine` → `6-alpine` reported as update |
| Template Ghost: dry run, deploy `news` with `domain=news.localhost`, deploy again | dry run lists database + app; MySQL and Ghost healthy, `https://news.localhost` 200 with title Ghost (connection from `env_parts`); again 409 |
| Same, before the fix | both host volumes landed on a node with no CPU left; jobs never placed ("missing compatible host volumes") |
| Custom template: PUT, built-in name, unknown placeholder, list, deploy, DELETE | stored; 409; 422 naming the placeholder; listed right after PUT (leader read); app with label `template=whoami` and generated `TOKEN`; 204 |
| IaC: export project `sites` (6 apps, 6 databases), plan the file | no changes (round trip) |
| IaC: edit file (image, count, env from `${MAIL_PASSWORD}` with `: "` and `#`, new app + database, drop an app + database), plan / plan -prune / apply -prune -yes | plan lists exactly those changes (removals as notes without -prune); apply done in order; the password reaches the job's env unchanged; plan afterwards: no changes; apply with a stale plan ID 409 |
| IaC: env key `Y` exported and re-read | stays the string "Y" (YAML 1.2); with a YAML 1.1 reader it became `true` |
| Rollout: 5 apps labelled `template=ghost` (staging + production), each with a redis with backups; image + env, first batch 1, then 2 | staging canary first, then production 2 + 2; every app backed up before its change (5 backup runs), then healthy; app with another label untouched; env values shown as `***` |
| Rollout validation | empty selector 422; patch of `backup` 422; negative count reported per app in dry run; app already in an unfinished rollout 422 with per-app error; linked database without backup schedule → failed before any change |
| Rollout whose deployment fails (port 81) | canary fails at Nomad's progress deadline (10 min), rollout stops, other 4 untouched, the canary's stored config put back (port 80) |
| Same, before the fix | Nomad's auto-revert deploys a newer version; matching "latest deployment" took that as success and went on to the next batch |
| Rollout pause / resume | paused after the canary: no further changes during 40 s; pause again 409; resume → succeeded |
| Notifications: webhook, slack (project shop), failing channel | failed deploy → each channel once (2 replicas); slack only for project shop; failed backup → webhook; HTTP 500 retried 3×; secret URL not in API or logs |
| Clone maindb backup into staging db | `?from=maindb` lists its snapshots; restore into staging: 1000 rows |
| Second restore while one is queued/running | 409 |
| Delete db, re-create | data and password kept (row still there); `?purge_data=true` removes volume + password |
| DNS-01 config (dummy creds, unreachable CA) | per-zone `tls { dns route53 / digitalocean }`, default cloudflare, wildcard site; tokens only in env |
| Postgres automatic failover (2026-12-18; replicas 1, `failover.after_seconds` 30): primary's node killed (`docker kill`) | node down after 33 s, replica promoted at 75 s; 1000 rows there, writes go to it; node back: old primary rejoins as a streaming replica in 16 s with the new rows |
| Same, primary's node cut off the network (`docker network disconnect`) | its Nomad client stopped Postgres after 23-28 s (fencing, `stop_on_client_after`); replica promoted at 71-76 s; no committed row lost; reconnected: old primary rejoins as a replica in 43 s |
| Postgres with `failover`, all nodes healthy, the Nomad servers cut off from each other for 100 s (2026-12-30, Nomad 2.1.1) | both members stopped within 60 s; before the fix the job stayed `dead` after the quorum was back; now both run again on their nodes 33 s after the network is back, same primary, 1000 rows on both |
| Same database, two servers killed for 95 s, one of them the primary's node; only the other one comes back | the replica stops, starts again 9 s after the quorum is back and is promoted 76 s after it; the primary's node back later: old primary rejoins as a replica in 24 s, never two primaries (looked every 2 s), 1000 rows on both |
| Same, before the fixes | a replica restarted while no primary passed in Consul (another node missed one heartbeat as the leader's node vanished) waited for a primary forever, so nothing could be promoted; a returning old primary copied from its own stale address forever |

## Fixes this test produced
- Postgres replicas start without a stream when no primary passes in
  Consul (a replica with its data needs none), and a copy reads the
  primary's address again before each attempt and copies only from a
  server that is not in recovery.
- The HA node image switches to the nftables backend when the kernel has
  no legacy iptables tables (newer kernels).
- Edge: `dial_timeout 1s` + retries. A dead node black-holes TCP, so Caddy
  never registered failures and kept sending every Nth request there.
- Nomad servers need `failover_heartbeat_ttl` (we use 30s). Default 5m means a
  dead *leader* node's allocs are not rescheduled for 5 minutes.
- Control plane: stale reads for list/status (UI works without a leader);
  leaderless writes return 503 + Retry-After instead of 500.
- Edge template: Nomad variable items are objects (`.X.Value`), so empty
  optional settings rendered invalid Caddy config.
- caddy-tlsconsul: wildcard lock key `issue_cert_*.…` is rejected by Consul;
  patched in `deploy/caddy/Dockerfile`.
- Databases: the control plane's ACL policy needs `host_volume "*-data"`
  (write) to submit jobs that mount the volume, and host-volume create/delete.
- `redis-cli` rejects `redis://:pass@`; links use `redis://default:pass@`.
- Deleting a database without purge must keep its password (Postgres/MySQL
  keep the original one in the data dir).
- Restore: reading logs via the streaming API waited on empty streams
  (~11 s per request); now reads the log file directly.
- Test repo: `restic/rest-server` container on the test network
  (`rest:http://10.77.0.50:8000/flotila`), so backup and restore jobs on
  different nodes share it.
- `install.sh` merges into `nomad/jobs/flotila-edge` instead of overwriting
  (it would have wiped DNS tokens).
