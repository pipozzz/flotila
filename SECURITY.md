# Security policy

## Supported versions

flotila is at 0.x (see [Stability](https://flotila.dev/reference/stability)).
Security fixes go into the **latest minor release** only, as a new patch or
minor release. Older releases do not get backports: upgrade to the latest
release to get a fix ([Upgrading](https://flotila.dev/guide/upgrading)).

| Version | Supported |
|---|---|
| latest 0.x minor (see [Releases](https://github.com/pipozzz/flotila/releases)) | yes |
| older releases | no |

The Terraform provider follows the same rule: its latest release.

## Security model

What flotila protects, its trust boundaries, who is trusted with what and
the known limits are in the
[security model](https://flotila.dev/reference/security-model). A problem
listed there as a known limit is not a vulnerability by itself; a way
around a boundary it describes is.

## Signed releases

Release images and files are signed with cosign keyless signatures (GitHub
Actions OIDC, logged in Rekor) and ship SPDX SBOMs; `bootstrap.sh --verify`
and `cli.sh --verify` check them. The exact `cosign verify` commands are in
[Verify the release](https://flotila.dev/guide/install#verify-the-release).
CI checks dependencies with `govulncheck` and `npm audit`; Dependabot
proposes updates weekly.

## Reporting a vulnerability

Please do not open a public issue, pull request or discussion for a
security problem.

Report it privately through GitHub's private vulnerability reporting:
on the repository page open **Security → Report a vulnerability**
(<https://github.com/pipozzz/flotila/security/advisories/new>).

Include what you can of:

- the affected version or commit, and how flotila was installed;
- the component (control plane API, UI, edge, `bootstrap.sh`, CLI,
  Terraform provider, a rendered job);
- steps to reproduce or a proof of concept;
- the impact as you see it (for example: which role can do what it should
  not).

## What to expect

These are goals, not promises; flotila is maintained by a small team.

- An acknowledgement within **3 working days**.
- A first assessment (confirmed or not, severity) within **10 working
  days**.
- A fix in a release as soon as practical, announced in the release notes
  and in [CHANGELOG.md](CHANGELOG.md), and a GitHub security advisory for
  confirmed vulnerabilities. You are credited there unless you prefer not
  to be.

Please give us a reasonable time to release a fix before disclosing the
problem publicly.
