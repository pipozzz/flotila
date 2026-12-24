# Image scanning

flotila can scan the images your apps run for known vulnerabilities with
[Trivy](https://trivy.dev/). Each app gets a **Security** tab with the
findings of its image; the **Security** page lists every app by its worst
severity. A scan that finds a new critical vulnerability sends the
`vulnerabilities_found` [notification](/guide/notifications), and an
optional policy refuses deploying images with known vulnerabilities of a
chosen severity. The scan also counts in each app's
[security checklist](/guide/security-checklist).

Scanning is off by default. An admin turns it on under Security →
**Scanning settings**, or with the API:

```sh
curl -X PUT $FLOTILA/api/scanning -H "Authorization: Bearer $TOKEN" \
  -d '{"enabled":true,"block_severity":"CRITICAL"}'
```

| Setting | |
|---|---|
| `enabled` | scan the images of all apps (pulled and built) |
| `block_severity` | `CRITICAL`, `HIGH`, `MEDIUM` or `LOW`: refuse deploying an image whose last scan found this severity or worse; empty = never block |
| `rescan_hours` | scan an image again after this many hours (default 24): new vulnerabilities are published for old images |
| `ignore_unfixed` | leave out vulnerabilities without a fixed version |
| `image` | the Trivy image (default `aquasec/trivy:0.76.2`), e.g. a mirror for an air-gapped cluster |

## How scans run

One control-plane replica (it holds the lease `flotila/scans/lease`) checks
every 30 seconds which images are due: images asked for with **Scan now**,
then images never scanned (a new deploy or build), then the oldest results.
It starts one batch job `flotila-scan-<time>` in the `flotila-system`
namespace for up to 10 images, so Trivy downloads its vulnerability
database once per job. When the job finishes, the control plane reads its
output, stores a result per image in `flotila/scans/images/<hash>` and
removes the job. Apps that run the same image share its result.

Trivy pulls the images straight from their registries (no Docker socket),
with the [registry credentials](/guide/registries) stored in flotila: the
control plane copies them into the scan job's own variable for the run and
removes them afterwards. The control plane's ACL policy allows it
(`nomad/jobs/flotila-scan-*` in `flotila-system`); an upgrade with
`bootstrap.sh` or **Cluster → Upgrades** applies it. Images of the build registry are pulled over plain
HTTP when the builds use it that way.

A result keeps the counts of all vulnerabilities and the 150 most severe in
detail (ID, package, installed and fixed version, title). A failed scan
(an image that cannot be pulled, a timeout) is tried again after an hour;
the last good result stays and shows the error next to it.

## SBOM: the packages in an image

The same scan lists every package Trivy finds in the image (OS packages
and language dependencies, with version, package URL and licenses): the
image's software bill of materials. flotila keeps up to 5,000 packages
per image in `flotila/scans/sbom/<hash>` (compressed; a longer list is
cut and marked so).

- The app's **Security** tab lists them with a filter and downloads them
  as **CycloneDX** 1.5 JSON; the **Builds** tab has an SBOM link on the
  live build.
- **Security → Find a package** answers "which apps ship openssl 3.0?":
  a name, or `name@version` with a version prefix, across the apps you
  can see.

```sh
curl -H "Authorization: Bearer $TOKEN" -o web.cdx.json \
  https://flotila.example.com/api/apps/shop--production--web/sbom
```

An SBOM exists once the image has been scanned, so image scanning must be
on.
To deploy only images signed by a key you trust, see
[Image signatures](/guide/signatures).

## Licenses

Each package in an SBOM carries the licenses Trivy found for it. The
**Licenses** table on the Security page sums them up per app (the most
common licenses, packages without a license as `unknown`) and shows what
the [license rules of the policies](/guide/policies#licenses) say; the
app's **Security** tab lists every package with its verdict and downloads
them as CSV (`GET /api/apps/{id}/licenses?format=csv`). Cells that a
spreadsheet would read as a formula (starting with `=`, `+`, `-` or `@`)
get a leading `'`, as package names and licenses come from whoever built
the image.

## Notifications

`vulnerabilities_found` is sent when a scan finds critical vulnerabilities
the image's previous scan did not have (on the first scan of an image: all
of its critical ones), once per app that runs it. It is in the default
events of new channels and in the [event log](/guide/events).

## The deploy policy

With `block_severity` set, creating or updating an app with a different
image, `PATCH`, applying a `flotila.yaml`, a rollout and deploying an
earlier build answer `422` when the image's last scan found that severity
or worse. Images not scanned yet are not blocked (a new tag is scanned
right after its deploy), nor are redeploys of the image an app already
runs. To deploy a blocked image anyway, change or clear the policy for the
time being.

## API

```
GET  /api/scanning              settings, the job in flight (viewer)
PUT  /api/scanning              settings (admin)
GET  /api/scans                 every app's image and the summary of its last scan
GET  /api/apps/{id}/scan        the app's image, its last result and whether a scan is queued
POST /api/apps/{id}/scan        scan the app's image on the next round (deployer) → 202
GET  /api/apps/{id}/packages    the image's packages (?q= filters)
GET  /api/apps/{id}/sbom        CycloneDX 1.5 JSON of the app's image
GET  /api/apps/{id}/builds/{build}/sbom   of that build's image (when it was scanned)
GET  /api/scans/packages?q=     apps whose image has a matching package (name or name@version)
GET  /api/apps/{id}/licenses    the image's licenses and the license policies' verdicts (?format=csv)
GET  /api/scans/licenses        license summary and violations of every app you can see
```
