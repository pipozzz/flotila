# Users and sign-in

Sign in with a user's password (session cookie, used by the UI) or send
`Authorization: Bearer <token>`: a user's API token (`flt_…`) or
`FLOTILA_TOKEN`, the install token (full access; use it to create the first
admin, then keep it as break-glass).

| Role | Can |
|---|---|
| viewer | read apps, databases, builds, metrics, logs. No stored secrets (but logs show whatever the app prints). |
| deployer | + create/update/delete apps, builds, rollback, create databases, see credentials, list backups |
| admin | + users, delete databases, restore |

## Two-factor and single sign-on

**Two-factor (TOTP).** Any user with a password turns it on under Account:
scan the QR code with an authenticator app, confirm a code, keep the ten
recovery codes (each works once). Then a password sign-in also needs a
code; a code works once. Turning it on signs out the user's other sessions.
An admin can turn it off for a user who lost their phone. API tokens and
single sign-on do not ask for it.

**Single sign-on.** Admins add providers under Users (or
`PUT /api/sso/providers/{name}`): any OpenID Connect issuer (Google,
Microsoft, GitLab, Keycloak, Authentik, …) or GitHub. Register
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
and databases (`/api/apps/{id}`, `/api/dbs/{id}`, including new ones),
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
cannot create tokens. In the UI: **Limit to projects or a lower role** under
the token name (Account, or a user's Tokens).
