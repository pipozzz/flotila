// Unit tests of the runbook helpers (web/src/lib/runbooks.js, #757).
//
//   node --test test/ui/runbooks.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { runbookError, runbookHref, headingSlug, NOTES_RE } from '../../web/src/lib/runbooks.js'

test('runbookError: http(s) URLs and notes references, like the server', () => {
  for (const ok of ['', 'https://wiki.example.com/rb#x', 'http://10.0.0.5/rb', 'notes', 'notes#on-call']) assert.equal(runbookError(ok, true), '', ok)
  for (const bad of ['javascript:alert(1)', 'data:text/html,x', 'ftp://x/y', '/relative', 'https://u:p@example.com/', 'https://example.com/a b', 'notes#Heading', 'notes#'])
    assert.notEqual(runbookError(bad, true), '', bad)
  assert.notEqual(runbookError('notes#x', false), '')
  assert.equal(runbookError('https://example.com/rb', false), '')
})

test('runbookHref: only http(s) and #/ addresses reach an href', () => {
  assert.equal(runbookHref('https://example.com/rb'), 'https://example.com/rb')
  assert.equal(runbookHref('#/apps/shop--production--web?note=x'), '#/apps/shop--production--web?note=x')
  for (const bad of ['javascript:alert(1)', 'JaVaScRiPt:alert(1)', 'data:text/html,x', 'vbscript:x', '', null, '//evil.example.com'])
    assert.equal(runbookHref(bad), '', String(bad))
})

test('headingSlug: anchors a notes reference accepts', () => {
  assert.equal(headingSlug('On call: restart order'), 'on-call-restart-order')
  assert.equal(headingSlug('  Čo robiť, keď DB padne?  '), 'co-robit-ked-db-padne')
  assert.equal(headingSlug('🔥'), '')
  for (const h of ['When it is slow', 'A'.repeat(200), '--x--']) assert.match('notes#' + headingSlug(h), NOTES_RE)
})
