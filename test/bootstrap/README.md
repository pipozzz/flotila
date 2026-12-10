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
