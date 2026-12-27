# AI agents (MCP)

flotila speaks the [Model Context Protocol](https://modelcontextprotocol.io/):
an AI agent (Claude Code, Claude Desktop, Cursor, or anything with an MCP
client) can list your projects and apps, read status, logs, metrics and
events, and deploy, roll back or change env variables. It signs in with an
ordinary [API token](/guide/sign-in), so it can do exactly what that token's
user can: the same role, the same projects, and every change it makes is in
the [event log](/guide/events) as an `audit` event.

## Connecting

The endpoint is `https://<your flotila>/api/mcp` (streamable HTTP). Make a
token under Account → API tokens. A token of a **viewer** keeps the agent
read-only; a deployer's token lets it deploy. Limit the user to projects to
keep the agent inside them.

Claude Code:

```sh
claude mcp add --transport http flotila https://flotila.example.com/api/mcp \
  --header "Authorization: Bearer flt_…"
```

Other clients take a JSON configuration like this one:

```json
{
  "mcpServers": {
    "flotila": {
      "type": "http",
      "url": "https://flotila.example.com/api/mcp",
      "headers": { "Authorization": "Bearer flt_…" }
    }
  }
}
```

Account in the UI shows the endpoint, both snippets and the tools your role
gets.

## Tools

| Tool | Role | |
|---|---|---|
| `whoami` | viewer | the token's user, role and projects |
| `search` | viewer | projects, environments, apps, services, domains, databases, status pages, checks (users and teams for admins) by name, best first |
| `inspect_image` | deployer | an image's ports, volumes, user, health check and env names from its registry, with hints for an app |
| `list_projects` | viewer | projects, environments, counts |
| `list_apps` | viewer | apps (optionally of one project or environment) with image, domains, status, services |
| `get_app` | viewer | an app's definition and env variable names |
| `app_security` | viewer | the security checklist of an app (checks per service, score, fixes), or a project's apps by score |
| `diagnose_app` | viewer | [one checklist of what is wrong](/guide/troubleshooting#diagnose-an-app) with an app and what to do: instances, last deploy, health, memory, CPU, edge, traffic, databases, env, volumes, alerts, image, freezes, error logs |
| `app_status` | viewer | instances (state, health, version, node) and the latest deployment |
| `app_explain` | viewer | [why a deploy failed](/guide/concepts#why-a-deploy-failed) or is stuck, with a hint and the last log lines |
| `build_explain` | viewer | [why a build failed](/guide/builds#when-a-build-fails): the kind, a one-line summary, a hint with a docs link and the matching log lines (the newest failed build without `build`) |
| `app_activity` | viewer | the app's [timeline](/guide/ui#activity): deploys with what changed, builds, env keys, scaling, alerts, incidents, approvals |
| `app_errors` | viewer | the app's [error groups](/guide/logs#error-tracking) from central logs, or one group's latest occurrence |
| `app_traffic` | viewer | [traffic through the edge](/guide/traffic): requests, errors, latency, top paths, referrers, user agents |
| `app_logs` | viewer | the end of one instance's output (the first running one by default), up to 64 KiB |
| `search_logs` | viewer | [central logs](/guide/logs): text, level, range |
| `app_metrics` | viewer | CPU and memory now, or a history range |
| `list_addons` | viewer | databases |
| `addon_schema` | deployer | a postgres/mysql/mariadb database's tables (filter, pages) or one table's columns, indexes and foreign keys |
| `addon_explain` | deployer | [the plan of one statement](/guide/database-insights#explain) as a tree with the expensive nodes and hints; `analyze` runs it read-only and rolls back |
| `list_events` | viewer | the [event log](/guide/events), with type, project and a cursor |
| `env_keys` | viewer | env variable names and env groups; values are never returned |
| `deploy` | deployer | an image app: a new image; a git app: build the branch or a ref and deploy |
| `rollback` | deployer | a git app: deploy the previous successful build (or the given one) |
| `set_env` | deployer | set or remove env variables and redeploy |
| `compare_environments` | viewer | two environments side by side: images, settings, env keys (values only equal or not) |
| `promote` | deployer | the source environment's images (optionally cpu/memory, missing env keys) to the same apps of another; `dry_run` |
| `clone_app` | deployer | an app into another environment or project as a new app (domains, env values, links: as the API) |
| `pause_app`, `resume_app` | deployer | [pause](/guide/pausing) an app (every service to 0, `suspend_cron`) or resume it with its counts |
| `undo_app` | deployer | [undo](/guide/concepts#undo-the-last-change) the app's last change (`dry_run`: only what would change), refused when it changed since |
| `delete_impact` | deployer | [what a delete would break](/guide/trash#before-you-delete-impact-preview): dependents, what is destroyed and kept, cost freed; deletes nothing |

`tools/list` only lists what the token's role may use. Each tool is a
request to the normal API with the agent's token, so the
checks are the API's own: a project-limited user's agent gets a 403 for
another project's app, and while flotila is read-only (an upgrade) writes
come back as an error the agent can show. A failed request is a tool
result with `isError`, with the API's message.

In the event log, an agent's writes carry the token's user and
`via token+mcp`, so you can tell them from the same user's own changes.

## Protocol notes

- `POST /api/mcp` takes one JSON-RPC 2.0 message or a batch and answers
  with JSON (no server-sent event stream, no sessions); notifications get
  `202 Accepted`. `GET` answers 405.
- For a client that wants the whole API rather than the tools, the
  [OpenAPI description](/reference/api#openapi) at `GET /api/openapi.json`
  lists every route with its role and token scope.
- Protocol versions 2025-06-18, 2025-03-26 and 2024-11-05.
- A request with an `Origin` header from another site is refused, so a web
  page cannot use a browser's session against the endpoint.
- Tools that only read are marked `readOnlyHint`; `rollback`, `set_env` and `promote`
  are marked `destructiveHint`, so clients can ask before running them.
