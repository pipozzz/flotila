# Status badges

A **status badge** is a small image for a README, a wiki or a dashboard,
in the style of shields.io: a grey label and a colored value.

| Shows | Values |
|---|---|
| An app's deploy state | `running` (green), `deploying` (blue), `failed`, `down` (red), `sleeping` (blue), `scaled to 0`, `stopped`, `not deployed`, `awaiting build` (grey) |
| An app's version | the image tag (or a short digest), colored like the deploy state |
| An [uptime check](/guide/uptime)'s uptime | over 24 hours, 7, 30 or 90 days, rounded down to two decimals: green from 99.9%, light green from 99%, yellow from 95%, orange from 90%, red below; `no data`, `paused` |
| An uptime check's state | `up` (green), `down` (red), `pending`, `paused` (grey) |
| A [status page](/guide/uptime#status-pages)'s overall state | `operational` (green), `degraded` (yellow), `outage` (red), `maintenance` (blue); `private` (grey) for a [private page](/guide/uptime#private-pages), which takes no new badges |

## Creating a badge

Project settings → **Status badges** → **New badge** (admin of the
project): pick what it shows, the app, check or status page of the
project, the value and a label. The dialog shows the URL once, with
Markdown and HTML to paste:

```md
![deploy](https://flotila.example.com/badge/fbg_3f9a…c8e2.svg)
```

```html
<img src="https://flotila.example.com/badge/fbg_3f9a…c8e2.svg" alt="deploy">
```

Or through the API:

```sh
curl -X POST $FLOTILA/api/projects/shop/badges -H "Authorization: Bearer $TOKEN" \
  -d '{"kind":"check","target":"shop--storefront","metric":"30d","label":"uptime"}'
```

The URL starts with flotila's public URL when one is set (the on-call
settings or `FLOTILA_PUBLIC_URL`); otherwise it is a path on flotila's
own address. A project takes up to 50 badges.

## What a badge reveals

The URL holds an unguessable token (160 random bits); flotila stores only
its hash. Anyone with the URL sees the label and the value, nothing
else: no app, check or page name, no project. The default labels are
generic (`deploy`, `version`, `uptime 30d`, `check`, `status`); a name
appears only if you write it into the label.

**Revoke** a badge to retire its URL. A revoked token, an unknown one and
a badge whose app, check or status page was deleted all answer the same
grey `badge: unknown` image with status 404, so the endpoint cannot be
used to test tokens. Deleting an app, a check, a status page or the
project removes its badges.

## Caching

Badges are served with `Cache-Control: max-age=60`, and each control-plane
replica keeps a badge's value for 30 seconds, so a badge in a busy README
costs a few Nomad reads a minute. GitHub shows README images through its
own image proxy, which may keep a badge a little longer.

## API

See [the API reference](/reference/api): `GET`, `POST
/api/projects/{p}/badges`, `DELETE /api/projects/{p}/badges/{id}` and
`GET /badge/{token}`.
