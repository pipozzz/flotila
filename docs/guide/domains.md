# Custom domains

By default any app may put any name in `domains` (and `redirect_from`), and
the edge serves it and asks Let's Encrypt for a certificate. That is fine in a
cluster one team runs. When a cluster hosts several teams or your customers'
domains, turn on **domain verification**. A project then has to prove it
controls a domain with a DNS TXT record before its apps may use it, so one
project can never take over a name another project, or nobody in the cluster,
controls.

## Turning it on

**Edge** → **Domain verification** (admin):

- **Require verified domains**: the switch.
- **Free suffixes**: names equal to or below these need no proof. Use this
  for the cluster's own zone, e.g. `apps.example.com`, where flotila or you
  hand out names.

```sh
curl -X PUT -H "Authorization: Bearer $TOKEN" $FLOTILA/api/domain-settings \
  -d '{"require": true, "free_suffixes": ["apps.example.com"]}'
```

Nothing that runs breaks. When verification is turned on, every domain an
app serves becomes a **grandfathered** claim of the app's project (verified,
for exactly that name), and so does `*.<previews.domain>` of every project
with [PR previews](/guide/previews). An app also always keeps the names it
already has.

## Proving a domain

In the project's settings, **Domains** → **Add domain** (admin of the
project):

1. Enter the name: `shop.example.com` for that one name, or
   `*.example.com` for every name below `example.com` (`www.example.com`,
   `api.eu.example.com`, but not `example.com` itself: add that too if an
   app serves the apex).
2. flotila shows the record to create:

   | Type | Name | Value |
   |---|---|---|
   | TXT | `_flotila-challenge.example.com` | `flotila-verification=5d1e8f0a…` |

   A wildcard is proven at its apex: `*.example.com` and `example.com` both
   use `_flotila-challenge.example.com` (with each claim's own value; a TXT
   name can hold several values).
3. Create the record at your DNS provider and press **Verify**. flotila
   looks the record up from the control plane. If it does not see it yet
   (DNS takes a while to propagate), the claim stays pending and shows what
   it found; press Verify again later.

```sh
curl -X POST -H "Authorization: Bearer $TOKEN" $FLOTILA/api/projects/shop/domains -d '{"domain":"*.example.com"}'
curl -X POST -H "Authorization: Bearer $TOKEN" $FLOTILA/api/projects/shop/domains/*.example.com/verify
```

The record can be removed once the claim is verified. flotila does not look
it up again.

## What a claim allows

With verification on, saving an app (from the UI, the API, `flotila apply`,
GitOps, a repository's config file or a template) is refused with 422 when it
adds a domain or `redirect_from` name that is not:

- under a free suffix,
- one the app already had, or
- covered by a verified claim of the app's project.

A project's `previews.domain` needs a claim covering `*.<domain>` the same way.
Because the check happens when the app is saved, the edge never serves, or
asks a certificate for, a name that is not proven.

When claims of several projects cover a name, the most specific one decides:
an exact name beats a wildcard, and a longer wildcard beats a shorter one.
So the owner of `*.example.com` can let another project prove
`shop.example.com`; after that, only that project can use
`shop.example.com`. A name another project has verified cannot be claimed
again (409).

A claim that an app's domains depend on cannot be removed (409 lists the
apps): remove the domains from those apps first. Deleting a project removes
its claims.
