# Deploy button

The deploy button turns a repository's address into a running app. Open
**`#/new?repo=<url>`** on your flotila (or *Git repository* in an empty
environment's **Import…** menu, or *Deploy a git repository* in the command
palette): flotila reads the repository, works out how to build and run it,
and fills in the project, environment, app and database. One click creates
them and starts the first build.

```
https://flotila.example.com/#/new?repo=https://github.com/you/app
https://flotila.example.com/#/new?repo=https://gitlab.com/team/mono&ref=release&path=services/api
```

| Parameter | |
|---|---|
| `repo` | The repository: an https URL on GitHub, GitLab or Gitea/Forgejo, or `git@host:owner/name`. |
| `ref` | A branch, tag or commit. Default: the repository's default branch. |
| `path` | A directory of the repository (a monorepo's app): detection looks there and the app builds with it as its context. |

The page needs the deployer role; creating a new project needs an admin
(a deployer picks one of their projects).

## What flotila looks at

Detection is the same code as [`flotila init`](/guide/cli#set-up-an-app)
(`internal/detect`): it lists the one directory and reads only the files it
knows, and nothing from the repository is ever run or cloned for it.

- **The stack**: a `Dockerfile` (its `EXPOSE` is the port, else 8080),
  `package.json` (3000; a Vite front end that only builds becomes a
  [static site](/guide/builds#static-sites)), `go.mod` (8080),
  `requirements.txt` or `pyproject.toml` (8000), `Gemfile` (3000),
  `composer.json` (8080), an `index.html` (a static site). Without a
  Dockerfile the app builds with Railpack. Files over 1 MiB count as
  missing.
- **A database**: `DATABASE_URL`, `POSTGRES_URL`, `MYSQL_URL`,
  `MONGODB_URL` or `REDIS_URL` in `.env.example` (or `.env.sample`,
  `.env.template`, `.env.dist`), else a database image in a compose file.
  The page offers to create one (`<app>-db`, backed up daily) and link it, so the app gets
  the variable.
- **A `flotila.yaml`** (or `flotila.yml`) next to the code wins:
  - a **project file** (`project:`, `environments:`, as `flotila export` or
    `flotila init` write it): the page puts in the project and environment
    you pick (renaming the file's only environment) and hands it to
    [plan and apply](/guide/as-code), so you see every change first;
  - an **app's repository config** (`services`, `cron`, `release`, `env`):
    the app gets it as `source.config_path`, so [every build applies
    it](/guide/builds#config-in-the-repository); the services it names
    become the app's first services.

The port, the name, the domain (the cluster's
[apps domain](/guide/domains#the-apps-domain) gives one that works at once)
and the database can be changed before the deploy, and everything is an
ordinary app afterwards.

## Private repositories

flotila reads a repository through the first connection that can see it:
a [GitHub App connection](/guide/github) installed on it, or a
[GitLab or Gitea connection](/guide/gitlab) on its host. The app is then
created with that connection, so pushes build it and commit statuses go
back. Without one, a public repository is read anonymously: GitHub through
its API (one call for the default branch, one for the listing) and
`raw.githubusercontent.com` for the files; other hosts through GitLab's or
Gitea's API. Addresses on private networks are refused unless an admin
allows *GitOps sources* there under [Hardening → Outbound
requests](/guide/hardening#outbound-requests).

## A button for your README

The page shows the snippet for the repository it read. The link goes to a
small page on flotila.dev that asks the reader for *their* flotila's address
(remembered in their browser) and opens `#/new?repo=…` there, so one button
works for everyone:

```markdown
[![Deploy to flotila](https://flotila.dev/deploy-button.svg)](https://flotila.dev/deploy.html?repo=https%3A%2F%2Fgithub.com%2Fyou%2Fapp)
```

```html
<a href="https://flotila.dev/deploy.html?repo=https%3A%2F%2Fgithub.com%2Fyou%2Fapp"><img src="https://flotila.dev/deploy-button.svg" alt="Deploy to flotila"></a>
```

Add `&path=` (and `&ref=`) for an app in a subdirectory. For a team's own
cluster, link straight to `https://<your flotila>/#/new?repo=…`; the page
shows that link too.

Commit a `flotila.yaml` to make the result exact: whatever detection would
guess, the file says.

## API

`GET /api/detect?repo=&ref=&path=` (deployer) answers what the page shows and
changes nothing: the stack, the files read, the database, the
`flotila.yaml` (`config`), how it was read (`via`: `github`, `git` or
`public`, and the `connection`) and `app`, the app's PUT body. `github=` or
`git=` names a connection to use; `project=` and `environment=` are put into
a project file. See the [API reference](/reference/api).
