# Security checklist

Each app has a **security score**: a checklist of what makes a container
harder to misuse once someone breaks into the app, and of what its image
brings along. The checklist is on the app's **Security** tab, above the
scan's findings; the project's apps sorted by score (lowest first) are in
project settings → Deploy safety → **Security score**.

The checks only read: the app's record, the image's config (read from its
registry with the cluster's credentials, cached for a few minutes) and the
image's last [scan](/guide/scanning). Env values and config file contents
are never returned.

## The checks

Per service:

| Check | Pass when | Otherwise |
|---|---|---|
| Runs as a non-root user | the service's `container.user` is a non-root user, or it sets none and the image's `USER` is not root | fail; *warn* when the image's config could not be read (unknown) |
| Read-only root filesystem | `container.read_only` | warn |
| No new privileges | `container.no_new_privileges` | warn, **one-click fix** |
| Capabilities dropped | `container.cap_drop` includes `ALL` | warn |
| No secrets in plain config files | no [config file](/guide/config-files) without `secret` looks like it holds a secret (a private key, a cloud or GitHub/Slack/Stripe token, a password in a URL, `password = …`, `api_key: …`) | fail; the file is named, never its content |
| HTTPS with security headers | services with domains only: the [security headers preset](/guide/edge#response-headers) is on (the edge always redirects http to https) | warn, **one-click fix** |

For the app as a whole and its image:

| Check | Pass when | Otherwise |
|---|---|---|
| Image pinned by digest or signed | the image is `name@sha256:…`, or its [signature](/guide/signatures) was verified | warn |
| Build provenance (SLSA) signed | the build the app runs has [SLSA provenance](/guide/signatures#build-provenance) signed with the project's key, or a deploy verified the image's provenance; only for git apps and images whose provenance was checked | warn when unsigned, missing (built before provenance) or its making failed |
| Image scanned, no critical or high vulnerabilities | the last scan found none | fail with the counts; warn when scanning is off, the image was not scanned yet or the scan failed |
| Credentials in env are named as secrets | no env value of the app (or a service's own env) [looks like a credential](/guide/env#credentials-in-env-values) under a key the secret patterns, `secret_keys` and `not_secret_keys` do not name | warn with the keys and the kinds (never the values); they are masked and reminded already; confirm them in `secret_keys` or dismiss them in `not_secret_keys` |
| Repository scanned, no committed secrets | git apps only: the newest build's [secret scan](/guide/builds#secret-scanning) found nothing outside `source.secret_scan.ignore` | fail with the files, lines and rules (never the values); warn when scanning is off, no build was scanned yet or the scan did not run |
| Output prints no secrets | no secret env value was seen (and [masked](/guide/logs#masked-secrets)) in the app's output in the last 30 days | fail with the keys (never the values); warn when the project turned masking off; **Dismiss** (deployer, `DELETE /api/apps/{id}/security/secret-leaks`) clears it once the app is fixed |

The fields are described under [container options](/guide/concepts#container-options)
and [hardening](/guide/hardening#app-containers). Sidecars are not scored.

## The score

A pass counts 1, a warning ½, a failure 0; the score is the share of the
checks, 0-100, with a grade: **A** from 90, **B** from 75, **C** from 60,
**D** from 40, else **F**. The project's score is the average of its apps.

## One-click fixes

Some fixes are safe for nearly every app, and the checklist offers them as
a **Fix** button (and **Fix all**): turning on `no_new_privileges` and the
security headers preset. Each is an ordinary `PATCH /api/apps/{id}` sent
as you, so [approvals](/guide/approvals), [freezes](/guide/freezes) and
[policies](/guide/policies) apply as to any change, and the app is
redeployed. The others (a user, a read-only root filesystem, dropping
capabilities) depend on the app and say what to change: try them in a test
environment first.

## CLI, API and MCP

```sh
flotila security                  # the linked app (or -a project/env/name)
flotila security -fix             # apply the one-click fixes as one PATCH
flotila security -p shop -e prod  # the project's apps by score
```

`-json` prints the API's answer. The API is
`GET /api/apps/{id}/security` (checks with `status`, `detail`, `fix` and,
where safe, `patch`: the body for `PATCH /api/apps/{id}`) and
`GET /api/projects/{project}/security?environment=`
([API reference](/reference/api)); AI agents use the MCP tool
`app_security` ([MCP](/guide/mcp)).
