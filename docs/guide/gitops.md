# GitOps

A project can follow a `flotila.yaml` kept in git. Each push to the
followed branch is planned against the project, like `flotila plan`. In
apply mode, a new version of the file is applied like `flotila apply`, with
the same validation, roles, approvals and audit log. The file is the one
[Projects as code](/guide/as-code) describes; start from
`flotila export <project>`.

Set it up in the project's settings (**GitOps → Follow a file**) or with the
API:

```sh
curl -X PUT $FLOTILA_URL/api/projects/shop/gitops -H "Authorization: Bearer $TOKEN" -d '{
  "repo": "https://github.com/acme/infra", "github": "acme",
  "branch": "main", "path": "shop/flotila.yaml", "mode": "apply"}'
```

## Where the file comes from

| Source | Fields | Pushes |
|---|---|---|
| A repository of a [GitHub App connection](/guide/github) | `github`, `repo`, `branch`, `path` | through the connection's webhook |
| A repository of a [GitLab or Gitea connection](/guide/gitlab) | `git`, `repo`, `branch`, `path` | flotila adds the repository's webhook when you save |
| Any URL | `url` (http or https) | none: read every `interval` |

`branch` defaults to `main` and `path` to `flotila.yaml`. Besides pushes,
the file is read every `interval` (default `5m`, from `1m` to `24h`). One
control-plane replica at a time checks a project.

## Modes

- **`plan`** (the default) changes nothing. When the project differs from
  the file, the status is **drift**: the changes are listed and the
  `gitops_drift` event is sent once for each set of changes.
- **`apply`** applies each new version of the file. A change made outside
  the file (in the UI, say) is drift. It is reported and not undone, unless:
  - **`self_heal`** is on, which applies the file again whenever the project
    drifts from it;
  - an admin applies it once with **Apply the file**, or
    `POST …/gitops/sync?apply=true`.
- **`prune`** deletes apps, databases and env groups that the file does
  not name, in the environments it names, like `flotila apply -prune`.
  Environments are never deleted.
- **`paused`** stops checking.

## Who applies

The changes are made by the worker identity `gitops:<project>` with the
configured **`role`**:

- **`deployer`** (default): changes in
  [protected environments](/guide/approvals) wait for an approval, so the
  status is **waiting**, and [deploy freezes](/guide/freezes) hold. A change
  to the project's own settings (description, previews, freezes,
  policies, signatures) fails with "needs the admin role". Keep those out
  of the file's changes, or use `admin`.
- **`admin`**: like an admin's `flotila apply`. Freezes are not
  overridden.

Only admins set up GitOps. Deployers can **Sync now**.

## Secrets

`flotila apply` fills in `${NAME}` from the CLI's environment, but a
server-side sync has no environment. A file with `${NAME}` placeholders is
refused, so write `null` to keep the current value of a secret instead. Set
secrets once in the UI or with `flotila env set`, reference them from a
[secret store](/guide/env#external-secrets), or commit them
[sealed](/guide/env#sealed-values): `flotila seal -p <project> KEY=-` encrypts a
value with the cluster's public key, and only the server opens it when it
plans the file. `$${` stays the escape for a
literal <code v-pre>${</code>, and <code v-pre>${{app.KEY}}</code>
references work as usual.

## Status

The project's GitOps card and `flotila gitops <project>` show:

- **status**: `pending`, `synced`, `drift`, `waiting` or `error`;
- the commit the file was read at, with a link;
- when the file was checked and applied;
- the changes of the last plan, or the last apply;
- the recent runs: applied, waiting, drift or failed, with who or what
  started them (`push`, `interval` or a user).

An error is recorded once until it changes. Notifications: `gitops_failed`
(on by default), `gitops_applied` and `gitops_drift`; see
[Notifications](/guide/notifications).

```
$ flotila gitops shop
shop follows https://github.com/acme/infra main:shop/flotila.yaml (mode apply, role deployer)
status: drift at 9f2c4e1, checked 2026-12-19 18:02:11, next 18:07:11
  update  app       shop--staging--web [services.web.count]
  …
$ flotila gitops shop sync -apply
```

## API

```
GET    /api/projects/{project}/gitops          config and status ("status":"off" without a config)
PUT    /api/projects/{project}/gitops          config (admin)
DELETE /api/projects/{project}/gitops          stop following; what was applied stays (admin)
POST   /api/projects/{project}/gitops/sync     check now (deployer); ?apply=true also applies drift (admin)
```

See the [API reference](/reference/api) for the fields.
