# Just-in-time access

Standing admin rights in production are a risk, so people often hold
less than they occasionally need. Just-in-time access lets a user ask for a
higher role in one project for a few hours, with a reason. Someone else
approves it, and the role ends by itself.

## Turn it on per project

A project admin sets the policy in the project's settings (Just-in-time
access), in `flotila.yaml` or through the API:

```
PUT /api/projects/shop
{"environments": ["staging", "production"],
 "access": {"max_hours": 8, "approvers": "release", "break_glass": true}}
```

- `max_hours`: the longest request, 1 to 168.
- `approvers`: a team whose members approve, next to the project's admins
  (optional).
- `break_glass`: a request may approve itself in an emergency (see below).
- `credentials`: [temporary database credentials](/guide/database-users#temporary-credentials)
  in the project need an elevation in force, and end with it.

Omitting `access` in a PUT keeps it, and `"access": {}` turns it off. Only
an admin of the project changes it. Requests already approved run to their
end.

## Ask, approve, end

Requests are made on the Access page, with the CLI or through the API:

```sh
flotila access request -p shop -role admin -for 2h -reason "rotate the prod database password"
flotila access                        # yours, and those you decide
flotila access approve ac-4f1e9a7c20b1 -m "go ahead"
flotila access reject ac-4f1e9a7c20b1 -m "deployer is enough"
flotila access revoke ac-4f1e9a7c20b1 # end it early (the requester too)
flotila access cancel ac-4f1e9a7c20b1 # withdraw your pending request
```

- **Who can ask:** any signed-in user (or a user's API token) who sees the
  project. They may ask for `deployer` or `admin`, but only for a role
  higher than the one they already have there. A user has one pending
  request per project at a time.
- **Who approves:**
  - an admin of the project by account role or by a binding;
  - a member of the `approvers` team.

  An admin by an approved request of their own does not count, so
  elevations cannot approve each other. Nobody approves their own request.
- **When it applies:** an approved request raises the role from that
  moment until `until` (the approval plus the hours asked for). It works
  like a [binding](/guide/sign-in#roles-in-projects-and-teams): it only
  raises the role, and a [limited API token](/guide/sign-in#limited-api-tokens)
  still caps it. `GET /api/me` lists the elevations in force under
  `elevations`, and the role in `project_roles`.
- **Lapsing:** a pending request nobody answers lapses after 24 hours.
  Finished requests are kept for 30 days.

## Session grants

The same requests carry grants for terminals, file copies, proxies and
console writes in one app or database of a protected environment
(`kind: session`, 15 minutes to 4 hours) when the project's
`terminal.require_approval` is on. They need no access policy, never
raise a role, and are decided by the same people plus the protected
environment's approvers team. See
[Reasons and approvals](/guide/terminal-recording#reasons-and-approvals).

## Break glass

Where the policy allows it, a request with `break_glass` (the checkbox on
the Access page, `-break-glass` in the CLI) is in force at once, without
an approval. It sends `access_break_glass` to the
[notification channels](/guide/notifications), which subscribe to it by
default. An admin can revoke it like any other elevation.

## Audit

Every request, approval, rejection and revocation is an API write in the
[event log](/guide/events) (`audit`). The notify loop also records
`access_requested`, `access_decided` and `access_break_glass`, which
channels can pick.

## Access review

An access review answers "who can touch this project, how, and is any of
it stale?" in one list, the way a SOC 2 or ISO 27001 review asks for it.
Admins of the project (and cluster admins) open it in the project's
settings (Deploy safety → Access review), with `flotila access review`,
or through `GET /api/projects/{p}/access-review`:

```sh
flotila access review -p shop                 # the rows with their flags
flotila access review -p shop -flag unused_90d
flotila access review -p shop -csv > shop-access.csv
flotila access review -p shop -attest -m "Q4 review: revoked 2 tokens"
```

Each row is one principal with access to the project:

| Kind | What it shows |
|---|---|
| user | the role in the project and how it comes about: the account role, a binding, a team, an [SSO group mapping](/guide/sign-in) |
| team | a team with a binding in the project and its members |
| token | an API token of a user with access: owner, role cap, scopes, project limit, expiry, last use, IP allowlist |
| ci_trust | a [CI trust rule](/guide/ci) of the project and its last exchange |
| deploy_hook | a [deploy hook](/guide/builds) of one of the project's apps and its last call |
| invite | a pending [invite](/guide/sign-in#invites) that would give access |
| elevation | [just-in-time access](#ask-approve-end) in force |

Rows carry flags to filter on:

- `admin`: admin in the project;
- `unused_90d`: not used for 90 days (users: no sign-in and no token use;
  tokens, rules and hooks: no use since, or since creation);
- `never_expires`: a token without an expiry, or a deploy hook;
- `no_2fa`: a user who signs in with a password and has neither TOTP nor a
  passkey;
- `broad`: a token with neither a project limit nor scopes;
- `disabled`: a disabled account (or a token of one);
- `sso_managed`: a user or team managed by SSO or SCIM;
- `expired`: a token past its expiry that still exists.

Taking access away goes through the usual routes, as the reviewer: revoke
a token, remove a user's or team's binding, delete a CI trust rule or a
deploy hook, revoke an invite, end an elevation. The card selects rows and
does them in one go after one confirmation; each row offers only what the
reviewer may do (users, teams, invites and other users' tokens need a
cluster admin). An account role is changed on the Users page; access from
an SSO group mapping, at the identity provider.

**Export and attestation.** `?format=csv` (Export CSV in the card,
`flotila access review -csv`) downloads the rows; cells that a spreadsheet
would read as a formula are quoted. "Mark as reviewed" (`POST
.../access-review/attest` with an optional note) records who reviewed it
and when, with the number of rows and flagged rows, in
`flotila/access-reviews/<project>` (the last 20); the card shows the last
review. A review interval (`PUT .../access-review/settings
{"every_days"}`, 7-730 days, off by default) sends `access_review_due` to
the [notification channels](/guide/notifications) when no review was
marked in that time (again each interval it stays overdue) and adds a
line to the [project digest](/guide/notifications).
