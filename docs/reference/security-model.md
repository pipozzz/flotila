# Security model

This page is flotila's threat model. It says what flotila protects, where
the trust boundaries are, who is trusted with what, and what an attacker
can do from each position. It also lists the limits we know about. Read it
before you put workloads of people who do not trust each other on one
cluster.

The short version:

- flotila guards **secrets** (env values, database passwords) and keeps
  **projects** apart in the API: who can see and change what.
- Projects are **not** a runtime sandbox. Apps of all projects share
  Nomad's `default` namespace, the private network and, unless you place
  them apart, the same nodes and kernel.
- The control plane, a flotila admin and a Nomad management token can each
  reach every secret on the cluster. Guard them like root.

To act on it, work through the [checklist](#hardening-checklist) at the
end.

## What flotila protects

### Secrets

| Secret | Where it lives | Who reads it |
|---|---|---|
| An app's env | the Nomad variable `nomad/jobs/<app id>` | the app's own tasks (Nomad workload identity) and the control plane |
| Resolved env (groups, references, [external secrets](/guide/env#external-secrets)), per-service env, linked database passwords | `nomad/jobs/<app id>/<service>` (item `_env` and the link items) | that service's tasks and the control plane |
| A database's password | `nomad/jobs/<database id>` | the database's tasks and the control plane |
| Registry pull credentials | copied to each task's `nomad/jobs/<job>/<group>/app` | that task, as environment variables (so use read-only tokens) |
| Users' passwords | `flotila/users/<name>`, PBKDF2-SHA256 with 600,000 iterations | the control plane |
| API tokens, deploy hooks, invites, badge and calendar feed tokens | stored by their hash only; the secret is shown once | nobody can read them back |
| Session signing key | `flotila/system` | the control plane |
| The key that signs join tokens for new client nodes | `flotila/cluster/join` | the control plane; new nodes get only [short-lived tokens](/guide/autoscaling#security) |
| Backup repository password and S3 keys | `nomad/jobs` in the `flotila-system` namespace | backup and restore jobs, the Raft snapshot job (through its ACL policy), and the control plane |
| Nomad management token | `/etc/flotila/nomad-management.token` on the first node only | root there; never stored in Nomad (on Nomad before 2.0, also the snapshot job's variable in `flotila-ops`, see [below](#what-the-control-plane-cannot-reach)) |

Nomad keeps variables encrypted in its Raft state. A task reads only the
paths of its own job, group and task (and the namespace-wide `nomad/jobs`,
which flotila does not use in `default`): an app cannot read another app's
variables through Nomad.

The API never returns env values. `GET` answers `env_keys`, a `PUT`
without `env` keeps the stored values, and history, deploy diffs and
environment compares show hashes. `flotila export` writes keys only; to
keep values in a file, use [sealed values](/guide/env#sealed-values), which only the cluster can open.

This protects secrets from people who use flotila, not from the app.
Anyone who can change what an app runs, or open a shell in it, can read
its env. That is what a deployer can do (see [roles](#who-is-trusted-with-what)).

### Tenants: projects

Every app and database belongs to one environment of one project. The
`need()` middleware checks each request against the caller's role **in
the project the request is about**: the stored app or database, the ID
of a new one, or the `{project}` in the path. Lists are filtered, an
object of another project answers 404, and links and clone sources are
checked the same way.

That is separation **in the API**. At runtime, projects share a lot (see
[Known limits](#known-limits)); [network isolation](/guide/network-isolation)
separates their ports, and node pools their kernels.

### The control plane

The control plane is one job (`flotila`, two or more replicas) without a
database of its own. Three things make it valuable:

- **Its Nomad identity.** It talks to Nomad through the task API socket
  with its workload identity, so it holds no long-lived Nomad token. The
  ACL policy `deploy/acl/flotila-cp.hcl` gives it write in the namespaces
  `default` and `flotila-system`, the variable paths `flotila/*` and
  `nomad/jobs/*`, node write (drain, node meta, autoscaling), operator
  read, and only `list-jobs`/`read-job` in `flotila-ops`.
- **The root token** (`FLOTILA_TOKEN`), an admin that no user owns. See
  [The root token](/guide/hardening#the-root-token).
- **The session key**, which signs session cookies, CI tokens and the
  edge's sign-in codes.

### What the control plane cannot reach

Some of what `bootstrap.sh` sets up is kept out of the control plane's
Nomad identity on purpose:

- **ACL policies and tokens.** It cannot write ACL policies or create
  tokens other than client introduction tokens (cluster autoscaling).
- **The management token.** Only the first node keeps one, in
  `/etc/flotila/nomad-management.token`. No job and no variable holds it.
- **Raft snapshots.** The hourly snapshot job runs in the namespace
  `flotila-ops` with its own workload identity: the task that saves has
  only the operator capability `snapshot-save` (ACL policy
  `flotila-snapshot`), the task that uploads only a read of the backup
  repository's settings (`flotila-snapshot-repo`). The control plane may only read jobs in
  `flotila-ops` (the Components page shows them): it cannot register,
  change or exec into a job there, read its logs or its variables, so it
  cannot borrow that identity. On Nomad before 2.0 saving a snapshot needs
  a management token; there `install.sh` keeps one in the job's variable in
  `flotila-ops`, still out of the control plane's reach. Clusters set up
  before flotila 0.28 kept a management token for the job in
  `flotila-system`; running `bootstrap.sh` again moves the job and removes
  the token (see [Disaster recovery](/guide/disaster-recovery#the-snapshot-job)).
- **Host access from user input.** Every job flotila renders runs Docker
  tasks without privileged mode, added capabilities, devices, host
  namespaces or host bind mounts, whatever a user writes into an app or a
  database; a unit test (`internal/render/hostaccess_test.go`) walks every
  kind of job and lists the platform's own exceptions with their reasons:
  BuildKit's relaxed seccomp and AppArmor, volume backups and measurements
  that bind the volumes' host paths Nomad reports, and CrowdSec's agents
  reading the edge's logs from Docker. The old app backup kind `volume`
  bind-mounts a host path: only a global admin sets or changes its path.

This narrows what a flaw in the control plane, or a stolen root token,
reaches through Nomad's API. It does not make the control plane less
than root on the nodes (see [below](#what-an-attacker-can-do-from-each-position)).

### The audit trail

Every write through the API is an `audit` event. Events form a
[hash chain](/guide/events#integrity-the-hash-chain): a changed or removed
event breaks it. Someone who can write Nomad Variables could rebuild the
whole chain, so [stream the log](/guide/events#audit-log-streaming)
outside the cluster.

## Trust boundaries

```
 internet
    │  80/443, TCP/UDP 10000-10999 on edge nodes only
    ▼
┌───────────────────────────────────────────────┐
│ edge: Caddy (TLS, ACME)                       │
│ access rules, sign_in, client certificates,   │
│ rate limits, WAF, CrowdSec                    │
└──────────────┬────────────────────────────────┘
               │ plain HTTP on the private network
    ┌──────────┴──────────┐
    ▼                     ▼
 apps (Docker)      control plane API  ◄── users, CLI, CI, hooks
    │                     │                  (sessions, tokens)
    │                     │ task API socket + workload identity,
    │                     │ policy flotila-cp
    │                     ▼
    │               Nomad servers ── Raft: jobs, variables (encrypted)
    │               Consul servers ── catalog, edge certificates
    │                     │
    ▼                     ▼
 client nodes: Nomad client, Consul agent, Docker
    │
    ├─► build registry (zot, plain HTTP on the private network)
    ├─► backup storage (restic, encrypted before upload, HTTPS)
    └─► external services (Git forges, registries, secret stores,
        notification channels, DNS and cloud APIs)
```

**Internet → edge.** Only the edge nodes take traffic from outside, on
80, 443 and the TCP/UDP service range. The edge terminates TLS and applies
each service's [access rules](/guide/edge#access-control): IP allowlists,
basic auth, [sign-in with flotila](/guide/edge#sign-in-with-flotila),
[client certificates](/guide/edge#client-certificates),
[rate limits](/guide/edge#rate-limiting), the
[WAF](/guide/edge#web-application-firewall) and
[CrowdSec](/guide/edge#crowdsec). The admin UI is one more route there,
which you can [limit to your addresses](/guide/hardening#admin-ui-access).
Routes come from the Consul catalog, so the edge keeps working when the
control plane is down.

**Edge → apps and the control plane.** Plain HTTP to the node's private
address. Session cookies and tokens cross the private network in clear
([What travels in plain text](/guide/hardening#what-travels-in-plain-text)).

**Users, CLI and CI → control plane.** Every request needs a session
cookie or a bearer token, except the routes meant for other systems
(hooks, heartbeats, badges, status pages, SCIM, `/healthz`), which carry
their own secret in the URL or header. Session cookies are `HttpOnly`,
`SameSite=Strict` and `Secure` over HTTPS.

**Control plane → Nomad.** Over the task API socket of its own
allocation, with its workload identity. It cannot write ACL policies.

**Nomad and Consul.** On a cluster that `bootstrap.sh` creates today:

- Nomad and Consul listen on the private address only. Consul's HTTP API
  listens on `127.0.0.1` only.
- Nomad ACLs are on, with no anonymous policy. Consul ACLs deny by
  default; anonymous requests may read the catalog (templates and DNS
  need it).
- Nomad RPC and its HTTPS API, and Consul RPC, use mutual TLS with the
  cluster's own CAs. Gossip is encrypted.
- New client nodes need an introduction token (`client_introduction`
  enforcement `strict`).

A cluster first bootstrapped by an older `bootstrap.sh` keeps the TLS and
Consul ACL settings it was made with.

**Nodes and Docker.** Each node runs Docker with bind mounts allowed
(volume backups and the log collector need them). The host firewall of
`bootstrap.sh` admits SSH, the edge's ports on edge nodes, and the private
interface; it stops containers from reaching the cloud metadata address
`169.254.169.254`.

**Build registry.** `bootstrap.sh` runs zot on the first node's private
address, port 5000, over plain HTTP. The control plane holds two shared
logins (`flotila` pushes and deletes, `flotila-pull` reads, for scans);
each project's builds and apps get the project's own push and read-only
logins, limited to the project's repositories. See
[Logins per project](/guide/builds#logins-per-project).

**Backup storage.** restic encrypts every backup on the node before it
leaves, and sends it over HTTPS. The repository password lives in the
cluster (`nomad/jobs` in `flotila-system`) and should also live in your
password manager.

**External services.** The control plane calls Git forges, registries,
secret stores, notification channels, DNS providers and cloud APIs with
credentials it keeps in Nomad Variables. Some of these URLs are given by
users (webhooks, notification channels, uptime checks). Those requests
leave from the control plane, which sits on the private network.

## Who is trusted with what

| Who | Trusted with |
|---|---|
| **viewer** | Reads apps, databases, builds, metrics and logs of the projects they see. No stored secrets, but logs show whatever an app prints. |
| **deployer** | Changes what apps run: images, builds, env, deploys, rollbacks. Opens a shell in an app, copies files, tunnels to databases, reads database credentials. So a deployer can read every secret of the apps and databases of their projects. |
| **admin** | Everything a deployer can, plus users, teams, restores, deleting databases, a shell in databases. A global admin also runs the cluster: nodes, the edge, components, registries, notifications. |
| **Project bindings and teams** | Raise a user's role in one project, never lower it. |
| **[Just-in-time access](/guide/access)** | A higher role in one project for a few hours, approved by someone else (or break glass, if the project allows it). |
| **API tokens** | At most their user's role, optionally limited to projects, [scopes](/guide/sign-in#token-scopes), an [expiry](/guide/sign-in#token-expiry) and an [IP allowlist](/guide/sign-in#token-ip-allowlists). |
| **[CI trust rules](/guide/ci)** | Exchange a GitHub/GitLab OIDC ID token for a short-lived `flci_` token with the rule's role, projects and scopes. No stored secret. |
| **[Deploy hooks](/guide/ci#deploy-hooks)** | A secret URL that deploys one app as a deployer of its project, through the same approvals, freezes and policies. |
| **SSO and [SCIM](/guide/sign-in#scim-provisioning)** | The identity provider vouches for who a user is. Group mappings give teams and project roles. SCIM creates and disables accounts, linked admins included, but never changes roles; keep a local admin and the break-glass token as a way in that does not depend on the provider. |
| **The root token** | Admin everywhere. Skips two-factor, scopes and rate limits, and never expires. Restrict it to [break glass](/guide/hardening#break-glass-only). |
| **An app's workload identity** | Its own job's variables, and read access to the Consul catalog where it needs a template. Apps get no Nomad token in their environment. |
| **Terminal sessions** | A shell runs as the container's user. With [central logs](/guide/logs) installed, every session is [recorded](/guide/terminal-recording); a project can refuse unrecorded ones. |

Two-factor sign-in, sessions and rate limits are covered in
[Users and sign-in](/guide/sign-in).

## What an attacker can do from each position

**On the internet, without credentials.** Reach the apps' routes and the
edge's TCP/UDP ports, the admin sign-in page (unless you limited it), and
the open routes that carry their own secret. Sign-in failures are rate
limited per address, and the fifth failure on an account within 15
minutes sends `auth_failures`. Cannot reach Nomad, Consul, the registry or
the control plane directly while the host firewall is on.

**With a stolen session or API token.** Everything its role allows in its
projects, until it expires, is revoked, or (for tokens with an allowlist)
is used from another address. A viewer's token reads no stored secrets. A
deployer's token reads the secrets of its projects through a shell or a
redeploy. Writes are in the audit log under the token's user.

**With a deploy hook URL.** Deploys that one app: a tag of its own image
repository, a build of its repository, or a redeploy. It cannot point the
app at another repository or read anything.

**As code inside an app** (a compromised dependency, say). Reads its own
env, linked database passwords and pull credentials. Reaches every other
app's and database's port on the private network: there is no network
policy between apps or projects, so databases are protected by their
passwords only. Reaches the control plane and the Nomad API on the private
network, which still ask for credentials. Cannot read other jobs' Nomad
variables.

**As a build** (a malicious commit or Dockerfile). Builds run the
repository's Dockerfile on a cluster node, in rootless BuildKit with
seccomp and AppArmor turned off (BuildKit needs that). The build task holds
its project's push login for the build registry, which reaches only that
project's repositories. Treat anyone who can start a build as able to
replace any image of that project, and do not rely on builds of one
project being isolated from each other.

**On the private network.** Reads what travels in clear: database
passwords in connection strings, session cookies between the edge and the
control plane, app traffic. Talks to the control plane directly, past the
admin allowlist. Pulls and pushes images if it has the registry's logins.
See [What travels in plain text](/guide/hardening#what-travels-in-plain-text).

**As root on a client node.** Reads the secrets of every task placed on
that node (they are rendered into its containers), takes over its
containers and volumes, and talks to Nomad with the node's client
identity.

**As root on a server node.** Owns the cluster: Raft data with the
variables and the keys that decrypt them. The first node also keeps
`/etc/flotila`: Nomad and Consul management tokens, the root token and the
cluster CAs' keys.

**With a Nomad management token.** Owns the cluster: every variable, every
job, `alloc exec` into any container. `bootstrap.sh` keeps one in
`/etc/flotila/nomad-management.token` on the first node, and nowhere else:
the Raft snapshot job saves with its own narrow identity.

**As the control plane, or a global flotila admin.** The control plane
may register jobs in `default` and `flotila-system`, and Docker allows
bind mounts, so its identity amounts to root on the client nodes. A
global admin chooses the images of platform components on the Components
page, and some of those mount the Docker socket. Neither reaches the
management token or the snapshot job through Nomad's API (see
[What the control plane cannot reach](#what-the-control-plane-cannot-reach)),
but root on a node is root on what runs there, the first node's
`/etc/flotila` included. Treat both as able to reach everything a Nomad
management token can.

**With the backup repository's password and bucket keys.** Reads every
backup, including the hourly Raft snapshot, which holds Nomad's whole
state: every variable and its ACL tokens. The control plane holds these
credentials (it runs the backups), so guard them like the management
token. Without the password the bucket holds only restic's encrypted
data.

**With a join command.** The command `bootstrap.sh --join-command` prints
carries a token (24 hours) that reads the cluster's join bundle: gossip
keys and agent certificates. A command from **Add node** carries a join
token flotila signs (24 hours), which reads only the client bundle; a
cloud server that cluster autoscaling makes gets one for itself in its
user data (30 minutes). Treat each like a password until it expires.

## Known limits

We state these so you can plan around them. Some are planned work in the
[open issues](https://github.com/pipozzz/flotila/issues).

- **Shared kernel.** Apps of all projects run as Docker containers in one
  Nomad namespace. On the same node they share its kernel; a container
  escape reaches every workload there. flotila offers no privileged mode,
  added capabilities or host paths for apps (a render test checks every
  kind of job), but it does not run
  containers in user namespaces or a sandboxed runtime either. To keep
  projects apart, give them their own nodes with
  [node pools](/guide/placement). Pools isolate projects only with a
  [`node_pools` policy](/guide/policies#node-pools): without one any
  deployer may place an app in any pool.
- **A flat network, unless isolated.** By default containers reach every
  task port on the private network. With
  [network isolation](/guide/network-isolation) on (enforce), a
  container reaches a project's ports only if it belongs to that project,
  the platform or a trusted job; the check runs on the node where a
  connection starts, so nodes without the node agent do not enforce.
  There is no service mesh: traffic between allowed parties is still
  plain TCP, and isolation is a network rule, not a sandbox (a container
  escape on a shared node gets past it; use node pools for that).
- **The root token** is all-powerful by design, so that you can always get
  back in. Keep it [break-glass only](/guide/hardening#break-glass-only)
  and [rotate it](/guide/hardening#rotating-it) after use.
- **Admins and the control plane are cluster root** (see above). Give the
  global admin role to the people who would also hold the Nomad
  management token, and use project roles for everyone else.
- **Plain text on the private network**: edge to apps and the control
  plane, apps to databases, the build registry over HTTP. Trust the
  network, or encrypt it underneath (WireGuard).
- **One push login per project.** All builds of a project push with the
  same login, so a build can replace another image of its project (signed
  images and [signatures](/guide/signatures) catch that at deploy). Apps
  pull with their project's read-only login, which is in their
  environment, so an app can read the other build images of its project,
  not of other projects. Registries other than the managed one keep one
  set of credentials per host.
- **Pull credentials are per registry host**, cluster-wide, and visible in
  the environment of every app that pulls from that host.
- **Older clusters** keep the TLS and Consul ACL settings they were
  bootstrapped with. Check `flotila doctor` and the Health card.
- **Without central logs**, terminal sessions are not recorded (their event
  says `not recorded`) unless the project requires recording.

## Hardening checklist

The steps in order, each with its guide:

1. Create your own admin, turn on two-factor sign-in, and set a
   [two-factor policy](/guide/sign-in#two-factor-policy) and a
   [session policy](/guide/sign-in#session-policy).
2. Make the root token [break-glass only](/guide/hardening#break-glass-only)
   and keep it in a password manager.
3. [Limit the admin UI](/guide/hardening#admin-ui-access) to your
   addresses or the private network.
4. Run the cluster on a [private network you trust](/guide/hardening#what-travels-in-plain-text),
   with the host firewall on.
5. Give people project roles, not the global admin role; use
   [just-in-time access](/guide/access) for the rare admin task.
6. Give automation [scoped](/guide/sign-in#token-scopes),
   [expiring](/guide/sign-in#token-expiry),
   [IP-limited](/guide/sign-in#token-ip-allowlists) tokens or
   [keyless CI deploys](/guide/ci), never the root token.
7. Turn on [network isolation](/guide/network-isolation) between projects
   (audit, then enforce), and put projects that must not share a kernel
   on their own [node pools](/guide/placement), reserved by a global
   [`node_pools` policy](/guide/policies#node-pools).
8. Turn on [terminal recording](/guide/terminal-recording) requirements for
   production projects.
9. Set a [backup repository](/guide/database-backups#the-backup-repository)
   at another provider, and keep its password outside the cluster.
10. Add a notification channel for `root_token_used`, `auth_failures` and
    failed backups, and [stream the audit log](/guide/events#audit-log-streaming)
    out of the cluster.
11. Use [guardrail policies](/guide/policies) and
    [image signatures](/guide/signatures) to control what may run.

[Hardening](/guide/hardening) and
[Running in production](/guide/production#pre-launch-checklist) explain
each step.

Found a security problem? Please report it privately: see the
[security policy](https://github.com/pipozzz/flotila/blob/main/SECURITY.md): we aim to acknowledge a report within 3 working
days and to give a first assessment within 10.
