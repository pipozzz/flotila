# GitLab and Gitea

Connect a GitLab instance (gitlab.com or self-managed) or a Gitea or
Forgejo instance (Codeberg, self-hosted) with an access token, and git apps
pick their repository and branch from a list:

- saving an app adds flotila's webhook to its repository (once; nothing to
  copy by hand);
- every push to an app's branch builds that commit and deploys it;
- merge requests (GitLab) and pull requests (Gitea) become
  [preview environments](/guide/previews) when the project has previews
  on, with a comment that links them;
- each build shows on its commit as a status (`flotila/<environment>/<app>`):
  building, deploying, deployed (with the app's URL) or failed.

For GitHub, use a [GitHub App](/guide/github) instead: it gives builds
short-lived tokens for one repository.

## Connect

In the UI: **System → GitLab and Gitea → Add connection**. Pick the kind,
give it a name (apps refer to it, e.g. `gitlab`), the instance's address
and an access token. flotila checks the token right away and shows whose
it is.

The token:

- **GitLab**: a personal, group or project access token with the `api`
  scope, of a user who is a **Maintainer** of the repositories (adding a
  webhook needs it). A group access token covers every project of the
  group.
- **Gitea / Forgejo**: an access token with read and write on
  *repository* and read on *user*, of a user who may manage the
  repositories' webhooks.

Builds clone with the connection's token (GitLab has no short-lived
per-repository tokens to hand out), so give it to a user that sees only
what flotila should build. The token is write-only: the API never returns
it, and omitting it on an edit keeps the stored one.

flotila must be reachable from the instance at its public URL (the one you
opened the UI at, or `FLOTILA_PUBLIC_URL`): the webhook is
`<url>/hooks/git/<name>`. GitLab sends the webhook's secret as
`X-Gitlab-Token`; Gitea and Forgejo sign the body (HMAC-SHA256).

```sh
curl -X PUT $FLOTILA/api/git/connections/gitlab -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"gitlab","url":"https://gitlab.com","token":"glpat-…"}'
```

## Use

In an app's **Source**, choose **Git repository**, then the connection, the
repository and the branch (and the [builder](/guide/builds#builders)). As
code:

```yaml
apps:
  web:
    source:
      git: gitlab                           # the connection
      repo: https://gitlab.com/acme/shop/web  # subgroups work on GitLab
      ref: main
```

`source.token` is not used with `source.git`. A branch name builds the
branch's newest commit (resolved when the build starts); pushes build the
pushed commit. Terraform: `source { git = "gitlab" … }`.

## Removing

**Remove** forgets the token (refused while apps use the connection). The
webhooks flotila added stay on the repositories and are refused from then
on; delete them there.
