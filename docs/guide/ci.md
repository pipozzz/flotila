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
- **audience**: what the job asks its token for, `flotila` by default.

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
