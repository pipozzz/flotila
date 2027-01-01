# Users and sign-in

Sign in with a user's password (session cookie, used by the UI) or send
`Authorization: Bearer <token>`: a user's API token (`flt_…`) or
`FLOTILA_TOKEN`, the install token (full access; the first admin account
comes from the link bootstrap.sh prints, so keep the token as break-glass: [Hardening](/guide/hardening) restricts
it to emergencies and rotates it).

| Role | Can |
|---|---|
| viewer | read apps, databases, builds, metrics, logs. No stored secrets (but logs show whatever the app prints). |
| deployer | + create/update/delete apps, builds, rollback, create databases, see credentials, list backups |
| admin | + users, delete databases, restore |

## Passwords

Every new password is checked when it is set (a user made or changed on
the Users page, your own on the Account page, an invite accepted, the first
admin in setup), following NIST SP 800-63B: a minimum length and no
composition rules, but none of these:

- a password on the list of the most common ones (case does not matter,
  nor `@` for `a`, `0` for `o` and the like): `qwertyuiop`, `Password1234`;
- a common word or password with up to 6 digits or symbols around it:
  `letmein2024`, `Dragon2024!`;
- a repeat or a keyboard or alphabet sequence: `aaaaaaaaaa`, `1234567890`,
  `abcabcabca`;
- mostly the username, the email (the invite's or an SSO link's) or the
  word `flotila`, with fewer than 8 other characters.

The refusal (422) names the reason, never the password. The list is
embedded in the binary as 75,000 truncated hashes (the most common passwords
of 10+ characters and the base words of the most common ones, from the
[SecLists](https://github.com/danielmiessler/SecLists) xato.net list, MIT
License), so the check needs no network. Every password field in the UI has a
strength meter that estimates locally, in the browser.

Passwords are never checked at sign-in, so existing users keep signing in.
A password sign-in whose password fails the rules marks the account
(`weak_password` on `GET /api/me` and on the Users page; worked out at
sign-in, the password is never kept) and the Account page asks for a new
one; changing it clears the mark.

**Password policy.** Admins set it under **Users → Password policy**
(`PUT /api/password-policy {"min_length":12,"check_breached":true}`, stored
in `flotila/password-policy`):

- `min_length` (10-64, default 10): the shortest new password.
- `check_breached` (off by default): also ask
  [Have I Been Pwned](https://haveibeenpwned.com/API/v3#PwnedPasswords)
  whether the password appeared in a breach. Only the first 5 characters
  of the password's SHA-1 leave the cluster (k-anonymity, with padded
  answers); the match is made by the control plane. The request goes
  through the [outbound guard](/guide/hardening#outbound-requests) to
  `api.pwnedpasswords.com`; when it fails or takes over 3 seconds, the
  local rules alone decide.

The policy is read by each replica at most every 30 seconds.

## Two-factor and single sign-on

**Two-factor (TOTP).** Any user with a password turns it on under Account:
scan the QR code with an authenticator app, confirm a code, keep the ten
recovery codes (each works once). Then a password sign-in also needs a
code; a code works once. Turning it on signs out the user's other sessions.
An admin can turn it off for a user who lost their phone. API tokens and
single sign-on do not ask for it.

**Passkeys.** Under Account, *Add passkey* registers one with the
browser: on this device (Touch ID, Windows Hello), a phone, a security key
or a password manager. A user may have up to 20, named and removable. A
passkey then signs in without a password (*Sign in with a passkey*; the
device checks your fingerprint, face or PIN). For a user with two-factor
sign-in on, it also stands in for the code after the password. Adding one
needs a sign-in in the last 15 minutes or the password, so a stolen session
cannot plant a passkey. An admin can remove a user's passkeys (a lost
device). Passkeys are bound to the host name flotila is reached at
(`FLOTILA_PUBLIC_URL`, or the request's host): they do not work on another
admin domain. flotila asks for no attestation, so any authenticator works.
The browser must export the public key (`getPublicKey()`): current Chrome,
Edge, Safari and Firefox do.

**Sessions.** A browser sign-in lasts 12 hours. Account lists your signed-in
browsers (address, browser, how it signed in, when it was last active) and
revokes one or all others. An admin does the same for any user under Users
(*Sessions*); *Sign out everywhere* also ends sessions that have no record
(issued by an older flotila, or while the cluster had no quorum). A
revocation reaches every control-plane replica within 10 seconds. Signing out,
changing the password and turning on two-factor end sessions too.
An admin can shorten sessions with a [session policy](#session-policy).

**Sign-in history.** Account lists your sign-ins of the last 90 days:
when, the address (the client's, from the edge's `X-Forwarded-For`, which
honours [`TRUSTED_PROXIES`](/guide/edge#behind-a-cdn-or-load-balancer) behind a CDN; the header
counts only from trusted proxies, as for [token allowlists](#token-ip-allowlists),
and the same address is what failed sign-ins are throttled by), the browser
("Firefox on Linux"), how (password, password + code, passkey, password +
passkey, single sign-on) and the result: signed in, failed (a wrong
password, code or passkey) or refused (a disabled account). Admins see any
user's under Users (*Sign-in history*), or with
`GET /api/users/{name}/signins`. A user keeps the newest 100 entries of
90 days, at most 50 of them failures, so a flood of wrong passwords cannot
push the real sign-ins out.

- **New device.** A sign-in from a browser and network (the /24 of an IPv4
  address, the /48 of an IPv6 one) the account has not signed in from in
  90 days is marked *new device* and sent as the `auth_new_device` event:
  to the event log, to the channels that subscribe to it, and by email to
  the user: to their email [contact methods](/guide/notifications#on-call-and-escalation)
  (through the email channel each names), or else to the email an SSO link
  names, through the first email channel. Without an email channel no
  email is sent; the event still is. An account's very first recorded
  sign-in is not "new" (nothing is known before it).
- **Repeated failures.** The fifth failed attempt on an account within 15
  minutes (since its last successful sign-in) is one `auth_failures`
  event (sent by default to new channels). The fifth is also where sign-in
  throttling starts.
- **Not recorded:** attempts on usernames that do not exist (an attacker
  could otherwise create a record per guessed name; they are throttled and
  logged by the control plane only), sign-ins refused by an SSO provider
  or its limits (they rarely name an account), API tokens, and
  [CI token exchanges](/guide/ci), which have no user account and are
  `LOGIN` audit events of `ci:<project>/<rule>`.

**Single sign-on.** Admins add providers under Users (or
`PUT /api/sso/providers/{name}`): any OpenID Connect issuer (Google,
Microsoft, GitLab, Keycloak, Authentik, …), GitHub, or a SAML 2.0
identity provider (below). Register
`https://<admin host>/api/sso/<name>/callback` at the provider
(`FLOTILA_PUBLIC_URL` overrides the host the request came in on).

```
PUT /api/sso/providers/google
{"kind":"oidc","title":"Google","issuer":"https://accounts.google.com",
 "client_id":"…","client_secret":"…","domains":["firma.sk"],"auto_create":"viewer"}

PUT /api/sso/providers/github
{"kind":"github","client_id":"…","client_secret":"…","orgs":["acme"]}
```

- Who gets in: `domains` (verified email), `orgs` (GitHub) and `groups`
  (the OIDC `groups` claim) limit it; then a user must be linked, or
  `auto_create` (a role) creates an account on first sign-in (it needs a
  limit, else anyone with a Google account would get in).
- Linking: `PUT /api/users/eva {"sso":{"google":"eva@firma.sk","github":"eva"}}`.
  The first sign-in pins the provider's stable id, so a recycled email or
  a renamed GitHub login cannot take the account over.
- SSO users need no password; roles, projects and tokens work as for anyone.
  `client_secret` is write-only. Sign-ins are in the audit log as `sso:<name>`.

### SAML

For Okta, Microsoft Entra ID, ADFS, JumpCloud, Google Workspace and other
SAML 2.0 identity providers, add a provider of kind `saml`. At the identity
provider, create a SAML app with:

- **ACS (reply) URL**: `https://<admin host>/api/sso/<name>/callback`
- **Entity ID (audience)**: `https://<admin host>/api/sso/<name>/metadata`
  (flotila's metadata is served there too, for IdPs that import it)
- **NameID**: a stable id (persistent) or the email; attributes `email`,
  `displayName` and `groups` if you limit by groups

Then give flotila the IdP's metadata, by URL (read on every save) or as XML:

```
PUT /api/sso/providers/okta
{"kind":"saml","title":"Okta","metadata_url":"https://acme.okta.com/app/…/sso/saml/metadata",
 "domains":["firma.sk"],"groups":["flotila"],"auto_create":"viewer"}
```

The email comes from `email_attribute` (default: `email`, `mail`, the
Entra ID email claim, or the NameID when it is an email), the name from
`name_attribute`, groups from `groups_attribute` (default `groups`, or the
Entra ID groups claim). flotila checks the signature against the
certificate in the metadata, the issuer, audience, recipient and validity,
and that the response answers the sign-in this browser started; sign-ins
started at the identity provider (IdP-initiated) are refused. Users are
linked by the email as for OpenID Connect, and the NameID is pinned.

### Group mappings

A provider's `group_mappings` turn the groups people have at the identity
provider into flotila access: each maps a group (a value of the OpenID
Connect `groups` claim, of the SAML groups attribute, or a GitHub
organisation login) to a team, a role in a project, or both. Under Users,
edit the provider and add rows under **Group mappings**; the preview below
them picks a user who signed in through the provider, shows the groups
they had then (matching ones marked) and what the mappings would give.

```
PUT /api/sso/providers/okta
{"kind":"saml", …, "group_mappings":[
  {"group":"platform-ops","team":"ops"},
  {"group":"shop-devs","project":"shop","role":"deployer"},
  {"group":"shop-leads","project":"shop","role":"admin"}]}
```

- They are applied at **every sign-in** through the provider: groups the
  user joined add their team and role, groups they left take back what
  their mapping gave. A sync that fails refuses the sign-in, so a role the
  provider took away cannot outlive it.
- **Project roles** from mappings are kept on the user per provider, apart
  from the roles an admin gives (they show with a shield next to the user).
  With several matching mappings for one project, the highest role counts;
  the user's role there is the highest of the account role, their own and
  their teams' bindings and these. A mapping never changes the account
  role or a binding an admin set.
- **Teams**: a mapping adds the user to the team and records that it did.
  Only such memberships are removed again: someone an admin put in the team
  by hand stays when their groups change. Teams managed by SCIM cannot be
  mapped (SCIM sets their members); a mapped team must exist when saving.
- Changing the mappings applies them at once to everyone who signed in
  through the provider, from the groups of their last sign-in. Removing the
  provider, or unlinking a user from it, takes back what it gave.
- Every change is an `sso_groups_synced` event in the event log (who, which
  provider, why: sign-in, mappings changed, provider removed) and is in the
  user's sign-in history with the groups that matched.
- `GET /api/sso/providers/{name}/groups` lists each linked user's groups
  from their last sign-in (at most 100) and what the mappings gave.
- GitHub: organisation logins compare without case, and flotila asks for
  `read:org` once a provider has mappings. OpenID Connect and SAML groups
  compare exactly. SAML providers send groups only when the app at the
  identity provider releases them (an attribute `groups`, or set
  `groups_attribute`).

## SCIM provisioning

With SCIM the identity provider creates, updates and deactivates flotila
accounts itself, and syncs its groups into teams. Turn it on for a
provider under Users (**Enable SCIM**) or with
`POST /api/sso/providers/{name}/scim`, which returns the token once; give
the identity provider the base URL `https://<admin host>/api/scim/<name>/v2`
and the token (Bearer). A new token replaces the old one;
`DELETE /api/sso/providers/{name}/scim` turns SCIM off and keeps the accounts.

- **Users** are the accounts linked to the provider and those SCIM made.
  `userName` is the linked email; new accounts get the provider's
  `auto_create` role (viewer when unset), and a username made from the
  email. `active: false` disables the account: it cannot sign in and its
  sessions and API tokens stop working (admins can also disable a user,
  `PUT /api/users/{name} {"disabled":true}`). `DELETE` removes it. SCIM
  never changes roles.
- **Groups** become teams marked as the provider's: SCIM sets their name
  and members, admins give them roles in projects (bindings). Members
  must be users of the provider (made by its SCIM or linked to it); other
  accounts are refused with 400. The team's
  name is made from the group's display name (`Platform Ops` →
  `platform-ops`).
- Supported: `GET/POST /Users`, `GET/PUT/PATCH/DELETE /Users/{id}`, the
  same for `/Groups`, filters `userName eq "…"`, `externalId eq "…"` and
  `displayName eq "…"`, paging, `/ServiceProviderConfig` and
  `/ResourceTypes`. Changes are in the audit log as `scim:<name>`.

::: warning Admins linked to the provider
SCIM can disable or delete accounts linked to its provider, admins
included: the identity provider is the source of truth, and someone who
leaves the company should lose access to flotila too. It never disables
or deletes the **last enabled admin**: that request is refused with 409
(`mutability`) until another admin exists. Whoever controls the identity
provider (or its SCIM token) can still disable every other admin, so keep
a way in that does
not depend on it: at least one local admin without SSO (with 2FA), and
the [break-glass root token](/guide/hardening#break-glass-only).
:::

## Invites

Instead of choosing a password for someone and passing it on, an admin
**invites** them (Users page, Invites; `POST /api/invites`; `flotila
invites create`). An invite carries the account to be made: role, project
limit, roles in single projects, teams, and an expiry (7 days unless set,
1 hour to 30 days). It is a single-use link `<flotila>/invite/<token>`:

```sh
flotila invites create deployer -email jana@example.com -projects shop -teams shop-devs -expires 3d
```

- With an `email` and an email [notification channel](/guide/notifications),
  the link is mailed through the first email channel (by name). The link is
  also shown once to the admin, so it can be passed on another way.
- The invitee opens the link and picks a **username and password** (the
  same rules as for any user). With `require_2fa` they also scan a TOTP
  secret and enter a code, and get their recovery codes on the spot.
- Or they **continue with single sign-on**: the provider's identity is
  linked to the new account (pinned to the provider's subject, as at a
  first sign-in). The provider's `domains`, `orgs` and `groups` still
  apply; its `auto_create` plays no part. An identity that already has an
  account cannot take an invite. This works for OpenID Connect, GitHub and
  SAML providers alike (the invite travels in the signed sign-in state).
- Accepting signs the new account in and deletes the invite with a
  check-and-set write, so a link makes one account even if it is posted
  twice at once. Used, revoked, expired and unknown links all answer 404,
  and each such attempt counts as a failed sign-in of the address (20 in
  five minutes block it for a while).
- An invite never grants more than its maker has: the role is at most the
  admin's own, and the roles in projects (its own bindings and those of
  its teams) at most the admin's there. Teams managed by SCIM cannot be
  joined by invite.
- Only the token's SHA-256 is stored (`flotila/invites/<hash>`); the token
  itself is never kept. `GET /api/invites` lists pending and expired
  invites; revoke one with `DELETE /api/invites/{id}` or `flotila invites
  revoke ID`. Expired ones are cleared when the next invite is made.
- `user_invited` and `invite_accepted` go to the [event log](/guide/events)
  and to channels that subscribe to them.

## Project limits

**Projects.** A viewer or deployer can be limited to projects: `PUT /api/users/{name} {"projects":["shop"]}`. A limited user sees and changes only apps and databases of those projects and cannot link or clone databases of others. Admins are always global.

## Roles in projects and teams

The account role applies everywhere the user may go. A **binding** gives a
higher role in one project, and makes that project visible to a limited
user:

```sh
# a viewer everywhere who deploys in shop and runs the blog
curl -X PUT $FLOTILA/api/users/eva -H "Authorization: Bearer $TOKEN" \
  -d '{"role":"viewer","bindings":[{"project":"shop","role":"deployer"},{"project":"blog","role":"admin"}]}'
```

A **team** gives its members bindings together (Users page, Teams):

```sh
curl -X PUT $FLOTILA/api/teams/shop-devs -H "Authorization: Bearer $TOKEN" \
  -d '{"description":"Shop developers","members":["eva","jan"],"bindings":[{"project":"shop","role":"deployer"}]}'
```

A user's role in a project is the highest of their account role (where
their project limit allows), their own bindings and their teams'.
Bindings only raise a role, never lower it.

What a role in a project covers: everything about that project, its apps
and databases (`/api/apps/{id}`, `/api/addons/{id}`, including new ones),
`/api/projects/{project}/...` (environments, env groups, webhooks, project
settings), and the deployer work that names a project: rollouts (they
pick only apps in projects where you deploy), image watches (they need a
project in the selector unless you deploy everywhere), uptime checks,
status pages and incidents, templates and `flotila apply`. An admin of a
project manages its environments and settings, but its **quota** only
changes with a global admin. Admin work about no single project uses the
account role: users and teams, the cluster, edge, components, registries,
notifications and alerts.

Existing users need nothing: `role` and `projects` keep their meaning.

For a role needed only now and then, [just-in-time access](/guide/access)
grants it for a few hours on request, approved by a project admin.

## Limited API tokens

A token can be narrower than its user, e.g. for a CI job that should only
deploy one project:

```sh
curl -X POST $FLOTILA/api/me/tokens -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"CI: shop","projects":["shop"],"role":"deployer"}'
```

`projects` limits it to those projects (it sees nothing else, and outside
any project it can only read); `role` caps it below the user's role in
every project. Neither can give more than the user has, and a limited token
(projects, or a role below admin) cannot create tokens or change
allowlists: it could otherwise make itself a token with the user's full
access. In the UI: **Limit to projects or a lower role** under
the token name (Account, or a user's Tokens).

## Token expiry

A token can expire: `expires_in` (`90d`, `2w`, `12h`, or a duration like
`36h30m`) or `expires_at` (RFC 3339), at least an hour away. After it the
token is refused with 401 (`token "…" expired at …; create a new one`),
like a revoked one; it stays in the list, marked expired, until revoked.
A token made with an expiring token (`/api/me/tokens`) expires no later
than the caller: without an expiry it gets the caller's, and a later one
is refused with 422.

```sh
curl -X POST $FLOTILA/api/me/tokens -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"CI: shop","expires_in":"90d"}'
flotila tokens create "CI: shop" -expires 90d
```

An admin can set a **maximum lifetime** for the cluster (Users → API
tokens, or `PUT /api/tokens/settings {"max_days": 90}`; 0 removes it).
With one, every new token needs an expiry within it. It applies only to
tokens created after it was set: tokens without an expiry, including all
made before flotila had expiry, keep working until revoked. To enforce it
on them too, revoke them (the unused token list below helps find them).

The notify loop sends `token_expiring` 7 days and a day before the expiry
and `token_expired` when it passes, each once, to the token's owner (their
[personal notifications](/guide/notifications#personal-notifications), or
else their email) and to channels that subscribe to them. A token made with
less than 7 days to live gets only the 1-day notice.

Each token records when it was last used (at most once an hour; the token
lists show it). **Unused tokens** on the Users page (`GET
/api/tokens/unused?days=30`, `flotila tokens unused`) lists every user's
tokens idle for that many days, counted from creation for a token never
used (and for tokens older than this record, from their creation), with
Revoke.

## Dormant accounts and unused tokens

An admin can have flotila disable accounts and revoke API tokens nobody
uses (Users → Dormant accounts and unused tokens, or `PUT
/api/dormancy/policy`):

- `users_days`: disable an account without activity for this many days.
  Activity is a successful sign-in (password, passkey or single sign-on),
  the use of any of its API tokens, its creation, and an admin enabling it
  again after the policy disabled it (it then gets a full period).
- `tokens_days`: revoke an API token not used for this many days (counted
  from creation for a token never used).
- `warn_days` (default 7): the owner is warned this many days before.
- `include_managed`: also accounts a single sign-on provider manages
  (provisioned by [SCIM](#scim-provisioning), or SSO without a password).
  Off by default: the identity provider decides about those.
- `exempt_users`, `exempt_tokens`: account names and token IDs left alone
  (break-glass accounts, a CI token used once a quarter). An exempt
  account's tokens still follow `tokens_days`; exempt them too if needed.

Each period is 0 (off) or 7-3650 days, and `warn_days` (1-90) must be
shorter than both.

```sh
curl -X PUT $FLOTILA/api/dormancy/policy -H "Authorization: Bearer $TOKEN" \
  -d '{"users_days":90,"tokens_days":60,"warn_days":7,"exempt_users":["breakglass"]}'
```

A loop on the control plane (hourly, under a lease) first warns: an
`account_dormant` or `token_dormant` event goes to the owner's inbox, to
their email (or the `via` of their
[personal notifications](/guide/notifications#personal-notifications)) and
to channels that subscribe to these events, naming the day it acts. A
warning always comes first, so saving a policy never disables anyone
sooner than `warn_days` later, however long they have been idle. Signing in
or using the token in the meantime cancels it. On the day, the account is
disabled (its sessions end and its tokens are refused, as when an admin
disables it; an admin enables it again on the Users page) or the token is
revoked, and a second event of the same kind says so.

Never acted on: the last enabled admin (when every admin is dormant, the
most recently active one stays, and the `dormancy` health check warns),
the root token (it is no account), CI tokens (they live minutes),
disabled accounts and their tokens, and expired tokens (refused anyway).

`GET /api/dormancy/preview` lists what the policy would act on now (the
card shows it while you edit, before saving): accounts and tokens idle at
least the period minus `warn_days`, each with `status` `warn` (warned on
the next run), `warned` (waiting until `due`), `act` (disabled or revoked
on the next run) or `kept` (exempt, managed by SSO, or the last admin).
The card also lists the last actions. The `dormancy`
[health check](/guide/cluster#health-checks) reports the policy and, while
there is none, the accounts and tokens unused for 90 days.

## Token IP allowlists

A token can be limited to the addresses it is used from: `allow_ips`, up
to 20 IPv4/IPv6 CIDR ranges or single addresses. A request with the token
from anywhere else is refused with **403** (`API token "…" is not allowed
from 192.0.2.10 (allow_ips)`) and an `audit` event `DENY-IP` (once a minute
per token and address), so a leaked CI token is useless outside the CI's
network.

```sh
curl -X POST $FLOTILA/api/me/tokens -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"deploy-bot","allow_ips":["203.0.113.0/24","2001:db8::/32"]}'
flotila tokens create deploy-bot -allow-ip 203.0.113.0/24,2001:db8::/32
flotila tokens allow <id> -allow-ip 198.51.100.7      # change it; none = anywhere
```

In the UI: **Limit to projects or a lower role** under the token name
(Account, or a user's Tokens) has the allowlist; the token lists show it
with *IPs* to change it (`PATCH /api/me/tokens/{id} {"allow_ips":[…]}`).
A token with an allowlist makes tokens only inside it (none given inherits
it) and cannot change allowlists. [CI trust rules](/guide/ci) take
`allow_ips` too: checked at the exchange and on each use of the token it
gave.

The address checked is not the one a client claims: `X-Forwarded-For`
counts only when the connection comes from a trusted proxy, and it is read
from the right, skipping trusted proxies. Trusted are loopback and private
ranges, the cluster's Nomad nodes (the edge), the edge's
[`TRUSTED_PROXIES`](/guide/edge#behind-a-cdn-or-load-balancer) (a CDN in
front of it) and the control plane's `FLOTILA_TRUSTED_PROXIES` (CIDRs,
space or comma separated, e.g. a load balancer outside the cluster; an
item of the variable `nomad/jobs/flotila`, read when the job starts). If
the control plane is reached through a proxy that is none of these, every
request looks like it comes from that proxy, and allowlisted tokens are
refused: add it to `FLOTILA_TRUSTED_PROXIES`.

## Token scopes

A token can also be limited to the kinds of work it is for: `scopes`, any
of the names below. Each API route needs one scope; a token without
scopes may use every route its role allows (as before), and scopes never
raise the role: a viewer token with `deploy` still cannot deploy.

| Scope | Routes |
|-------|--------|
| `read` | reading: lists, status, metrics, settings, export, plan (comes with every other scope) |
| `deploy` | saving apps and databases, builds, redeploys, rollbacks, rollouts, canaries, pause/sleep, deploy hooks, apply, promote |
| `env` | changing env: an app's `env` and its services' own (PUT/PATCH, `env_import`, `env_restore`), env groups, `.env` previews |
| `logs` | app, database and build logs, log search, traces, terminal recordings |
| `exec` | the terminal, file copy, one-off runs, `flotila proxy` |
| `addons` | database data: SQL console, schema, insights, dumps, credentials, database users, the storage browser, backups, restores, upgrades |
| `admin` | every other change: projects, users, tokens, settings, checks, status pages, on-call, notifications |

A request outside the token's scopes is refused with **403** (`the token's
scopes (deploy) do not include logs`). The `deploy` scope saves an app but
not its env: a PUT or PATCH that changes env values needs `env` as well
(a PUT that omits `env` keeps it, so CI that only changes the image needs
just `deploy`). Without `logs`, a deploy failure explanation comes without
its log lines, and saving an app as a template with `include_values`
needs `env`. A one-off run's output is streamed from the logs, so
`flotila run` needs `exec` and `logs`.

```sh
curl -X POST $FLOTILA/api/me/tokens -H "Authorization: Bearer $TOKEN" \
  -d '{"name":"CI: shop","projects":["shop"],"scopes":["deploy"]}'
flotila tokens create "CI: shop" -projects shop -scope deploy
```

In the UI: **Limit to projects, a lower role, addresses or scopes** under
the token name; the token lists show the scopes. A token with scopes makes
tokens only within them (none given inherits them). [CI trust
rules](/guide/ci) take `scopes` too, read on every use of the tokens they
gave, and so does MCP: its tools call the API with the caller's token.

## Right-sizing token scopes

Tokens are often made with more scopes (or none: everything the role
allows) and more projects than they need. flotila records what each API
token and each CI trust rule's tokens actually use: per
[scope](#token-scopes) and per project the first and last use. A route
counts as its scope; work a route refuses without another scope counts
too (an app save that changes env counts as `env`). Optional extras do
not: log lines in a deploy explanation or `deploy -wait` progress are
left out for a token without `logs`, so narrowing such a token away from
`logs` drops them rather than failing. Request paths and bodies are
never kept. Each control-plane
replica collects the uses in memory and merges them into
`flotila/token-usage/` every 5 minutes, so the last few minutes may be
missing after a replica stops.

The token lists (Account → API tokens, Users → a user's tokens) show
**uses 2 of 7 scopes** next to each token. After 14 days of recorded
history, for a token at least 14 days old, a token that used a strict
subset of what it has gets a suggestion:

- `suggested_scopes`: the scopes it used (`read` alone when it only read);
- `suggested_projects`: the projects its requests were about, offered
  only when it did nothing a token limited to projects could not do: no
  changes outside a single project (cluster settings, routes naming
  projects in the body) and no admin reads like the user list. Lists
  (apps, databases, events) still answer, but only with the suggested
  projects.

**Narrow to used** (with a confirmation) sends the suggestion as a PATCH:

```sh
curl -X PATCH $FLOTILA/api/me/tokens/$ID -H "Authorization: Bearer $TOKEN" \
  -d '{"scopes":["deploy"],"projects":["shop"]}'
flotila tokens usage            # every token: used against granted, suggestions
flotila tokens usage $ID        # one token in detail
flotila tokens narrow $ID       # apply the suggestion
```

A PATCH only narrows: each scope and project must be among what the token
already has (a token without scopes or projects may be narrowed to any),
and an empty list, meaning all, is refused with 422. Like other token
changes it needs the `admin` scope; a token limited to projects, a role,
addresses or scopes may narrow only itself. The usage kept from before a
narrowing still shows in `used_scopes`, but only granted scopes count in
"uses N of M". Every
change is in the audit log. CI trust rules show the same view in the
project's CI trust card, from their tokens' usage; **Narrow to used**
saves the rule with fewer scopes.

## Session policy

Admins set an idle timeout and an absolute lifetime for browser sessions
under **Users → Session policy** (`PUT /api/sessions/policy
{"idle_minutes":30,"max_hours":8}`, stored in `flotila/session-policy`):

- `idle_minutes` (0 = none, 15-720): a session not used that long ends.
  Activity is the session's *last active* time, which flotila records at
  most every 5 minutes, so the timeout is accurate to about 5 minutes. A
  UI tab that is left open keeps polling and counts as activity.
- `max_hours` (0 = the default 12 hours, 1-12): a session ends this long
  after sign-in.

A session past either gets 401 (`the session was idle for more than 30
minutes; sign in again`) on its next request, on every replica within 30
seconds of a change. The sessions lists (Account, Users → *Sessions*) show
when each session ends. API tokens are not sessions: the policy does not
apply to them (use [expiry](#token-expiry) and
[IP allowlists](#token-ip-allowlists)).

## Step-up re-authentication

Sessions can last hours, so a browser left open or a stolen session cookie
should not be enough for the actions that hand out access or cannot be
undone. These need the user to have signed in, or confirmed who they are,
within the last `reauth_minutes` of the [session policy](#session-policy)
(default **10**, `0` turns it off; **Users → Session policy**):

- API tokens: creating one, changing a token's allowlist; CI trust rules.
- Your password, authenticator app, recovery codes and passkeys; an
  admin's reset of someone else's.
- The two-factor, session, token, rate limit and hardening policies.
- Users, teams, invites, SSO providers and their SCIM tokens.
- Deleting a project or an environment; deleting an app or database with
  `purge` or `purge_data` (moving one to the [trash](/guide/trash) does not
  ask).
- Revealing a database's credentials, making temporary credentials.
- The backup repository and its key rotation.

Otherwise the request gets `403 {"error":"reauth_required"}`. The UI then
asks in a dialog: the password (and the code from the authenticator app,
or a recovery code), **Use a passkey**, or **Continue with** a single
sign-on provider the account is linked to. Confirmed, the action goes on
by itself; single sign-on leaves the page (OpenID Connect with
`prompt=login` and `max_age=0`, SAML with `ForceAuthn`, so the provider
asks again; GitHub cannot be made to) and comes back to it, and the action
is then done again. The provider must vouch for the same account: another
identity, or one that would make a new account, is refused.

A sign-in starts the window, so right after signing in nothing asks. The
time is the session record's `reauth_at` (Account → *Sessions*); every
replica sees a confirmation at once. Confirmations go through the sign-in
limits (5 failures per account, 20 per address in 5 minutes) and are in
the sign-in history (Account) as `reauth:password`,
`reauth:password+totp`, `reauth:passkey` or `reauth:sso:<provider>`.

API tokens, CI tokens, deploy hooks and the root token are not sessions
and are never asked (limit tokens with [scopes](#token-scopes),
[expiry](#token-expiry) and [IP allowlists](#token-ip-allowlists)); the
CLI uses tokens, so it rarely meets this. A CLI or script that does get
`reauth_required` uses a browser session's cookie: confirm in the UI or
use a token.

## Rate limits

flotila limits how fast one client may call the API, so a runaway script
or a CI loop cannot starve the control plane. Each credential has a token
bucket per class of request: a browser session, an API token, the tokens
of one [CI trust rule](/guide/ci) and a [deploy hook](/guide/builds).
Routes without sign-in (login, passkey and SSO sign-in, the CI token
exchange, invites, deploy/alert/git webhooks, heartbeat pings, badges,
status pages, `/ack/` and dump links) count per client address, as do
requests whose credentials fail. The address is the one
[token allowlists](#token-ip-allowlists) use: `X-Forwarded-For` counts only
from trusted proxies.

| Class | Default | What counts |
|---|---|---|
| `read` | 1200 / min | `GET` requests |
| `write` | 300 / min | `POST`, `PUT`, `PATCH`, `DELETE` |
| `exec` | 300 / min | terminals and other websockets (`logs -f`, proxies), file copy, the SQL console |
| `auth` | 300 / min | routes without sign-in and failed authentication, per address |

A bucket holds one minute's worth of requests, so a client may burst up to
the limit and then gets limit/60 requests a second. Over it the answer is
`429 Too Many Requests` with `Retry-After` (seconds until the next request
fits) and an error naming the class. The first refusal of a credential and
class in a minute is written to the audit log (method `RATE-LIMIT`), and
every refusal counts in the metric `flotila_api_rate_limited_total{class}`
(see [control plane metrics](/guide/cluster#control-plane-metrics)).

Admins change the limits under **Users → Rate limits** (`PUT
/api/rate-limits {"read":600,"write":120}`, stored in
`flotila/rate-limits`): a class left out takes the default, `0` turns it
off, otherwise 10-100000 requests a minute. Replicas re-read the limits
within 30 seconds. The card also lists the credentials this replica
refused lately.

Never limited: the root token (`FLOTILA_TOKEN`), dev mode (`FLOTILA_DEV=true`) without users,
and flotila's own in-process calls (environment copies, `flotila apply`,
approvals replayed, templates). Tools of the [MCP endpoint](/guide/mcp)
count as the caller's requests. The edge's own calls (`/_flotila/...`:
sign-in checks, probes, waking apps) and `/metrics` are not limited.

::: info Per replica
Buckets live in each replica's memory and are not shared. With two
replicas behind the edge, a client spread over both may make up to twice
the limit; a restart empties them. This keeps the check free of Nomad
writes on every request.
:::

## Two-factor policy

Admins can require a second factor (an authenticator app or a passkey)
under **Users → Two-factor policy** (`PUT /api/two-factor/policy
{"enabled":true,"roles":["admin","deployer"],"grace_days":14,"exempt_sso":true}`,
stored in `flotila/2fa-policy`):

- `roles`: whose highest role (account role, roles in projects, their
  teams' roles) is one of these must have one; empty = everyone.
- `grace_days` (0-90): how long a covered user without a second factor
  has, counted from when the policy was turned on, or from the account's
  creation for a newer account. Changing the policy while it is on keeps
  that start; turning it off and on again restarts it.
- `exempt_sso`: accounts without a password that can only sign in through
  [single sign-on](#two-factor-and-single-sign-on) are left to the identity
  provider's own MFA.

During the grace period the UI shows a banner with the deadline. After
it, the user's browser sessions can only set up a second factor: every
other call answers 403 with `"code": "2fa_required"`, and the UI shows the
setup page (authenticator app or passkey) until one is added. `GET /api/me`
tells a session where it stands (`two_factor.status`: `ok`, `grace`,
`blocked`, `exempt`). The Users page marks users who are out of policy
and lists them under the policy. API tokens, CI tokens and the install
token are not sessions and are not affected. The
[health check](/guide/cluster#health-checks) *Two-factor sign-in of admins* says whether
the policy covers admins without a second factor. The policy is read by
each replica at most every 30 seconds.
