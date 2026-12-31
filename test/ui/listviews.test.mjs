// Unit tests of the app lists' views (web/src/lib/listviews.js, #752).
//
//   node --test test/ui/listviews.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'
import { appHealth } from '../../web/src/lib/format.js'
import { fromQuery, toQuery, blankView, sameView, toSaved, fromSaved, viewId, rowsOf, filterRows, sortRows, groupRows, labelKeys, DEFAULT_COLUMNS } from '../../web/src/lib/listviews.js'

const svc = (running, count) => ({ name: 'web', running, count })
const apps = [
  { id: 'p--prod--web', name: 'web', project: 'p', environment: 'prod', status: 'running', services: [svc(2, 2)], domains: ['shop.example.com'], labels: { tier: 'front' }, image: 'nginx:1.27', deployed_at: '2026-12-20T10:00:00Z' },
  { id: 'p--prod--api', name: 'api', project: 'p', environment: 'prod', status: 'running', services: [svc(0, 1)], labels: { tier: 'back' }, image: 'api:2' },
  { id: 'p--dev--api', name: 'api', project: 'p', environment: 'dev', status: 'running', services: [svc(1, 1)], image: 'api:3', deployed_at: '2026-12-24T10:00:00Z' },
]
const dbs = [{ id: 'p--prod--main', name: 'main', project: 'p', environment: 'prod', kind: 'postgres', version: '17', status: 'running', running: 1, node: 'n1' }]

test('missing instances are updating while a deploy starts them, else degraded', () => {
  const app = (running, count, updating) => appHealth({ status: 'running', updating, services: [svc(running, count)] })
  assert.equal(app(1, 2, true), 'updating')
  assert.equal(app(0, 1, true), 'deploying')
  assert.equal(app(2, 2, true), 'healthy')
  assert.equal(app(1, 2), 'degraded')
  assert.equal(app(0, 1), 'down')
})

test('the address round-trips a view and leaves defaults out', () => {
  assert.deepEqual(toQuery(blankView()), {})
  const v = fromQuery({ cols: 'status,cost,bogus,cost', sort: '-cost', group: 'label:tier', scope: 'project', q: 'api' })
  assert.deepEqual(v.columns, ['status', 'cost'])
  assert.equal(v.sort, 'cost')
  assert.equal(v.desc, true)
  assert.equal(v.group, 'label:tier')
  assert.equal(v.scope, 'project')
  assert.deepEqual(toQuery(v, 'mine'), { cols: 'status,cost', sort: '-cost', group: 'label:tier', scope: 'project', q: 'api', saved: 'mine' })
  assert.deepEqual(fromQuery({ sort: 'nope', group: 'label:Bad Key', scope: 'cluster' }), blankView())
  assert.deepEqual(fromQuery({ sort: '-name' }).desc, true)
  assert.deepEqual(fromQuery({ cols: '' }).columns, [])
  assert.deepEqual(fromQuery({}).columns, DEFAULT_COLUMNS)
})

test('saved views keep the settings', () => {
  const v = fromQuery({ cols: 'cpu', sort: 'cpu', group: 'status' })
  const s = toSaved(v, 'x', 'X')
  assert.equal(s.id, 'x')
  assert.ok(sameView(fromSaved(s), v))
  assert.ok(!sameView(fromSaved({ ...s, group: '' }), v))
  assert.equal(viewId('By cost!'), 'by-cost')
  assert.equal(viewId('By cost', ['by-cost', 'by-cost-2']), 'by-cost-3')
  assert.equal(viewId('…'), 'view')
})

test('rows: sorted with apps first, empty values last, grouped', () => {
  const usage = [{ id: 'p--prod--web', cpu: 100, cpu_reserved: 200, memory_mb: 50, memory_reserved_mb: 256 }, { id: 'p--prod--web', cpu: 20, cpu_reserved: 200 }]
  const rows = rowsOf(apps, dbs, usage, [{ id: 'p--prod--api', cost: { total: 3 } }])
  assert.equal(rows.length, 4)
  assert.equal(rows[0].use.cpu, 120)
  assert.equal(rows[0].use.cpuRes, 400)
  assert.equal(rows[1].cost, 3)
  assert.equal(rows[3].type, 'PostgreSQL 17')

  assert.deepEqual(sortRows(rows, '', false).map((r) => r.id), ['p--dev--api', 'p--prod--api', 'p--prod--web', 'p--prod--main'])
  assert.deepEqual(sortRows(rows, 'deployed', true).map((r) => r.id), ['p--dev--api', 'p--prod--web', 'p--prod--api', 'p--prod--main'])
  assert.deepEqual(sortRows(rows, 'cpu', true).map((r) => r.id).slice(0, 1), ['p--prod--web'])
  assert.deepEqual(sortRows(rows, 'status', false).map((r) => r.health).slice(0, 1), ['down'])

  const byTier = groupRows(sortRows(rows, '', false), 'label:tier')
  assert.deepEqual(byTier.map((g) => [g.label, g.rows.length]), [['back', 1], ['front', 1], ['no tier', 2]])
  const byEnv = groupRows(rows, 'environment', ['prod', 'dev'])
  assert.deepEqual(byEnv.map((g) => g.key), ['prod', 'dev'])
  assert.equal(groupRows(rows, '')[0].rows.length, 4)
  assert.deepEqual(labelKeys(apps), ['tier'])
})

test('the filter matches every word in names, domains, images and labels', () => {
  const rows = rowsOf(apps, dbs)
  assert.deepEqual(filterRows(rows, 'api dev').map((r) => r.id), ['p--dev--api'])
  assert.deepEqual(filterRows(rows, 'tier=front').map((r) => r.id), ['p--prod--web'])
  assert.deepEqual(filterRows(rows, 'SHOP.example').map((r) => r.id), ['p--prod--web'])
  assert.equal(filterRows(rows, '  ').length, 4)
})
