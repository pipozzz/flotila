// Unit tests of the TV mode helpers (web/src/lib/tv.js, #873).
//
//   node --test test/ui/tv.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { parseEvery, tvSequence, firingAlerts, shortName, firingFor, nextShown } from '../../web/src/lib/tv.js'

test('parseEvery', () => {
  assert.equal(parseEvery('30s'), 30000)
  assert.equal(parseEvery('2m'), 120000)
  assert.equal(parseEvery('45'), 45000)
  assert.equal(parseEvery('1s'), 10000)
  assert.equal(parseEvery('600m'), 3600000)
  assert.equal(parseEvery(''), 30000)
  assert.equal(parseEvery('soon'), 30000)
  assert.equal(parseEvery(undefined), 30000)
})

test('tvSequence', () => {
  assert.deepEqual(tvSequence('a', []), ['a'])
  assert.deepEqual(tvSequence('a', ['b', 'a', 'c', 'b']), ['a', 'b', 'c'])
  assert.deepEqual(tvSequence('', ['b']), ['b'])
})

test('firingAlerts: the newest event per alert decides', () => {
  const evs = [ // newest first, as the API answers
    { type: 'error_rate', name: 'shop--production--api', rule: 'error_rate', resolved: true, time: '2026-12-01T09:50:00Z' },
    { type: 'latency_high', name: 'shop--production--api', rule: 'latency_high', detail: 'p95 1.8 s', time: '2026-12-01T09:40:00Z' },
    { type: 'deploy_failed', name: 'shop--production--api', time: '2026-12-01T09:35:00Z' },
    { type: 'error_rate', name: 'shop--production--api', rule: 'error_rate', time: '2026-12-01T09:30:00Z' },
    { type: 'crash_loop', name: 'shop--staging--worker', rule: 'crash_loop', time: '2026-12-01T09:20:00Z' },
    { type: 'crash_loop', name: 'shop--staging--worker', rule: 'crash_loop', resolved: true, time: '2026-12-01T09:00:00Z' },
  ]
  assert.deepEqual(firingAlerts(evs).map((a) => a.kind), ['crash_loop', 'latency_high'])
  assert.equal(firingAlerts(evs)[1].detail, 'p95 1.8 s')
  assert.deepEqual(firingAlerts(undefined), [])
})

test('firingAlerts: by condition key, silenced and incidents left out', () => {
  const evs = [
    { type: 'service_down', name: 'shop--production--web', rule: 'service_down', alert: 'service_down/shop--production--web/web', resolved: true, time: '2026-12-01T09:50:00Z' },
    { type: 'service_down', name: 'shop--production--web', rule: 'service_down', alert: 'service_down/shop--production--web/worker', time: '2026-12-01T09:40:00Z' },
    { type: 'service_down', name: 'shop--production--web', rule: 'service_down', alert: 'service_down/shop--production--web/web', time: '2026-12-01T09:39:00Z' },
    { type: 'memory_high', name: 'shop--production--web', rule: 'memory_high', alert: 'memory_high/x', silenced: true, time: '2026-12-01T09:30:00Z' },
    { type: 'incident_opened', name: 'shop--production--web', rule: 'service_down', time: '2026-12-01T09:30:00Z' },
  ]
  assert.deepEqual(firingAlerts(evs).map((a) => a.key), ['service_down/shop--production--web/worker'])
})

test('nextShown', () => {
  assert.equal(nextShown(['a', 'b', 'c'], 0), 1)
  assert.equal(nextShown(['a', 'b', 'c'], 2), 0)
  assert.equal(nextShown(['a', 'b', 'c'], 0, { b: 'gone' }), 2)
  assert.equal(nextShown(['a', 'b'], 0, { b: 'gone' }), 0)
})

test('shortName', () => {
  assert.equal(shortName('shop--production--api'), 'production/api')
  assert.equal(shortName('node-1'), 'node-1')
})

test('firingFor', () => {
  const now = Date.parse('2026-12-01T10:00:00Z')
  assert.equal(firingFor('2026-12-01T09:59:50Z', now), '1 min')
  assert.equal(firingFor('2026-12-01T09:48:00Z', now), '12 min')
  assert.equal(firingFor('2026-12-01T07:00:00Z', now), '3 h')
  assert.equal(firingFor('2026-11-28T10:00:00Z', now), '3 d')
  assert.equal(firingFor('', now), '')
})
