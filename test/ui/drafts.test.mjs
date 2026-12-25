// Unit tests of the form drafts' plain helpers (web/src/lib/drafts.js, #733).
//
//   node --test test/ui/drafts.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { draftKey, scrub, saveDraft, loadDraft, clearDraft, pruneDrafts, isStale, ago, samePage, maxKey, fingerprint, TTL, MAX_BYTES, PREFIX } from '../../web/src/lib/drafts.js'

// A Storage-like map; broken() throws like a blocked localStorage.
function mem() {
  const m = new Map()
  return {
    get length() { return m.size },
    key: (i) => [...m.keys()][i] ?? null,
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => { m.set(k, String(v)) },
    removeItem: (k) => { m.delete(k) },
    m,
  }
}
const broken = { get length() { throw new Error('blocked') }, key() { throw new Error('blocked') }, getItem() { throw new Error('blocked') }, setItem() { throw new Error('blocked') }, removeItem() { throw new Error('blocked') } }

test('keys by form and record', () => {
  assert.equal(draftKey('app', 'shop--prod--web'), PREFIX + 'app:shop--prod--web')
  assert.equal(draftKey('rollout'), PREFIX + 'rollout:new')
})

test('scrub drops secret-named values at any depth', () => {
  const out = scrub({ name: 'web', password: 'x', src: { token: 't', repo: 'r' }, services: [{ auth: [{ user: 'u', Password: 'p' }] }], api_key: 'k', f: () => 1, u: undefined })
  assert.deepEqual(out, { name: 'web', src: { repo: 'r' }, services: [{ auth: [{ user: 'u' }] }] })
  assert.doesNotMatch(JSON.stringify(out), /"(x|t|p|k)"/)
})

test('save, load and clear', () => {
  const s = mem(), k = draftKey('db', 'a')
  assert.equal(loadDraft(s, k), null)
  assert.ok(saveDraft(s, k, { data: { memory: 512, password: 'secret' }, etag: 'e1', now: 1000 }))
  assert.doesNotMatch(s.getItem(k), /secret/)
  assert.deepEqual(loadDraft(s, k, 2000), { at: 1000, etag: 'e1', data: { memory: 512 } })
  clearDraft(s, k)
  assert.equal(loadDraft(s, k, 2000), null)
})

test('expired, future and broken drafts are removed', () => {
  const s = mem()
  saveDraft(s, 'flotila.draft:a:1', { data: { a: 1 }, now: 0 })
  assert.equal(loadDraft(s, 'flotila.draft:a:1', TTL + 1), null)
  assert.equal(s.getItem('flotila.draft:a:1'), null)
  saveDraft(s, 'flotila.draft:a:2', { data: { a: 1 }, now: 10 * 60000 })
  assert.equal(loadDraft(s, 'flotila.draft:a:2', 0), null)
  s.setItem('flotila.draft:a:3', '{not json')
  assert.equal(loadDraft(s, 'flotila.draft:a:3'), null)
  s.setItem('flotila.draft:a:4', JSON.stringify({ v: 2, at: 1, data: {} }))
  assert.equal(loadDraft(s, 'flotila.draft:a:4', 2), null)
  assert.equal(s.m.size, 0)
})

test('prune keeps fresh drafts and other keys', () => {
  const s = mem(), now = 5 * 86400000
  saveDraft(s, draftKey('app', 'old'), { data: { a: 1 }, now: 0 })
  saveDraft(s, draftKey('app', 'new'), { data: { a: 1 }, now })
  s.setItem('theme', 'dark')
  pruneDrafts(s, TTL + 1)
  assert.deepEqual([...s.m.keys()].sort(), [draftKey('app', 'new'), 'theme'])
})

test('too large drafts are not kept', () => {
  const s = mem(), k = draftKey('app', 'big')
  saveDraft(s, k, { data: { a: 1 }, now: 1 })
  assert.equal(saveDraft(s, k, { data: { text: 'x'.repeat(MAX_BYTES) }, now: 2 }), false)
  assert.equal(s.getItem(k), null)
})

test('a blocked storage never throws', () => {
  assert.equal(saveDraft(broken, 'k', { data: { a: 1 } }), false)
  assert.equal(loadDraft(broken, 'k'), null)
  clearDraft(broken, 'k')
  pruneDrafts(broken)
  assert.equal(saveDraft(null, 'k', { data: {} }), false)
})

test('stale when saved against another etag', () => {
  assert.equal(isStale({ etag: 'a' }, 'b'), true)
  assert.equal(isStale({ etag: 'a' }, 'a'), false)
  assert.equal(isStale({ etag: '' }, 'b'), false)
  assert.equal(isStale({ etag: 'a' }, ''), false)
})

test('ago', () => {
  assert.equal(ago(0, 30000), 'just now')
  assert.equal(ago(0, 5 * 60000), '5 min ago')
  assert.equal(ago(0, 3 * 3600000), '3 h ago')
  assert.equal(ago(0, 86400000), 'a day ago')
  assert.equal(ago(0, 3 * 86400000), '3 days ago')
})

test('samePage ignores the query', () => {
  assert.ok(samePage('#/apps/a/edit', '#/apps/a/edit?section=env'))
  assert.ok(!samePage('#/apps/a/edit', '#/apps/a'))
  assert.ok(samePage('', '#/'))
})

test('maxKey and fingerprint', () => {
  assert.equal(maxKey({ services: [{ key: 3, auth: [{ key: 9 }] }], cron: [{ key: 4 }], key: 'x' }), 9)
  assert.equal(maxKey(null), 0)
  assert.equal(fingerprint('abc'), fingerprint('abc'))
  assert.notEqual(fingerprint('abc'), fingerprint('abd'))
})
