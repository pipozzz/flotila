// Which links the public demo opens (web/src/lib/demo.js):
//   node --test test/ui/demolinks.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { register } from 'node:module'

// Vite's import.meta.env does not exist in Node.
register('data:text/javascript,' + encodeURIComponent(`export async function load(url, ctx, next) {
  const r = await next(url, ctx)
  return url.endsWith('/lib/demo.js') ? { ...r, source: String(r.source).replaceAll('import.meta.env', '({})') } : r
}`))
const { isDemo, sampleLink } = await import('../../web/src/lib/demo.js')
const at = 'https://flotila.dev/demo/?fresh#/apps/a'

test('off outside the demo build', () => assert.equal(isDemo, false))
test('links that open', () => {
  for (const h of ['#/p/shop', './', './?fresh', 'https://github.com/pipozzz/flotila', 'mailto:a@example.com', 'blob:https://flotila.dev/1', 'https://notexample.com/']) assert.equal(sampleLink(h, at), '', h)
})
test('links that lead nowhere', () => {
  for (const h of ['/status/shop', '/api/apps/a/sbom', '/demonstration', 'https://shop.example.com/x', 'https://example.com']) assert.notEqual(sampleLink(h, at), '', h)
})
