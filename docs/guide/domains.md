# Custom domains

## The apps domain

The quickest way to a working URL: give the cluster an **apps domain**, for
example `apps.example.com`, and create one DNS record,
`*.apps.example.com`, an `A` record with the edge nodes' public addresses.
From then on every web service without a domain of its own can get one:

```
<name>-<env>-<project>.apps.example.com      web-production-shop.apps.example.com
<service>-<name>-<env>-<project>.<…>          (a web service not named web)
```

The edge asks Let's Encrypt for a certificate for each name as it would for
any domain (the HTTP challenge, so no wildcard certificate and no DNS
credentials are needed), and the app is reachable a few seconds after it
runs.

- **Set it** on the **Edge** page (card *Apps domain*), on the Setup page,
  with `bootstrap.sh --apps-domain apps.example.com`, or `PUT
  /api/cluster/apps-domain {"domain":"apps.example.com"}` (admin). The
  setting lives in the Nomad variable `flotila/apps-domain`; an empty
  domain (`--apps-domain off`) turns it off, and apps keep the names they
  have.
- **The DNS check** on the card and in the `apps_domain` health check
  looks up a name under the domain and compares the answer with the edge
  nodes' public addresses (`bootstrap.sh --public-ip`): ok, missing,
  pointing elsewhere, or unknown (no edge node has a public address
  recorded). With [edge DNS](/guide/edge) set up, **Let edge DNS keep
  \*.apps.example.com** adds the wildcard to its names, so it always lists
  the healthy edge nodes.
- **Where the name comes from**: the app form fills it in for a new app's
  web services (you can change or remove it), a template's `domain`
  setting starts as the instance's name under the apps domain, `flotila
  init` offers it as the default, and an API create or update may send
  `"domains": ["auto"]` for a service (422 without an apps domain).
  `flotila.yaml` may say `domains: [auto]` too; plans compare the name it
  stands for, so it shows no drift.
- **Long names**: a label has at most 63 characters; a longer one is cut
  and ends with a hash of the whole name, so it stays unique and the same
  on every save.
- **Ownership**: names under the apps domain belong to the cluster. No
  project needs (or may make) a TXT claim on them, even with verification
  on below; the first app to use a name has it, and an app of another
  project gets a 422 (apps of one project may still share it at
  [different paths](/guide/edge)). When the generated name is taken, the
  app gets the name with a hash of its own ID instead. Only names of one
  label directly below the apps domain are allowed (the wildcard record
  covers no deeper names), and a project's preview domain cannot be under
  it.

Pick a domain used for nothing else (`apps.example.com`, not
`example.com`): every new name under it must be one label below it.
flotila's own domain (`--domain`) and status page domains must stay
outside it: they are routed like apps, and a name under the apps domain is
free for any project. Setting it is refused (409) while flotila's domain, a
status page or a project's claim is under it, and a status page cannot use
a domain under it later.

A domain of your own works next to it: add `shop.example.com` to the
service and both names serve the app.

## Domain verification

By default any app may put any name in `domains` (and `redirect_from`), and
the edge serves it and asks Let's Encrypt for a certificate. That is fine in a
cluster one team runs. When a cluster hosts several teams or your customers'
domains, turn on **domain verification**. A project then has to prove it
controls a domain with a DNS TXT record before its apps may use it, so one
project can never take over a name another project, or nobody in the cluster,
controls.

### Turning it on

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

### Proving a domain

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

### What a claim allows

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

## Managed DNS records

With [edge DNS](/guide/edge#edge-dns) set up, flotila can also create the
DNS records of a project's app domains: turn on **DNS records** on the
project's Domains card (an admin of the project; API:
`PUT /api/projects/{project}/dns {"manage": true}`). flotila then keeps an A
record for each domain and `redirect_from` name of the project's apps,
pointing at the same healthy edge nodes as the edge DNS names, through edge
DNS's provider (Cloudflare, Route 53, Hetzner or DigitalOcean) and its
credentials. Nothing else is stored: no second token.

A name is managed only when all of these hold; otherwise the card shows it
as skipped with the reason:

- this project proved it with a TXT record: a verified claim of the project
  covers it, no other project's claim covers it more specifically, and the
  claim was not grandfathered (a grandfathered claim was never proven:
  remove it and add it again). This holds whether or not verification is
  required in the cluster;
- no app of another project serves it (where verification is not
  required, another project may add the same domain: the records flotila
  already made for the name are then held as they are, status **Conflict**,
  never deleted or changed until only this project's apps serve it);
- it is not a wildcard (`*.example.com`) and not one of edge DNS's own
  names;
- it lies in a zone the edge DNS credentials can see (status **No zone**
  otherwise);
- the project manages at most 100 names (names that already have records
  keep their place; a new name over the limit is skipped).

flotila only changes records it created itself. Each record it makes is
listed in `flotila/dns-records/<project>` (and carries the comment
`managed by flotila (app domain)` where the provider keeps comments). A name
that already has an A record flotila did not create is left alone: its
status is **Conflict**, with the addresses found, and the
`dns_record_failed` alert fires after 10 minutes. Delete the other record at
the provider (or remove the domain from the app) to resolve it. On Route 53
an alias A record or one with a routing policy (weighted, latency, ...)
counts as such a record. A CNAME on the name makes the provider refuse the
A record (status **Failed**).

When the edge nodes change, the records follow within a minute or two. Each
name is also looked at again every 15 minutes, so a record deleted by hand
comes back. Failures back off per name (1 minute doubling up to 30), and a
`429` from the provider pauses the whole loop the same way. **Sync now**
reconciles the project's names at once.

Records are deleted when a name is no longer wanted:

- the domain is removed from the app, or the app is purged (deleted without
  the trash, purged from the trash, or expired there);
- the project's claim is removed, or another project's claim takes the name;
- the setting is turned off (the confirmation lists the names).

A name must be unwanted on two passes in a row before its records go, so
one bad read never deletes anything. An app **in the trash keeps its
records**: its domains stay reserved while it is there, and restoring it
must bring the site back without waiting for DNS. If edge DNS is turned off
or removed, the records stay as they are until it works again; if it moves
to another provider, the records at the old one are left there (flotila has
no credentials for it any more) and the names start over at the new one.

Changes are recorded in the event log as `dns_records_changed`.

## Registration expiry

Certificates renew themselves; the registration of the domain does not, and
an expired domain takes every site under it down. flotila looks up, once a
day, the registration of every domain it serves: the registrable domain
(one label below its public suffix: `example.com` for `shop.example.com`,
`example.co.uk` for `www.example.co.uk`) of each app domain and
`redirect_from` name, each status page domain, the [apps
domain](#the-apps-domain) and flotila's own domain (`FLOTILA_PUBLIC_URL`
or the control plane's domain).

The lookup uses [RDAP](https://about.rdap.org/), the registries' JSON
successor of whois: which server answers for a TLD comes from IANA's
bootstrap file, and every request goes over HTTPS to public addresses
only. flotila records the registrar, the expiry, the status codes and the
name servers. A TLD whose registry has no RDAP server is shown as
**unknown** and never fails anything; a lookup that fails is tried again
after an hour and keeps the last answer.

- **Where**: the Edge page's **Domain registrations** card lists every
  domain (with the projects using it); the project's **Domains** card shows
  the project's own (for its admins). **Refresh** looks them up at once.
- **Alerts**: `domain_expiring` fires once at each warning day the expiry
  crosses (30, 14, 7 and 1 days by default; set them on the Edge page's
  card) and once more when it has expired; it resolves when the
  registration is renewed. `domain_status` fires while the registry shows a
  hold or redemption status (`clientHold`, `serverHold`,
  `redemptionPeriod`, `pendingDelete`, `pendingRestore`): the names may not
  resolve. A domain several projects use alerts each of them; the apps
  domain and flotila's own domain alert the cluster. See the
  [runbook](/guide/runbooks#domain-expiring).
- **Health check**: `domains` warns within the largest warning day and
  fails for an expired domain, one on hold or within the smallest warning
  day.

Public suffixes: flotila knows the common two-label suffixes of country
registries (`co.uk`, `com.au`, `co.jp`, ...). For one it does not know, the
registry answers that the shorter name is not registered and flotila asks
for the name one label longer.
