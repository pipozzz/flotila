# bootstrap.sh test nodes

`deploy/bootstrap.sh` turns bare servers into a cluster. To test it without
renting servers, each "server" here is a privileged Debian container with
systemd and nothing else installed; bootstrap.sh installs Docker, Nomad,
Consul and flotila inside it from the vendor repositories, as on a real VPS.

```sh
test/bootstrap/up.sh                 # n1 first node, n2 + n3 join as servers, n4 as a client
NODES=1 test/bootstrap/up.sh         # only the first node
BASE=ubuntu:24.04 test/bootstrap/up.sh
test/bootstrap/down.sh
```

- Network `10.88.0.0/24` (n1 = 10.88.0.11 …). The checkout is mounted
  read-only at `/root/flotila` (`--src`); the flotila images are built from
  it and pushed to a local registry (10.88.0.50, host port 35000), which
  nodes reach as `127.0.0.1:5000` through a socat unit, so no release or
  GHCR access is needed. Everything else (Docker, HashiCorp apt
  repo, Caddy's ACME) needs internet.
- Re-running bootstrap.sh on a node must change nothing:
  `docker exec n1 sh /root/flotila/deploy/bootstrap.sh` (the checkout is
  mounted, so edits apply without rebuilding).
- Join command with a fresh introduction token:
  `docker exec n1 sh /root/flotila/deploy/bootstrap.sh --join-command`.
- Nomad CLI on a node: `docker exec -it n1 bash`, then
  `export NOMAD_TOKEN=$(cat /etc/flotila/nomad-management.token)`.

## Results (2026-12-10, Debian 12, Nomad 2.1.1, Consul 2.1.1)

| Scenario | Result |
|---|---|
| First node from bare Debian (`NODES=2`) | Docker, Nomad, Consul, gossip keys, ACL bootstrap; flotila healthy in Consul, edge answers https `/healthz` 200 |
| n2 joins with the printed join command | 2 Nomad servers (Raft), both nodes `ready` |
| Re-run on n1 without flags | 2 s, agents not restarted, flotila job unchanged |
| Listening ports on n1 | Nomad, Consul serf/RPC and task ports only on 10.88.0.11; Consul HTTP/DNS on 127.0.0.1; only Caddy on `*:80`/`*:443` |
| Docker inside the node | needs `/var/lib/docker` and `/var/lib/containerd` on a volume (overlay on overlay fails); up.sh does that |
