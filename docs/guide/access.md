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
