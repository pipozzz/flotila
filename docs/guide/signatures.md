# Image signatures

A project can require that the images it deploys are signed with
[cosign](https://docs.sigstore.dev/cosign/signing/signing_with_containers/)
by a key you trust, or keyless by an identity you trust (a CI workflow
through [Sigstore](https://www.sigstore.dev/)). A deploy of an unsigned
image, or one signed by nobody you trust, is refused with the reason; a verified image runs pinned
to the digest that was checked, so pushing something else over its tag
afterwards changes nothing that runs.

Set it in the project's settings (**Image signatures**), with
`PUT /api/projects/{project}` (`signatures`), or in Terraform
(`flotila_project.signatures`). Changing it needs the admin role in the
project.

```json
PUT /api/projects/shop
{
  "environments": ["staging", "production"],
  "signatures": {
    "require": true,
    "environments": ["production"],
    "keys": [{"name": "github-ci", "public_key": "-----BEGIN PUBLIC KEY-----\n..."}],
    "identities": [{"issuer": "https://token.actions.githubusercontent.com",
                    "subject": "https://github\\.com/acme/web/\\.github/workflows/release\\.yml@refs/tags/v.+"}],
    "sign_builds": true,
    "require_provenance": true
  }
}
```

- `require`: refuse deploys of images without a good signature, in
  `environments` (none listed: all of the project's).
- `keys`: trusted public keys, as `cosign generate-key-pair` writes
  `cosign.pub` (ECDSA, Ed25519 or RSA).
- `identities` (up to 20): trusted keyless signers, see
  [Keyless signatures](#keyless-signatures).
- `sign_builds`: flotila signs the images it builds for the project's git
  apps with the project's own key, made the first time and kept where only
  the control plane reads it. That key is trusted too; its public half is
  shown as `public_key` (and in the UI, to copy).
- `require_provenance`: where `require` applies, the image also needs
  [SLSA provenance](#build-provenance) signed by a trusted key. Needs
  `require` and a trusted key or `sign_builds` (keyless attestations are
  not checked).

Omitted `signatures` in a PUT keeps the policy; `{}` removes it.

## When the check runs

When an app's image changes: creating or updating the app, `PATCH`,
`flotila apply`, rollouts and image watches, a pushed build's deploy and
deploying an earlier build. Redeploys of the image an app already runs
are not checked again (an app that ran before the policy keeps running
and can still be edited); the image it was verified at stays pinned. A
build that fails the check is not deployed, and its deploy shows in the
[event log](/guide/events) as `deploy_failed`.

The app's **Config** tab shows the key or identity that signed its image
and the digest it runs. **Check an image** in the project settings (or
`POST /api/projects/{project}/signatures/verify` with `{"image"}`) tells
what a deploy of an image would find, without deploying it.

## Signing in CI

```sh
cosign generate-key-pair                 # once: cosign.key (secret), cosign.pub (trusted in flotila)
docker push ghcr.io/acme/web:1.4.0
cosign sign --yes --key cosign.key ghcr.io/acme/web:1.4.0
```

The control plane reads signatures from the image's registry with the
[registry credentials](/guide/registries) stored in flotila, and so needs
to reach it. flotila verifies signatures stored the classic cosign way: the
tag `sha256-<digest>.sig` next to the image (cosign 2, or cosign 3 with
`--new-bundle-format=false`), and Sigstore bundles cosign 3 attaches to the
image as OCI referrers (the referrers API, or the `sha256-<digest>` tag on
registries without it). For key pairs, transparency log entries are not
required, so signing with `--tlog-upload=false` works.

To check an image flotila signed outside flotila:

```sh
cosign verify --key flotila.pub --insecure-ignore-tlog IMAGE
```

## Build provenance

Every git build gets a [SLSA v1 provenance](https://slsa.dev/spec/v1.0/provenance)
statement: an [in-toto Statement](https://github.com/in-toto/attestation/blob/main/spec/v1/statement.md)
about the image's digest (an image index for a multi-platform build) with the
predicate type `https://slsa.dev/provenance/v1`. Once the build succeeds and
before it is deployed, the control plane attaches it to the image the way
`cosign attest` does: a DSSE envelope in the manifest tagged
`sha256-<digest>.att` next to the image. When the project signs its builds
(`sign_builds`), the envelope is signed with the project's key; otherwise it
is stored unsigned, a record rather than a proof.

The statement names:

- the builder `https://flotila.dev/builder` with flotila's and BuildKit's
  versions, the build ID as the invocation, and when the build started and
  finished;
- the source: the repository (without credentials), the ref asked for and
  the commit built (`resolvedDependencies`: `git+<repository>@<ref>` with
  `gitCommit`), or `upload` for a [local directory](/guide/builds#from-a-local-directory);
- the builder (Dockerfile, Railpack or static site), the Dockerfile's path
  and context, and the sha256 of the Dockerfile or Railpack's build plan the
  build used, as the build printed it;
- the names of the [build arguments and secrets](/guide/builds#build-arguments-and-secrets),
  never their values; the platforms; the cache mode;
- BuildKit's own attestation manifests in the image index as byproducts,
  when BuildKit made them.

Each build's provenance shows on the app's **Builds** tab (*Provenance*:
signed, unsigned or failed, with the summary, the verification against the
project's trusted keys and the statement to download), with
`GET /api/apps/{id}/builds/{build}/provenance`, and in the app's
[security checklist](/guide/security-checklist) (*Build provenance (SLSA)
signed*). Builds from before provenance have none until they are deployed
again from the Builds tab, which attaches it then.

With `require_provenance`, a deploy where signatures are required needs a
provenance attestation of the same digest signed by a trusted key: flotila's
own builds with `sign_builds`, or a CI that attests its images with a key
you trust:

```sh
cosign attest --yes --key cosign.key --type slsaprovenance1 \
  --predicate provenance.json ghcr.io/acme/web:1.4.0
```

The app's signature check then records the key and the repository and
commit the provenance names. To check flotila's provenance outside flotila:

```sh
cosign verify-attestation --key flotila.pub --insecure-ignore-tlog \
  --type slsaprovenance1 IMAGE
```

## Keyless signatures

Keyless signing (`cosign sign` without `--key`) needs no key to keep
secret: cosign gets a certificate from Sigstore's Fulcio that is valid for
ten minutes and names who signed, from the OIDC token of the CI job or
account, and records the signature in Sigstore's public Rekor log. A
trusted identity is that name:

- `issuer`: the OIDC issuer, exactly: `https://token.actions.githubusercontent.com`
  (GitHub Actions), `https://gitlab.com` (GitLab CI),
  `https://accounts.google.com` (Google accounts and service accounts), or
  any other https URL.
- `subject`: a regular expression that must match the whole subject of the
  certificate: the workflow's URI for CI jobs, the email for accounts.
  For GitHub Actions it is
  `https://github.com/<owner>/<repo>/.github/workflows/<file>@<ref>`, so
  `https://github\.com/acme/web/\.github/workflows/release\.yml@refs/tags/v.+`
  trusts the release workflow of `acme/web` on version tags only (escape
  the dots; without `@refs/...` any branch, including one from a pull
  request, would count).

```yaml
# .github/workflows/release.yml
permissions:
  id-token: write   # the OIDC token cosign signs with
  packages: write
steps:
  - uses: sigstore/cosign-installer@v3
  - run: |
      docker push ghcr.io/acme/web:${GITHUB_REF_NAME}
      cosign sign --yes ghcr.io/acme/web@${DIGEST}
```

flotila checks, for a signature of the image's digest:

- the certificate chains to Fulcio's certificate authority that was valid
  when the signature was made, and is for code signing;
- its issuer and subject match a trusted identity;
- the signature verifies with the certificate's key;
- the Rekor log signed its promise to include exactly this signature,
  certificate and content (the signed entry timestamp), and that time lies
  within the certificate's ten minutes.

Signature timestamps from a timestamp authority (RFC 3161) and the
certificate's embedded log proofs (SCTs) are not checked, and entries of
Rekor v2 (which have no signed entry timestamp) are not supported yet.

### Sigstore's trust root

Fulcio's certificates and Rekor's keys come from Sigstore's
[TUF repository](https://tuf-repo-cdn.sigstore.dev), which rotates them.
flotila updates it at most once a day while a policy trusts an identity,
verifying each new TUF root with the keys of the one before (starting from
the root built into the release), and keeps the result in
`flotila/sigstore`. When the repository cannot be reached, the copy from
the last update is used, else the one built into the release.

`FLOTILA_SIGSTORE_TUF` on the control plane points at a mirror of the TUF
repository instead, or `off` uses only the trust root built into the
release (air-gapped clusters; update flotila to follow Sigstore's
rotations). `GET /api/signatures/trust-root` shows which one is in use
(`?refresh=true`, admin: update now).
