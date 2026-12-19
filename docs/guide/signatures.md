# Image signatures

A project can require that the images it deploys are signed with
[cosign](https://docs.sigstore.dev/cosign/signing/signing_with_containers/)
by a key you trust. A deploy of an unsigned image, or one signed by
nobody you trust, is refused with the reason; a verified image runs pinned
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
    "sign_builds": true
  }
}
```

- `require`: refuse deploys of images without a good signature, in
  `environments` (none listed: all of the project's).
- `keys`: trusted public keys, as `cosign generate-key-pair` writes
  `cosign.pub` (ECDSA, Ed25519 or RSA).
- `sign_builds`: flotila signs the images it builds for the project's git
  apps with the project's own key, made the first time and kept where only
  the control plane reads it. That key is trusted too; its public half is
  shown as `public_key` (and in the UI, to copy).

Omitted `signatures` in a PUT keeps the policy; `{}` removes it.

## When the check runs

When an app's image changes: creating or updating the app, `PATCH`,
`flotila apply`, rollouts and image watches, a pushed build's deploy and
deploying an earlier build. Redeploys of the image an app already runs
are not checked again (an app that ran before the policy keeps running
and can still be edited); the image it was verified at stays pinned. A
build that fails the check is not deployed, and its deploy shows in the
[event log](/guide/events) as `deploy_failed`.

The app's **Config** tab shows the key that signed its image and the
digest it runs. **Check an image** in the project settings (or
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
`--new-bundle-format=false`). Keyless signatures (Fulcio certificates and
the Rekor log) are not supported yet; transparency log entries are not
required, so signing with `--tlog-upload=false` works.

To check an image flotila signed outside flotila:

```sh
cosign verify --key flotila.pub --insecure-ignore-tlog IMAGE
```
