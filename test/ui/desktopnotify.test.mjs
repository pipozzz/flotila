// Unit tests of the desktop notifications' rules (web/src/lib/desktopnotify.js, #800).
//
//   node --test test/ui/desktopnotify.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import {
  notificationFor, approvalNotification, deployWatchResult, runWatchResult, liveWatches, watchId,
  wasSent, markSent, mayLead, permissionState, kindOn, shortName, DEDUPE_MS, WATCH_TTL, LEASE_MS, EVENT_TYPES,
} from '../../web/src/lib/desktopnotify.js'

const on = { enabled: true }
const ev = (type, extra = {}) => ({ seq: 7, type, name: 'shop--prod--web', project: 'shop', user: 'ana', detail: 'build b1 of main', ...extra })

test('only events the user started, only kinds left on', () => {
  assert.equal(notificationFor(ev('build_succeeded'), 'ana', { enabled: false }), null, 'opt-in off')
  assert.equal(notificationFor(ev('build_succeeded', { user: 'bob' }), 'ana', on), null, "someone else's build")
  assert.equal(notificationFor(ev('build_succeeded', { user: '' }), 'ana', on), null, 'a pushed build')
  assert.equal(notificationFor(ev('audit'), 'ana', on), null)
  assert.equal(notificationFor(ev('build_failed'), 'ana', { enabled: true, off: ['build'] }), null)
  assert.ok(notificationFor(ev('deploy_failed'), 'ana', { enabled: true, off: ['build'] }))
  assert.equal(kindOn({ enabled: true, off: ['run'] }, 'run'), false)
  assert.deepEqual(EVENT_TYPES.sort(), ['build_failed', 'build_succeeded', 'deploy_failed', 'deploy_rolled_back', 'deploy_succeeded'])
})

test('what each event says and where it leads', () => {
  const b = notificationFor(ev('build_failed'), 'ana', on)
  assert.equal(b.title, 'Build failed: shop/prod/web')
  assert.equal(b.link, '#/apps/shop--prod--web')
  assert.equal(b.key, 'build:shop--prod--web:7')
  assert.equal(notificationFor(ev('deploy_succeeded', { detail: '' }), 'ana', on).title, 'Deployed: shop/prod/web')
  const rb = notificationFor(ev('deploy_failed', { detail: 'version 9 failed its checks and was rolled back (version 8): 500' }), 'ana', on)
  assert.equal(rb.title, 'Deploy rolled back: shop/prod/web')
  assert.equal(rb.key, 'deploy:shop--prod--web:7')
  assert.equal(rb.mark, 'e:deploy:shop--prod--web:bad')
  assert.equal(rb.skipIf, 'w:deploy:shop--prod--web:bad')
  assert.equal(notificationFor(ev('deploy_failed', { detail: 'unhealthy' }), 'ana', on).title, 'Deploy failed: shop/prod/web')
  assert.equal(notificationFor(ev('deploy_rolled_back', { detail: 'alert error_rate fired' }), 'ana', on).title, 'Deploy rolled back: shop/prod/web')
  assert.equal(shortName('legacy'), 'legacy')
})

test('approvals waiting for the user', () => {
  const it = { id: 'approval/a1', kind: 'approval_waiting', waiting: true, detail: 'deploy web in prod, asked by bob', link: '#/approvals' }
  assert.equal(approvalNotification(it, on).title, 'Approval waits for you')
  assert.equal(approvalNotification({ ...it, waiting: false }, on), null)
  assert.equal(approvalNotification({ ...it, kind: 'incident_paged' }, on), null)
  assert.equal(approvalNotification(it, { enabled: true, off: ['approval'] }), null)
})

test('a deploy watch ends with its deploy', () => {
  const at = Date.parse('2026-12-26T10:00:00Z')
  const w = { kind: 'deploy', app: 'shop--prod--web', key: 'b20261226-1', at }
  assert.equal(deployWatchResult(w, { active: true, status: 'running', key: w.key }), null)
  assert.equal(deployWatchResult(w, { active: false, status: 'waiting', key: w.key }), null)
  // The build's key became the deployment's; no clock is compared (the
  // browser's may be ahead of the server's).
  const ok = deployWatchResult(w, { active: false, status: 'succeeded', key: 'v4', version: 4, finished: '2026-12-26T09:05:00Z' })
  assert.equal(ok.title, 'Deployed: shop/prod/web')
  assert.equal(ok.mark, 'w:deploy:shop--prod--web:ok')
  assert.equal(ok.skipIf, 'e:deploy:shop--prod--web:ok')
  const bad = deployWatchResult(w, { active: false, status: 'failed', key: w.key, steps: [{ key: 'verify', status: 'failed', detail: 'failed its checks and was rolled back' }] })
  assert.equal(bad.title, 'Deploy rolled back: shop/prod/web')
})

test('a run watch ends with its run', () => {
  const w = { kind: 'run', app: 'shop--prod--web', key: 'r1', at: 0 }
  assert.equal(runWatchResult(w, { status: 'running' }), null)
  const n = runWatchResult(w, { status: 'failed', command: ['rake', 'db:seed'], exit_code: 1 })
  assert.equal(n.title, 'Run failed: shop/prod/web')
  assert.equal(n.body, 'rake db:seed (exit 1)')
  assert.equal(n.link, '#/apps/shop--prod--web/runs')
  assert.equal(runWatchResult(w, { status: 'succeeded', command: ['true'], exit_code: 0 }).tone, 'ok')
})

test('watches expire and keep only known kinds', () => {
  const now = 10 * WATCH_TTL
  const list = [{ kind: 'deploy', app: 'a', key: 'v1', at: now - 1000 }, { kind: 'deploy', app: 'b', key: 'v1', at: now - WATCH_TTL - 1 }, { kind: 'x', app: 'c', at: now }, null]
  assert.deepEqual(liveWatches(list, now).map(watchId), ['deploy:a:v1'])
  assert.deepEqual(liveWatches('junk', now), [])
})

test('shown once: across tabs, and an event and a watch of one deploy', () => {
  const now = 1e12
  let log = markSent({}, 'build:a:7', now)
  assert.ok(wasSent(log, 'build:a:7', now + 864e5 - 1))
  // Two deploys of one app in a row: two events, two notifications.
  const e1 = notificationFor({ seq: 1, type: 'deploy_succeeded', name: 'a', user: 'ana' }, 'ana', on)
  const e2 = notificationFor({ seq: 2, type: 'deploy_succeeded', name: 'a', user: 'ana' }, 'ana', on)
  log = markSent(markSent(log, e1.key, now), e1.mark, now)
  assert.ok(!wasSent(log, e2.key, now) && !wasSent(log, e2.skipIf, now))
  // A watch of the deploy whose event was shown is skipped, for a while.
  const w = deployWatchResult({ kind: 'deploy', app: 'a', key: 'v1', at: 0 }, { active: false, status: 'succeeded', key: 'v1' })
  assert.ok(wasSent(log, w.skipIf, now + DEDUPE_MS - 1))
  assert.ok(!wasSent(log, w.skipIf, now + DEDUPE_MS + 1))
  const wb = deployWatchResult({ kind: 'deploy', app: 'a', key: 'v1', at: 0 }, { active: false, status: 'failed', key: 'v1' })
  assert.ok(!wasSent(log, wb.skipIf, now), 'a rollback after a healthy deploy is news')
  // Old entries are dropped as new ones come.
  assert.deepEqual(Object.keys(markSent(log, 'x', now + 2 * 864e5)), ['x'])
})

test('leader lease', () => {
  const now = 1000
  assert.ok(mayLead(null, 't1', now))
  assert.ok(mayLead({ tab: 't1', until: now + LEASE_MS }, 't1', now))
  assert.ok(!mayLead({ tab: 't2', until: now + 1 }, 't1', now))
  assert.ok(mayLead({ tab: 't2', until: now }, 't1', now), 'expired')
  assert.ok(mayLead({ tab: 't2' }, 't1', now), 'broken')
})

test('permission without the API', () => {
  assert.equal(permissionState(null), 'unsupported')
  assert.equal(permissionState({}), 'unsupported')
  assert.equal(permissionState({ Notification: { permission: 'denied' } }), 'denied')
})
