# Deploy approvals

A protected environment does not take a deployer's changes directly:
each one waits until someone else approves it. Use it for production,
where you want a second pair of eyes on every deploy, or for the
"four eyes" rule an audit asks for.

## Protecting an environment

Project settings → **Deploy approvals**: turn it on per environment
and, optionally, name an **approvers team** and the number of
**approvals** a change needs (see [Required approvals](#required-approvals)).
Only an admin of the project changes this. In the API, `flotila.yaml`
and Terraform:

```yaml
# flotila.yaml
project: shop
protected:
  - environment: production
    approvers: release      # a team; optional
    required: 2             # approvals from different people; 1-3, default 1
environments:
  production: …
```

```sh
curl -X PUT $FLOTILA/api/projects/shop -H "Authorization: Bearer $TOKEN" \
  -d '{"environments":["production","staging"],
       "protected":[{"environment":"production","approvers":"release","required":2}]}'
```

Omitted `protected` keeps what the project has; `[]` removes it.

## What waits

When a **deployer** (someone without the admin role in the project)
does one of these in a protected environment, the request is stored
instead of applied, and answered with `202` and the approval:

- creating, changing (PUT or PATCH) or deleting an app;
- creating or changing a database (deleting one is for admins anyway);
- env groups of that environment, and the project-wide ones (they reach
  every environment);
- a [rollout](/guide/rollouts) whose targets include an app there (a
  rollout that reaches two protected environments is refused: narrow
  its labels);
- retrying a release command, deploying a past build (rollback);
- `flotila apply`: each change there waits on its own, the others are
  applied, and the result lists the approval of each waiting change.

Deploying a local directory (`flotila deploy -dir`) is refused in a
protected environment: the upload is not kept for later.

**Admins of the project deploy directly**, and so does the root token.

A **push** to the git branch of an app there still builds the image,
but the deploy waits: the approval (asked by `git push`) deploys that
build. A newer push replaces an older build still waiting (the older
one is marked rejected, "superseded by build …"), so approving always
ships the latest one you were asked about.

The UI tells you a change waits (a note on the form and a one-line banner
on the app's page with **Review**; click it for the list); the CLI says so and exits with [code 3](/guide/cli#scripts), so a script does
not go on as if it were deployed.

## Approving

The **Approvals** page lists what waits (the sidebar shows how many),
with who asked, when, and the fields the change touches (names only:
env values are secrets and are never shown). **Show changes** on a
change to an app or a pushed build shows the
[deploy diff](/guide/concepts#deploy-history): each setting's old and new
value, and for a build the commits it brings. Who may decide:

- an admin of the project, or
- a member of the environment's approvers team,

but never the person who asked. **Approve** applies the change exactly
as it was asked for, through the same code path as a direct request (so
validation, quotas and the [image scan policy](/guide/scanning) still
apply), as the approver; the audit log records both names. If applying
it fails (say the change no longer validates), the approval is marked
`failed` with the error. **Reject** drops it; the person who asked can
**withdraw** their own.

If the app, database or env group **changed since the request** (someone
else's change was applied in between), the approval is marked stale and
approving it is refused with `409`: replaying the request as it was
could undo the newer change. Look at the target again, then **Approve
anyway** (`"force": true`, `flotila approvals approve ID -force`), or
reject it and ask for a fresh change.

## Required approvals

An environment's `required` (1 to 3, default 1) is how many approvals a
change there needs: with `2`, the **two-person rule**, two different
people approve before anything ships. Each approval is recorded with who
gave it and when (`approvals` on the approval, `[{"user","at","comment"}]`);
`required` and `missing` say how far it is.

- Every approver counts on their own: two members of the approvers team
  are two approvals, a team is never one. The same user approves once
  (a second try is refused with `409`), and the person who asked never
  approves.
- Each approver needs the right to approve, as with one approval: an
  admin of the project or a member of the approvers team.
- **The last approval applies the change**, as that approver: the replay
  runs with their identity, and the audit entry and the
  `approval_decided` event name every approver. Until then the change
  only waits (`200` with `"status":"partially approved"` and `missing`).
- **Any rejection ends it**, also after some approvals.
- Staleness is checked when the last approval would apply the change:
  that approver sees the `409` and approves with `force`. Earlier
  approvals are recorded whatever the target looks like.
- Two approvers at the same moment do not lose an approval nor apply the
  change twice: the record is updated with a check-and-set and the
  slower one counts again.
- The count is the environment's setting when an approval is given:
  raising it makes waiting changes need more, lowering it lets the next
  approval apply them. Records from before the setting count as 1.

During a [deploy freeze](/guide/freezes) only an admin of the project
approves (an approvers team member gets `423`).

A change waits at most 7 days, then expires. Decided approvals are
listed for 30 days. A comment can go with either decision.

From the command line:

```sh
flotila approvals                 # what waits
flotila approvals show ap-3f9c21a0b7d4    # what it would change, old -> new
flotila approvals approve ap-3f9c21a0b7d4 -m "after the sale"
flotila approvals approve ap-3f9c21a0b7d4 -force   # it changed meanwhile: apply anyway
# with required: 2 the first approval prints what is still missing:
#   update app shop/production/api: approved 1 of 2 (alice); waiting for 1 more from other approvers
flotila approvals reject  ap-3f9c21a0b7d4 -m "needs a maintenance window"
```

## Notifications

`approval_requested`, `approval_partial` and `approval_decided` are
[notification](/guide/notifications) and [event](/guide/events) types:
send the first to the approvers' Slack channel, the last back to the
team. `approval_partial` is one approval of a change that needs more
(who, `1 of 2`, what is missing); personal subscriptions get it only
when they may still approve. The [project digest](/guide/notifications#digests)
counts the waiting changes and lists the partly approved ones with the
approvers' names.

A Slack channel with a signing secret puts **Approve** and **Reject**
buttons on `approval_requested` and `approval_partial` messages. A click
runs as the flotila user the Slack account is linked to, through the same
route as the UI: the same roles and approvers team, never the one who
asked, the required count (a partial approval keeps the buttons for the
next approver), freezes, lockdowns and archives, and the audit log shows
`via slack`. A change that is stale needs the UI (review and force). See
[Slack buttons](/guide/notifications#slack-buttons).

## Terminals in protected environments

A project's `terminal.require_approval` extends protection to sessions:
terminals, file copies, proxies and SQL console writes in a protected
environment need a short grant an approver gives, with a reason. See
[Reasons and approvals](/guide/terminal-recording#reasons-and-approvals).

## Notes

- Dangerous **admin** actions (deleting projects, purging, security
  policies, admin accounts, …) have their own approval: the
  [two-person rule](/guide/hardening#two-person-rule), where a second
  cluster admin approves.

- A waiting change is replayed as it was: with `force`, a PUT replaces
  what changed in between (the approver sees the fields it touches).
  Prefer PATCH (`flotila env set`, the app page's quick actions) for
  small changes. Rollouts, release retries and builds are not checked
  for staleness: they apply to whatever is there when approved.
- The stored request may carry env values; it lives in Nomad Variables
  under `flotila/approvals/` (readable by the control plane only) and is
  removed once the change is decided.
