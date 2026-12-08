# HA test cluster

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
| DNS-01 config (dummy creds, unreachable CA) | per-zone `tls { dns route53 / digitalocean }`, default cloudflare, wildcard site; tokens only in env |

## Fixes this test produced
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
- `install.sh` merges into `nomad/jobs/flotila-edge` instead of overwriting
  (it would have wiped DNS tokens).
