# Deploys from CI without a token

GitHub Actions, GitLab CI and other CI systems give each job a signed
OIDC **ID token** that says which repository, branch and workflow it
runs for. A project can trust those tokens: a job whose token matches a
**CI trust rule** exchanges it for a flotila token that is limited to the
project, has the rule's role and lasts minutes. Nothing long-lived is
stored in the CI, so there is nothing to rotate or leak.

## A rule

Project settings → **CI deploys without a stored token** → Add rule
(an admin of the project):

- **CI system**: GitHub Actions, GitLab.com, or another issuer's URL
  (a self-hosted GitLab, Forgejo Actions, anything that publishes
  `/.well-known/openid-configuration`);
- **claims** that must all match the token, `*` matching anything:
  GitHub's `repository`, `ref`, `environment`, `workflow`, `sub`…,
  GitLab's `project_path`, `ref`, `ref_protected`, `environment`…;
  one of `sub`, `repository`, `repository_owner`, `project_path`,
  `namespace_path` (or their `_id`) must be pinned to a value, otherwise
  any repository on the same CI could deploy;
- **role**: `deployer` (default) or `viewer`;
- **token lifetime**: 5-60 minutes (default 15);
- **audience**: what the job asks its token for, `flotila` by default;
- **allowed addresses** (`allow_ips`, optional): up to 20 CIDR ranges the
  exchange and the tokens it gives may be used from, e.g. your self-hosted
  runners' network; elsewhere 403 and an audit entry (see
  [IP allowlists](/guide/sign-in#token-ip-allowlists)). Hosted runners
  change addresses, so leave it empty for them.
- **scopes** (optional): what its tokens are for, e.g. `["deploy"]` for
  a pipeline that only ships images (add `env` if it sets env, `logs` if it
  follows logs); empty = everything the role allows, see
  [token scopes](/guide/sign-in#token-scopes). Changing them applies to
  tokens already given.

```sh
curl -X PUT $FLOTILA/api/projects/shop/ci-trust/web-main -H "Authorization: Bearer $TOKEN" \
  -d '{"issuer":"github","claims":{"repository":"acme/web","ref":"refs/heads/main"}}'
```

Terraform: `flotila_ci_trust`. Removing a rule revokes the tokens it
gave at once (they are checked against the rule on every request).

## GitHub Actions

The job needs `id-token: write`; with `FLOTILA_OIDC=true` the
[CLI](/guide/cli) asks the runner for a token and exchanges it:

```yaml
permissions:
  id-token: write
  contents: read
jobs:
  deploy:
    runs-on: ubuntu-latest
    steps:
      - run: flotila deploy -a shop--production--web -image ghcr.io/acme/web:${{ github.sha }} -wait
        env:
          FLOTILA_URL: https://admin.example.com
          FLOTILA_OIDC: "true"
```

Pin deploys to production further with GitHub environments: a rule with
`environment = production` only matches jobs that run in that
environment (with its reviewers and branch rules).

## GitLab CI

GitLab hands out ID tokens the job declares:

```yaml
deploy:
  id_tokens:
    FLOTILA_ID_TOKEN:
      aud: flotila
  variables:
    FLOTILA_URL: https://admin.example.com
    FLOTILA_OIDC: "true"
  script:
    - flotila deploy -a shop--production--web -image $CI_REGISTRY_IMAGE:$CI_COMMIT_SHA -wait
```

## Other tools

`flotila ci-token` prints the short-lived token, for curl or scripts:

```sh
export FLOTILA_TOKEN=$(flotila ci-token)
curl -H "Authorization: Bearer $FLOTILA_TOKEN" https://admin.example.com/api/apps
```

The exchange itself is `POST /api/auth/ci-token {"token": "<ID token>"}`
(add `"project"` when rules of several projects match). It answers
`{"token","expires","project","role","rule","subject"}`.

## What is checked

- the token's signature, against the issuer's published keys (fetched
  only for issuers a rule names, cached for 10 minutes);
- its issuer, audience and expiry (tokens valid for more than a day are
  refused);
- every claim pattern of the rule.

Each exchange is an `audit` event in the project ("CI token for
repo:acme/web:ref:refs/heads/main …"), and changes made with the token
are audited as `ci:<project>/<rule>`. The rule shows when it was last
used and by which subject. Failed exchanges count towards the sign-in
throttle of the caller's address.

## Deploy hooks

For CI systems without OIDC, a registry's webhook or a cron somewhere
else, an app can have **deploy hooks**: secret URLs that deploy it when
POSTed to, with nothing else to sign in. Create one in the app's
**Settings → Deploy hooks**, with `flotila hooks -a APP create ci`, or as
Terraform's `flotila_deploy_hook`; the URL holds the token and is shown
only then (flotila keeps a hash of it).

```sh
curl -fsS -X POST "$HOOK_URL?tag=v1.4.2"   # an image app: deploy that tag (or ?tag=sha256:…)
curl -fsS -X POST "$HOOK_URL"              # an image app: redeploy (new instances; :latest is pulled again)
curl -fsS -X POST "$HOOK_URL"              # a git app: build its branch and deploy the build
curl -fsS -X POST "$HOOK_URL?ref=v1.4.2"   # a git app: build a branch, tag or commit
```

`tag` and `ref` may also come as a JSON body. A tag replaces only the tag
of the app's image repository; the repository itself cannot change
through a hook. The call runs the same API handler a deployer's
`PATCH` or build does, as `hook:<app>/<name>` with the deployer role in
the app's project: approvals (202 with the approval's ID), freezes (423),
policies and image signatures (422) and the read-only mode (503) apply,
and the change is an `audit` event by the hook. The answer is
`{"app","hook","action","image","build_id","approval","source","reason","error"}` (never
the app's settings) with the handler's status code; the hook list shows
each hook's last call and how it ended. Deleting a hook (or the app)
kills its URL; to rotate, delete it and create one with the same name.

### Registry webhooks

An image app's hook also understands the push webhooks of registries,
so a new tag deploys the moment it is pushed instead of waiting for an
[image watch](/guide/rollouts#image-watches) to poll. Paste the hook's URL as the
registry's webhook:

| Registry | Where | Event | Signed |
| --- | --- | --- | --- |
| Docker Hub | Repository → Webhooks | every push | no |
| GHCR (GitHub) | Repository or organization → Settings → Webhooks, content type `application/json` | *Packages* (`package`) or *Registry packages* (`registry_package`), action `published` | `X-Hub-Signature-256` with the webhook's secret |
| Harbor | Project → Webhooks, notify type http | *Artifact pushed* (`PUSH_ARTIFACT`) | the secret as the auth header (`Bearer <secret>`) |
| Quay | Repository → Settings → Notifications | *Push to repository*, Webhook POST | no |
| anything else | | `{"image": "registry/repo", "tag": "v1"}` (or `"digest"`, or the tag in `image`) | `X-Hub-Signature-256` if you compute it |

flotila reads the pushed repository and tag (or digest) from the
payload and:

- answers **422** when the repository is not the app's image's (compared
  without the tag, lowercase, Docker Hub's `nginx` = `docker.io/library/nginx`);
  the call shows in the hook list like any other;
- deploys the first pushed tag that the hook's **tags** take: globs like
  `v*` or `1.*.*` (at most 10, set when creating the hook, in its
  settings or as Terraform's `tags`). A push of another tag answers 200
  with `"action": "ignored"` and the reason, so registries do not retry
  it. The filter applies to `?tag=` calls too (422 there). A push without
  a tag deploys its digest, only on a hook without tags;
- ignores other events (a GitHub `ping`, a package update, a Harbor pull)
  with 200.

The deploy itself is the hook's normal `PATCH` of the image's tag:
approvals, freezes, policies and image signatures apply, and git apps
refuse registry pushes (they build their own images).

**Signing.** A hook with a **secret** (the UI's *Require a signature*,
`flotila hooks create NAME -secret`, Terraform's `secret`) takes only
calls that carry either `X-Hub-Signature-256: sha256=<HMAC-SHA256 of the
body>` (GitHub's webhook secret) or the secret in `Authorization`
(Harbor's auth header, with or without `Bearer `); anything else is
**401**. Docker Hub and Quay cannot sign: give them a hook without a
secret (the URL is still the secret). A signed call from a script:

```sh
body='{"image":"ghcr.io/acme/web","tag":"v1.4.2"}'
sig=$(printf %s "$body" | openssl dgst -sha256 -hmac "$HOOK_SECRET" | cut -d' ' -f2)
curl -fsS -X POST -H "X-Hub-Signature-256: sha256=$sig" \
  -H 'Content-Type: application/json' -d "$body" "$HOOK_URL"
```

The secret is stored next to the hook in Nomad Variables and never
returned; change or remove it in the hook's settings (`PATCH`) without a
new URL.
