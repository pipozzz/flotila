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

**Projects.** A viewer or deployer can be limited to projects: `PUT /api/users/{name} {"projects":["shop"]}`. A limited user sees and changes only apps and databases of those projects and cannot link or clone databases of others. Admins are always global; only they create projects and environments.
