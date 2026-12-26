// Unit tests of the docs index and the help table (#798): web/docs-index.js
// and web/src/lib/help.js. The UI build runs the same checks (vite.config.js).
//
//   node --test test/ui/help.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { slugify, parsePage, buildIndex, checkHelp, unknownKeys } from '../../web/docs-index.js'
import { help, helpUrl } from '../../web/src/lib/help.js'

const docs = fileURLToPath(new URL('../../docs', import.meta.url))
const src = fileURLToPath(new URL('../../web/src', import.meta.url))

test('slugify: anchors like VitePress', () => {
  assert.equal(slugify('Apps that deploy another app\'s builds'), 'apps-that-deploy-another-app-s-builds')
  assert.equal(slugify('1. Before you start'), '_1-before-you-start')
  assert.equal(slugify('Extensions (pgvector, PostGIS, TimescaleDB)'), 'extensions-pgvector-postgis-timescaledb')
  assert.equal(slugify('Import a .env file'), 'import-a-env-file')
  assert.equal(slugify('Čo robiť'), 'co-robit')
  assert.equal(parsePage('# T\n\n## Set `client_auth_mode` now\n').heads[0].id, 'set-client-auth-mode-now')
  assert.equal(parsePage('# T\n\n## A &lt;n&gt; b **bold**\n').heads[0].id, 'a-n-b-bold')
})

test('parsePage: title, first sentence, custom and repeated anchors, fences skipped', () => {
  const p = parsePage('# Title\n\nFirst `one` here. Second.\n\n## Delivery\n\n```sh\n# not a heading\n```\n\n## Delivery\n\n### Node down {#node-down}\n')
  assert.equal(p.title, 'Title')
  assert.equal(p.first, 'First one here.')
  assert.deepEqual(p.heads.map((h) => h.id), ['delivery', 'delivery-1', 'node-down'])
})

test('every help entry points at an existing docs page and heading', () => {
  assert.deepEqual(checkHelp(help, docs), [])
  assert.deepEqual(unknownKeys(help, src), [])
  assert.match(checkHelp({ x: { topic: 'X', doc: 'guide/edge#no-such-heading' } }, docs)[0], /no heading/)
  assert.equal(helpUrl('page.logs'), 'https://flotila.dev/guide/logs')
  assert.equal(helpUrl('nope'), '')
})

test('buildIndex: small, every page titled', () => {
  const idx = buildIndex(docs)
  assert.ok(idx.length > 50)
  for (const p of idx) assert.ok(p.t, p.p)
  assert.ok(JSON.stringify(idx).length < 150_000)
})
