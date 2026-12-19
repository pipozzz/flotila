# GitHub

Connect a GitHub App once, and git apps pick their repository and branch
from a list: no tokens to copy, no webhooks to set up per app.

- every push to an app's branch builds that commit and deploys it;
- pull requests become [preview environments](/guide/previews) (when the
  project has previews on), with a comment that links them;
- each build shows on its commit as a status (`flotila/<environment>/<app>`):
  building, deploying, deployed (with the app's URL) or failed;
- builds get a token for just their repository, read-only, valid for an
  hour; nothing long-lived is stored per app.

## Connect

In the UI: **System → GitHub → Connect GitHub**. Give the connection a name
(apps refer to it, e.g. `github`) and, optionally, the organization that
should own the app. flotila sends a manifest to GitHub, which shows the new
private GitHub App for you to confirm; GitHub then sends the browser back
to flotila, which stores the app's key and webhook secret, and opens the
installation page. Install it on the accounts and repositories flotila may
build (all, or selected ones; you can change that later on GitHub).

flotila must be reachable from GitHub at its public URL (the one you opened
the UI at, or `FLOTILA_PUBLIC_URL`): the webhook is
`<url>/hooks/github/<name>`.

The app asks for: contents (read), metadata (read), commit statuses
(write), pull requests (write, for the preview comment), deployments
(write); events push and pull request.

## Use

In an app's **Source**, choose **Git repository**, then the connection,
the repository and the branch (and the [builder](/guide/builds#builders)). As code:

```yaml
apps:
  web:
    source:
      github: github                       # the connection
      repo: https://github.com/acme/web
      ref: main
```

`source.token` is not used with `source.github`. A branch name builds the
branch's newest commit (resolved when the build starts); pushes build the
pushed commit. GitLab and Gitea/Forgejo have [their own
connections](/guide/gitlab); any other git host still works with a URL, a
token and the app's own webhook.

## Commit statuses and deployments

Each build of an app reports on its commit as the status
`flotila/<environment>/<app>`: *Building*, *Deploying*, *Rolling out*
while Nomad replaces the instances, then *Deployed* (linking the first
domain) or *Build failed* / *Deploy failed*.

The deploy of a build is also a GitHub **deployment** of that commit to an
environment named like flotila's (`production`, `staging`, `pr-7`), so the
repository's *Environments* page and its pull requests show what runs
where:

- created when the deploy starts, with the status `in_progress`;
- `success` with the environment's URL (the app's first domain) and a
  link to the builds in flotila, or `failure`; a success makes the
  environment's earlier deployments inactive;
- `production` is marked as the production environment, previews as
  transient; closing a pull request marks its preview's deployments
  inactive.

A GitHub App created before flotila asked for the deployments permission
keeps reporting commit statuses, without deployments: accept the new
permission on GitHub (the app's settings → *Permissions & events* →
Deployments: read and write, then the installation's review request).

## GitHub Enterprise Server

Set `FLOTILA_GITHUB_URL=https://github.example.com` and
`FLOTILA_GITHUB_API=https://github.example.com/api/v3` in the control
plane's environment.

## Removing

**Remove** in the UI forgets the app's key (refused while apps use the
connection). Delete the GitHub App on GitHub too, so its webhook stops.
